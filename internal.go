package main

import (
	"encoding/json"
	"io"
	"net/http"
)

// voiceEvent — Main server se aaya event (POST /internal/voice/events, header X-API-Secret).
//   invalidate   : ek account ka cache hatao (mic / seat badla)
//   room_changed : room ki saari cache entries hatao (seat / member list badli)
//   kick         : account ke sockets foran band (kick / leave / block / ban)
//   room_closed  : room khatam, sab sockets band
//   voice_enabled: panel se voice on/off
type voiceEvent struct {
	Type      string `json:"type"`
	RoomID    string `json:"room_id,omitempty"`
	AccountID string `json:"account_id,omitempty"`
	Enabled   *bool  `json:"enabled,omitempty"`
}

func (h *hub) handleEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	if !secretOK(r, h.cfg.APISecret) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	var ev voiceEvent
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&ev); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	roomID := normRoomID(ev.RoomID)

	switch ev.Type {
	case "invalidate":
		h.cache.drop(cacheKey(roomID, ev.AccountID))
	case "room_changed":
		h.cache.dropRoom(roomID)
	case "kick":
		h.kickAccount(roomID, ev.AccountID)
	case "room_closed":
		h.closeRoom(roomID)
	case "voice_enabled":
		if ev.Enabled != nil {
			h.voiceOn.Store(*ev.Enabled)
		}
	default:
		http.Error(w, "unknown event type", http.StatusBadRequest)
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok"))
}
