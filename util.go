package main

import (
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

// secretOK — header "X-API-Secret" ko constant-time compare karta hai.
func secretOK(r *http.Request, want string) bool {
	got := r.Header.Get("X-API-Secret")
	return got != "" && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

// normRoomID — room ID hamesha lowercase + trimmed (Main bhi yahi karta hai).
func normRoomID(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

// tokenFromRequest — token query (?token=) ya header (Authorization: Bearer) se.
func tokenFromRequest(r *http.Request) string {
	if t := strings.TrimSpace(r.URL.Query().Get("token")); t != "" {
		return t
	}
	if ah := r.Header.Get("Authorization"); strings.HasPrefix(ah, "Bearer ") {
		return strings.TrimSpace(strings.TrimPrefix(ah, "Bearer "))
	}
	return ""
}

// bucket — token bucket (har speaker ka apna; lock nahi chahiye, ek hi goroutine use karta hai).
type bucket struct {
	tokens float64
	max    float64
	last   time.Time
}

func newBucket(perSec int) *bucket {
	return &bucket{tokens: float64(perSec), max: float64(perSec)}
}

func (b *bucket) allow() bool {
	now := time.Now()
	if !b.last.IsZero() {
		b.tokens += now.Sub(b.last).Seconds() * b.max
		if b.tokens > b.max {
			b.tokens = b.max
		}
	}
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

func writeJSONStatus(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
