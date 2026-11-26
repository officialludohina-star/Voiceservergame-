package main

import (
	"strings"
	"sync"
	"time"
)

// verifyCache — (room + account) ka verify jawab kuch seconds (TTL) tak memory mein.
// Har audio packet par Main ko request nahi jati; TTL khatam hone par hi dobara poochte hain.
// Main ke events (kick / invalidate / room_changed) aane par entry turant hat jati hai.
type verifyCache struct {
	mu  sync.RWMutex
	m   map[string]cacheEntry
	ttl time.Duration
}

type cacheEntry struct {
	res     verifyResult
	expires time.Time
}

func newVerifyCache(ttl time.Duration) *verifyCache {
	return &verifyCache{m: map[string]cacheEntry{}, ttl: ttl}
}

func cacheKey(roomID, accountID string) string {
	return roomID + "|" + accountID
}

func (c *verifyCache) get(key string) (verifyResult, bool) {
	c.mu.RLock()
	e, ok := c.m[key]
	c.mu.RUnlock()
	if !ok || time.Now().After(e.expires) {
		return verifyResult{}, false
	}
	return e.res, true
}

func (c *verifyCache) put(key string, res verifyResult) {
	c.mu.Lock()
	c.m[key] = cacheEntry{res: res, expires: time.Now().Add(c.ttl)}
	c.mu.Unlock()
}

func (c *verifyCache) drop(key string) {
	c.mu.Lock()
	delete(c.m, key)
	c.mu.Unlock()
}

// dropRoom — us room ki saari entries (seat / mute badalne par).
func (c *verifyCache) dropRoom(roomID string) {
	prefix := roomID + "|"
	c.mu.Lock()
	for k := range c.m {
		if strings.HasPrefix(k, prefix) {
			delete(c.m, k)
		}
	}
	c.mu.Unlock()
}

// sweep — expire ho chuki entries hatao (memory na barhe).
func (c *verifyCache) sweep() {
	now := time.Now()
	c.mu.Lock()
	for k, e := range c.m {
		if now.After(e.expires) {
			delete(c.m, k)
		}
	}
	c.mu.Unlock()
}
