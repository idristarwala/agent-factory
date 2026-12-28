package source

import (
	"sync"
	"time"
)

type cacheEntry struct {
	lookup Lookup
	until  time.Time
}

type ttlCache struct {
	mu    sync.Mutex
	items map[string]cacheEntry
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
	c.items[key] = cacheEntry{lookup: lookup, until: time.Now().Add(ttl)}
	c.mu.Unlock()
}
