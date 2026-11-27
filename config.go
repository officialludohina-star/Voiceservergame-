package main

import (
	"log"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config — saari settings Railway ke Environment Variables se aati hain.
// Code mein koi secret nahi likha.
type Config struct {
	Port          string
	APISecret     string        // Main server ke API_SECRET ke SAME hona chahiye
	MainServerURL string        // e.g. https://main-xyz.up.railway.app (aakhir mein "/" na ho)
	VerifyTTL     time.Duration // verify cache kitni der tak valid rahe
	VerifyTimeout time.Duration // Main ka jawab itni der mein na aaye to frame drop
	MaxListeners  int           // ek room mein max LISTEN sockets
	MaxFPS        int           // ek speaker ke max frames/second
}

func loadConfig() Config {
	cfg := Config{
		Port:          envStr("PORT", "8080"),
		APISecret:     envStr("API_SECRET", ""),
		MainServerURL: strings.TrimRight(envStr("MAIN_SERVER_URL", ""), "/"),
		VerifyTTL:     time.Duration(envInt("VERIFY_CACHE_TTL_MS", 5000)) * time.Millisecond,
		VerifyTimeout: time.Duration(envInt("VERIFY_TIMEOUT_MS", 1500)) * time.Millisecond,
		MaxListeners:  envInt("MAX_LISTENERS_PER_ROOM", 300),
		MaxFPS:        envInt("MAX_FRAMES_PER_SEC", 150),
	}
	if cfg.APISecret == "" {
		log.Fatal("API_SECRET set nahi hai (Main server wali same value yahan bhi dein)")
	}
	if cfg.MainServerURL == "" {
		log.Fatal("MAIN_SERVER_URL set nahi hai")
	}
	if cfg.VerifyTTL < 500*time.Millisecond {
		cfg.VerifyTTL = 500 * time.Millisecond
	}
	return cfg
}

func envStr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	if n, err := strconv.Atoi(strings.TrimSpace(os.Getenv(key))); err == nil {
		return n
	}
	return def
}
