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
	mu       sync.RWMutex
	m        map[string]cacheEntry
	ttl      time.Duration
	inflight map[string]time.Time // key -> (zero = refresh chal raha hai) | (future = fail hua, itni der tak dobara koshish nahi)
}

type cacheEntry struct {
	res     verifyResult
	expires time.Time // soft: iske baad jawab "purana" hai — background mein naya mangwate hain, awaaz phir bhi chalti rehti hai
	hard    time.Time // hard: iske baad purana jawab kabhi istemal nahi hota (fail-closed)
}

// staleGrace — soft TTL ke baad itni der tak purana jawab chalta hai (Main slow / down ho to awaaz foran na ruke).
// Kick / mute ka asar Main ke event se foran, warna zyada se zyada TTL + (refresh mein lagne wala waqt).
const staleGrace = 10 * time.Second

// refreshRetry — background refresh fail ho to itni der dobara koshish nahi (Main par har frame ke saath request na jaye).
const refreshRetry = time.Second

const (
	cacheMiss  = 0 // entry nahi / hard expire — Main se poochna padega
	cacheFresh = 1 // taaza
	cacheStale = 2 // purana par istemal ke qabil — background refresh chalao
)

func newVerifyCache(ttl time.Duration) *verifyCache {
	return &verifyCache{m: map[string]cacheEntry{}, ttl: ttl, inflight: map[string]time.Time{}}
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

// lookup — taaza / purana-par-chalne-layak / miss. (Audio ke har frame par yahi bulaya jata hai: sirf RLock.)
func (c *verifyCache) lookup(key string) (verifyResult, int) {
	c.mu.RLock()
	e, ok := c.m[key]
	c.mu.RUnlock()
	if !ok {
		return verifyResult{}, cacheMiss
	}
	now := time.Now()
	if now.Before(e.expires) {
		return e.res, cacheFresh
	}
	if now.Before(e.hard) {
		return e.res, cacheStale
	}
	return verifyResult{}, cacheMiss
}

func (c *verifyCache) put(key string, res verifyResult) {
	now := time.Now()
	c.mu.Lock()
	c.m[key] = cacheEntry{res: res, expires: now.Add(c.ttl), hard: now.Add(c.ttl + staleGrace)}
	c.mu.Unlock()
}

// beginRefresh — true = is key ka background refresh ab aap shuru karen. Ek key ka ek hi refresh chalta hai,
// aur fail hone ke baad refreshRetry tak koi nahi (warna har audio frame Main par request bana deta).
func (c *verifyCache) beginRefresh(key string) bool {
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if until, busy := c.inflight[key]; busy {
		if until.IsZero() || now.Before(until) {
			return false
		}
	}
	c.inflight[key] = time.Time{}
	return true
}

func (c *verifyCache) endRefresh(key string, ok bool) {
	c.mu.Lock()
	if ok {
		delete(c.inflight, key)
	} else {
		c.inflight[key] = time.Now().Add(refreshRetry)
	}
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
		if now.After(e.hard) {
			delete(c.m, k)
		}
	}
	for k, until := range c.inflight {
		if !until.IsZero() && now.After(until) {
			delete(c.inflight, k)
		}
	}
	c.mu.Unlock()
}
