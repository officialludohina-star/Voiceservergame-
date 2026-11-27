package main

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const (
	pingEvery = 10 * time.Second // server har 10s ping
	pongWait  = 25 * time.Second // itni der kuch (pong/data) na aaye to socket dead
)

var upgrader = websocket.Upgrader{
	ReadBufferSize:    1024,
	WriteBufferSize:   2048,
	WriteBufferPool:   &sync.Pool{},
	EnableCompression: false, // awaaz par compression kabhi nahi
	CheckOrigin:       func(r *http.Request) bool { return true },
}

var noSeatMsg = []byte(`{"type":"no_seat"}`)

// verifyAndCache — Main se poochho aur result cache mein daalo.
func (h *hub) verifyAndCache(token, roomID string) (verifyResult, error) {
	st.verifyCalls.Add(1)
	res, err := h.main.verify(token, roomID)
	if err != nil {
		st.verifyErrs.Add(1)
		return verifyResult{}, err
	}
	h.cache.put(cacheKey(roomID, res.AccountID), res)
	h.voiceOn.Store(res.VoiceOn)
	return res, nil
}

// resolveSpeaker — har audio packet par: pehle memory cache.
//   taaza   -> seedha jawab
//   purana  -> purana jawab foran (awaaz na ruke) + Main se naya background mein (ek key ka ek hi, fail par 1s ruk kar)
//   miss    -> sirf tab Main ka intezaar (naya speaker / hard expire), fail-closed
func (h *hub) resolveSpeaker(roomID, accountID, token string) (verifyResult, error) {
	key := cacheKey(roomID, accountID)
	res, state := h.cache.lookup(key)
	switch state {
	case cacheFresh:
		return res, nil
	case cacheStale:
		h.refreshAsync(key, roomID, accountID, token)
		return res, nil
	}
	res, err := h.verifyAndCache(token, roomID)
	if err != nil {
		return verifyResult{}, err
	}
	if res.AccountID != accountID {
		return verifyResult{}, ErrInvalidToken
	}
	return res, nil
}

// refreshAsync — cache purana ho gaya: Main se naya jawab alag goroutine mein (frame loop kabhi nahi rukta).
func (h *hub) refreshAsync(key, roomID, accountID, token string) {
	if !h.cache.beginRefresh(key) {
		return
	}
	go func() {
		res, err := h.verifyAndCache(token, roomID)
		ok := err == nil && res.AccountID == accountID
		if err != nil && errors.Is(err, ErrInvalidToken) || (err == nil && res.AccountID != accountID) {
			// token expire / account badla: entry hata do — agla frame seedha poochega aur socket band karega
			h.cache.drop(key)
		}
		h.cache.endRefresh(key, ok)
	}()
}

func armConn(conn *websocket.Conn) {
	_ = conn.SetReadDeadline(time.Now().Add(pongWait))
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(pongWait))
	})
	conn.SetPingHandler(func(data string) error {
		_ = conn.SetReadDeadline(time.Now().Add(pongWait))
		return conn.WriteControl(websocket.PongMessage, []byte(data), time.Now().Add(time.Second))
	})
}

// pingLoop — WriteControl ko data writes ke saath chalane ki gorilla ki ijazat hai.
func pingLoop(conn *websocket.Conn, done <-chan struct{}) {
	t := time.NewTicker(pingEvery)
	defer t.Stop()
	for {
		select {
		case <-done:
			return
		case <-t.C:
			if err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(writeWait)); err != nil {
				_ = conn.Close()
				return
			}
		}
	}
}

func writeText(conn *websocket.Conn, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_ = conn.SetWriteDeadline(time.Now().Add(writeWait))
	return conn.WriteMessage(websocket.TextMessage, b)
}

// handleRoomWS — GET /ws/room/<roomID>/listen  |  /ws/room/<roomID>/speak
func (h *hub) handleRoomWS(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/ws/room/"), "/")
	parts := strings.Split(rest, "/")
	if len(parts) != 2 || parts[0] == "" || (parts[1] != "listen" && parts[1] != "speak") {
		http.Error(w, "use /ws/room/<roomID>/listen or /ws/room/<roomID>/speak", http.StatusNotFound)
		return
	}
	roomID := normRoomID(parts[0])
	mode := parts[1]

	token := tokenFromRequest(r)
	if token == "" {
		http.Error(w, "token missing — please log in again", http.StatusUnauthorized)
		return
	}

	res, err := h.verifyAndCache(token, roomID)
	if err != nil {
		if errors.Is(err, ErrInvalidToken) {
			http.Error(w, "invalid token — please log in again", http.StatusUnauthorized)
			return
		}
		log.Println("main verify failed:", err)
		http.Error(w, "voice service busy, try again", http.StatusServiceUnavailable)
		return
	}
	if !res.RoomExists {
		http.Error(w, "room not found", http.StatusNotFound)
		return
	}
	if res.Closed || res.Blocked {
		http.Error(w, "not allowed in this room", http.StatusForbidden)
		return
	}
	if res.RoomType == "game" && !res.InRoom {
		http.Error(w, "not allowed in this room", http.StatusForbidden)
		return
	}
	if !h.voiceOn.Load() {
		http.Error(w, "voice is turned off", http.StatusServiceUnavailable)
		return
	}
	if mode == "listen" && h.listenerCount(roomID) >= h.cfg.MaxListeners {
		http.Error(w, "room is full", http.StatusServiceUnavailable)
		return
	}

	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return // Upgrade ne khud HTTP error likh diya hota hai
	}
	if mode == "listen" {
		h.serveListen(conn, roomID, res.AccountID)
	} else {
		h.serveSpeak(conn, roomID, token, res)
	}
}

// serveListen — sirf sunna. Read loop sirf pong/close dekhta hai.
func (h *hub) serveListen(conn *websocket.Conn, roomID, accountID string) {
	l := &listener{
		accountID: accountID,
		conn:      conn,
		out:       make(chan frame, listenQueue),
		done:      make(chan struct{}),
	}
	conn.SetReadLimit(1024)
	armConn(conn)
	if err := writeText(conn, map[string]any{"type": "listening", "room_id": roomID}); err != nil {
		_ = conn.Close()
		return
	}
	h.attachListener(roomID, l)
	go l.writeLoop()
	go pingLoop(conn, l.done)
	defer func() {
		h.detachListener(roomID, l)
		l.close()
	}()

	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
		_ = conn.SetReadDeadline(time.Now().Add(pongWait))
	}
}

// serveSpeak — sirf bolna. Har frame par seat / mic / kick ki cache se check.
func (h *hub) serveSpeak(conn *websocket.Conn, roomID, token string, res verifyResult) {
	conn.SetReadLimit(maxFrameBytes + 64)
	armConn(conn)
	if err := writeText(conn, map[string]any{
		"type":     "speaking_ready",
		"room_id":  roomID,
		"has_seat": res.Seat >= 0,
	}); err != nil {
		_ = conn.Close()
		return
	}

	s := &speaker{
		accountID: res.AccountID,
		token:     token,
		conn:      conn,
		done:      make(chan struct{}),
	}
	room := h.attachSpeaker(roomID, s)
	go pingLoop(conn, s.done)
	defer func() {
		h.detachSpeaker(roomID, s)
		s.close()
	}()

	bk := newBucket(h.cfg.MaxFPS)
	var lastNoSeat time.Time

	for {
		mt, rd, err := conn.NextReader()
		if err != nil {
			return
		}
		_ = conn.SetReadDeadline(time.Now().Add(pongWait))
		if mt != websocket.BinaryMessage {
			continue
		}
		if !bk.allow() {
			st.dropped.Add(1)
			continue
		}
		payload, err := io.ReadAll(io.LimitReader(rd, maxFrameBytes+1))
		if err != nil || len(payload) < 3 || len(payload) > maxFrameBytes {
			continue
		}

		cur, err := h.resolveSpeaker(roomID, s.accountID, s.token)
		if errors.Is(err, ErrInvalidToken) {
			return // logout / token expire / account badla
		}
		if err != nil {
			continue // Main ka jawab nahi: frame drop (fail-closed)
		}
		if !cur.RoomExists || cur.Closed || cur.Blocked || (cur.RoomType == "game" && !cur.InRoom) {
			return // room khatam / kick / block / game se nikal gaya
		}
		if cur.Seat < 0 {
			if time.Since(lastNoSeat) >= 2*time.Second {
				lastNoSeat = time.Now()
				_ = conn.SetWriteDeadline(time.Now().Add(writeWait))
				_ = conn.WriteMessage(websocket.TextMessage, noSeatMsg)
			}
			continue
		}
		if !cur.MicOn || !h.voiceOn.Load() {
			continue // mic mute hai ya voice band: awaaz aage nahi jati
		}

		data := make([]byte, 1+len(payload))
		data[0] = byte(cur.Seat)
		copy(data[1:], payload)
		room.fanout(s.accountID, frame{at: time.Now().UnixNano(), data: data})
	}
}
