package target

import (
	"context"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/idristarwala/agent-factory/internal/store"
)

const (
	targetCacheLimit = 256
	targetCacheTTL   = 24 * time.Hour
	targetTenantSep  = "\x00"
)

type sendCacheEntry struct {
	result SendResult
	at     time.Time
}

// tenantCache keeps idempotency entries isolated per tenant and bounded by
// size and age. Cached sends are not remote proof of delivery.
type tenantCache struct {
	mu      sync.Mutex
	applied map[string]sendCacheEntry
}

func newTenantCache() *tenantCache {
	return &tenantCache{applied: map[string]sendCacheEntry{}}
}

func tenantFrom(ctx context.Context) string {
	if ctx != nil {
		if id := store.TenantFromContext(ctx); id != "" {
			return id
		}
	}
	return strings.TrimSpace(os.Getenv("AGENT_FACTORY_TENANT_ID"))
}

func cacheKey(tenant, key string) string {
	return tenant + targetTenantSep + key
}

func (c *tenantCache) lookupApplied(tenant, key string) (SendResult, bool) {
	if c == nil {
		return SendResult{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.evictLocked(time.Now())
	entry, ok := c.applied[cacheKey(tenant, key)]
	if !ok {
		return SendResult{}, false
	}
	copied := entry.result
	return copied, true
}

func (c *tenantCache) rememberApplied(tenant, key string, result SendResult) {
	if c == nil || key == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	c.evictLocked(now)
	c.applied[cacheKey(tenant, key)] = sendCacheEntry{result: result, at: now}
	c.trimAppliedLocked()
}

func (c *tenantCache) forgetApplied(tenant, key string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.applied, cacheKey(tenant, key))
}

func (c *tenantCache) evictLocked(now time.Time) {
	for key, entry := range c.applied {
		if now.Sub(entry.at) > targetCacheTTL {
			delete(c.applied, key)
		}
	}
}

func (c *tenantCache) trimAppliedLocked() {
	for len(c.applied) > targetCacheLimit {
		var oldestKey string
		var oldest time.Time
		first := true
		for key, entry := range c.applied {
			if first || entry.at.Before(oldest) {
				oldestKey = key
				oldest = entry.at
				first = false
			}
		}
		delete(c.applied, oldestKey)
	}
}
