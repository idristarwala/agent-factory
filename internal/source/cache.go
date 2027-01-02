package source

import (
	"sync"
	"time"
)

type cacheEntry struct {
	lookup Lookup
	until  time.Time
}

const (
	maxCacheEntries    = 4096
	cacheSweepInterval = time.Minute
)

// ttlCache holds at most maxCacheEntries lookups. Keys include the case, so
// most entries are never asked for again and only a sweep removes them.
type ttlCache struct {
	mu        sync.Mutex
	items     map[string]cacheEntry
	nextSweep time.Time
}

func newTTLCache() *ttlCache {
	return &ttlCache{items: map[string]cacheEntry{}}
}

func (c *ttlCache) get(key string) (Lookup, bool) {
	if c == nil {
		return Lookup{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	item, ok := c.items[key]
	if !ok || time.Now().After(item.until) {
		if ok {
			delete(c.items, key)
		}
		return Lookup{}, false
	}
	return item.lookup, true
}

func (c *ttlCache) put(key string, lookup Lookup, ttl time.Duration) {
	if c == nil || ttl <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	_, replaces := c.items[key]
	full := !replaces && len(c.items) >= maxCacheEntries
	if full || now.After(c.nextSweep) {
		c.sweep(now, full)
	}
	c.items[key] = cacheEntry{lookup: lookup, until: now.Add(ttl)}
}

// sweep drops expired entries. If none had expired and room is needed, it drops
// the entry that expires first.
func (c *ttlCache) sweep(now time.Time, makeRoom bool) {
	c.nextSweep = now.Add(cacheSweepInterval)
	before, oldest := len(c.items), ""
	var oldestUntil time.Time
	for key, item := range c.items {
		if now.After(item.until) {
			delete(c.items, key)
		} else if oldestUntil.IsZero() || item.until.Before(oldestUntil) {
			oldest, oldestUntil = key, item.until
		}
	}
	if makeRoom && len(c.items) == before {
		delete(c.items, oldest)
	}
}
