package main

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

const (
	maxFrameBytes = 2048                   // ek Opus packet ka max (seq ke saath)
	listenQueue   = 100                    // listener ki queue (~2 sec ke frames)
	maxFrameAge   = 500 * time.Millisecond // is se purana frame bajaya nahi jata (live awaaz)
	writeWait     = 10 * time.Second
)

// st — sirf ginti (log ke liye, koi lock nahi).
var st struct {
	relayed, dropped, verifyCalls, verifyErrs atomic.Int64
}

// frame — ek packet. data = [1 byte seat/slot][2 byte seq][opus]. Sab listeners ek hi buffer share karte hain.
type frame struct {
	at   int64 // unix nano
	data []byte
}

// ---------------- listener (sunne wala) ----------------

type listener struct {
	accountID string
	conn      *websocket.Conn
	out       chan frame
	done      chan struct{}
	once      sync.Once
}

// push — non-blocking. Queue bhari ho to SABSE PURANA frame phenk kar naya rakhte hain.
func (l *listener) push(f frame) {
	select {
	case l.out <- f:
		return
	default:
	}
	select {
	case <-l.out:
		st.dropped.Add(1)
	default:
	}
	select {
	case l.out <- f:
	default:
		st.dropped.Add(1)
	}
}

func (l *listener) close() {
	l.once.Do(func() {
		close(l.done)
		_ = l.conn.Close()
	})
}

// writeLoop — is socket par data likhne wala akela goroutine.
func (l *listener) writeLoop() {
	for {
		select {
		case <-l.done:
			return
		case f := <-l.out:
			if time.Since(time.Unix(0, f.at)) > maxFrameAge {
				st.dropped.Add(1)
				continue
			}
			_ = l.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if err := l.conn.WriteMessage(websocket.BinaryMessage, f.data); err != nil {
				l.close()
				return
			}
		}
	}
}

// ---------------- speaker (bolne wala) ----------------

type speaker struct {
	accountID string
	token     string
	conn      *websocket.Conn
	done      chan struct{}
	once      sync.Once
}

func (s *speaker) close() {
	s.once.Do(func() {
		close(s.done)
		_ = s.conn.Close()
	})
}

// ---------------- room ----------------

type voiceRoom struct {
	id        string
	dead      bool // true = map se hat chuka (dobara use na ho)
	listeners map[string]*listener
	speakers  map[string]*speaker
	mu        sync.Mutex
}

func newVoiceRoom(id string) *voiceRoom {
	return &voiceRoom{
		id:        id,
		listeners: map[string]*listener{},
		speakers:  map[string]*speaker{},
	}
}

// fanout — speaker ki awaaz room ke baaki sab listeners tak (apni wapis nahi).
// Lock sirf listeners ki list copy karne tak hai; frame bhejna lock ke bahar.
func (r *voiceRoom) fanout(from string, f frame) {
	r.mu.Lock()
	targets := make([]*listener, 0, len(r.listeners))
	for acc, l := range r.listeners {
		if acc != from {
			targets = append(targets, l)
		}
	}
	r.mu.Unlock()
	for _, l := range targets {
		l.push(f)
	}
	st.relayed.Add(1)
}

// ---------------- hub (saare rooms) ----------------

type hub struct {
	cfg     Config
	main    *mainClient
	cache   *verifyCache
	mu      sync.Mutex // lock order: hub.mu -> voiceRoom.mu (kabhi ulta nahi)
	rooms   map[string]*voiceRoom
	voiceOn atomic.Bool
}

func newHub(cfg Config) *hub {
	h := &hub{
		cfg:   cfg,
		main:  newMainClient(cfg),
		cache: newVerifyCache(cfg.VerifyTTL),
		rooms: map[string]*voiceRoom{},
	}
	h.voiceOn.Store(true) // Main ka jawab aane tak voice chalu maante hain
	return h
}

func (h *hub) getRoom(roomID string) *voiceRoom {
	h.mu.Lock()
	defer h.mu.Unlock()
	r := h.rooms[roomID]
	if r == nil {
		r = newVoiceRoom(roomID)
		h.rooms[roomID] = r
	}
	return r
}

// dropIfEmptyLocked — h.mu aur r.mu dono pakad kar bulao. Khali room memory se hata do.
func (h *hub) dropIfEmptyLocked(roomID string, r *voiceRoom) {
	if len(r.listeners) == 0 && len(r.speakers) == 0 {
		r.dead = true
		if h.rooms[roomID] == r {
			delete(h.rooms, roomID)
		}
	}
}

func (h *hub) listenerCount(roomID string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	r := h.rooms[roomID]
	if r == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.listeners)
}

func (h *hub) attachListener(roomID string, l *listener) {
	for {
		r := h.getRoom(roomID)
		r.mu.Lock()
		if r.dead {
			r.mu.Unlock()
			continue
		}
		old := r.listeners[l.accountID]
		r.listeners[l.accountID] = l
		r.mu.Unlock()
		if old != nil {
			old.close() // naya connection aate hi purana (zombie) socket band
		}
		return
	}
}

func (h *hub) detachListener(roomID string, l *listener) {
	h.mu.Lock()
	defer h.mu.Unlock()
	r := h.rooms[roomID]
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.listeners[l.accountID] == l {
		delete(r.listeners, l.accountID)
	}
	h.dropIfEmptyLocked(roomID, r)
}

// attachSpeaker — speaker ko room se jodta hai aur us room ka pointer deta hai (fanout ke liye).
func (h *hub) attachSpeaker(roomID string, s *speaker) *voiceRoom {
	for {
		r := h.getRoom(roomID)
		r.mu.Lock()
		if r.dead {
			r.mu.Unlock()
			continue
		}
		old := r.speakers[s.accountID]
		r.speakers[s.accountID] = s
		r.mu.Unlock()
		if old != nil {
			old.close()
		}
		return r
	}
}

func (h *hub) detachSpeaker(roomID string, s *speaker) {
	h.mu.Lock()
	defer h.mu.Unlock()
	r := h.rooms[roomID]
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.speakers[s.accountID] == s {
		delete(r.speakers, s.accountID)
	}
	h.dropIfEmptyLocked(roomID, r)
}

// kickAccount — is account ke LISTEN + SPEAK sockets foran band (kick / leave / block).
func (h *hub) kickAccount(roomID, accountID string) {
	h.cache.drop(cacheKey(roomID, accountID))
	h.mu.Lock()
	r := h.rooms[roomID]
	if r == nil {
		h.mu.Unlock()
		return
	}
	r.mu.Lock()
	l := r.listeners[accountID]
	s := r.speakers[accountID]
	delete(r.listeners, accountID)
	delete(r.speakers, accountID)
	h.dropIfEmptyLocked(roomID, r)
	r.mu.Unlock()
	h.mu.Unlock()
	if l != nil {
		l.close()
	}
	if s != nil {
		s.close()
	}
}

// closeRoom — room khatam: sab sockets band aur room memory se saaf.
func (h *hub) closeRoom(roomID string) {
	h.cache.dropRoom(roomID)
	h.mu.Lock()
	r := h.rooms[roomID]
	if r == nil {
		h.mu.Unlock()
		return
	}
	delete(h.rooms, roomID)
	r.mu.Lock()
	r.dead = true
	ls := make([]*listener, 0, len(r.listeners))
	for _, l := range r.listeners {
		ls = append(ls, l)
	}
	ss := make([]*speaker, 0, len(r.speakers))
	for _, s := range r.speakers {
		ss = append(ss, s)
	}
	r.listeners = map[string]*listener{}
	r.speakers = map[string]*speaker{}
	r.mu.Unlock()
	h.mu.Unlock()
	for _, l := range ls {
		l.close()
	}
	for _, s := range ss {
		s.close()
	}
}
