package main

import (
	"log"
	"net/http"
	"time"
)

// Voice Server — sirf awaaz (LISTEN / SPEAK). Database se baat nahi karta;
// user / room / seat / mute ki sachchai Main server se leta hai (aur cache karta hai).
func main() {
	cfg := loadConfig()
	h := newHub(cfg)

	mux := http.NewServeMux()
	mux.HandleFunc("/ws/room/", h.handleRoomWS)             // wss://<host>/ws/room/<roomID>/listen|speak?token=...
	mux.HandleFunc("/internal/voice/events", h.handleEvents) // Main -> Voice (secret ke saath)
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok voice-server"))
	})

	go h.statsLoop()

	srv := &http.Server{
		Addr:              "0.0.0.0:" + cfg.Port,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	log.Printf("voice-server port %s par chal raha hai | main=%s | cache TTL=%s", cfg.Port, cfg.MainServerURL, cfg.VerifyTTL)
	log.Fatal(srv.ListenAndServe())
}

// statsLoop — har minute: cache saaf, aur ek line ka status log.
func (h *hub) statsLoop() {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for range t.C {
		h.cache.sweep()
		h.mu.Lock()
		rooms := len(h.rooms)
		h.mu.Unlock()
		log.Printf("stats rooms=%d relayed=%d dropped=%d verify=%d verify_err=%d voice_on=%v",
			rooms, st.relayed.Load(), st.dropped.Load(), st.verifyCalls.Load(), st.verifyErrs.Load(), h.voiceOn.Load())
	}
}
