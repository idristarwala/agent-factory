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

type stateCacheEntry struct {
	state map[string]any
	at    time.Time
}

// tenantCache keeps idempotency and last-seen state isolated per tenant and
// bounded by size and age. Callers must not treat cached state as remote proof.
type tenantCache struct {
	mu      sync.Mutex
	applied map[string]sendCacheEntry
	state   map[string]stateCacheEntry
}

func newTenantCache() *tenantCache {
	return &tenantCache{
		applied: map[string]sendCacheEntry{},
		state:   map[string]stateCacheEntry{},
	}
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

func (c *tenantCache) readState(tenant string) map[string]any {
	if c == nil {
		return map[string]any{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.evictLocked(time.Now())
	entry, ok := c.state[tenant]
	if !ok {
		return map[string]any{}
	}
	return cloneMap(entry.state)
}

func (c *tenantCache) writeState(tenant string, state map[string]any) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	c.evictLocked(now)
	c.state[tenant] = stateCacheEntry{state: cloneMap(state), at: now}
	c.trimStateLocked()
}

func (c *tenantCache) mergeState(tenant string, content map[string]any) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	c.evictLocked(now)
	current := map[string]any{}
	if entry, ok := c.state[tenant]; ok {
		current = cloneMap(entry.state)
	}
	for k, v := range content {
		current[k] = v
	}
	c.state[tenant] = stateCacheEntry{state: current, at: now}
	c.trimStateLocked()
}

func (c *tenantCache) replaceState(tenant string, content, prior map[string]any) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	if prior != nil {
		c.state[tenant] = stateCacheEntry{state: cloneMap(prior), at: now}
		c.trimStateLocked()
		return
	}
	current := map[string]any{}
	if entry, ok := c.state[tenant]; ok {
		current = cloneMap(entry.state)
	}
	for k := range content {
		delete(current, k)
	}
	c.state[tenant] = stateCacheEntry{state: current, at: now}
	c.trimStateLocked()
}

func (c *tenantCache) appliedCount() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.evictLocked(time.Now())
	return len(c.applied)
}

func (c *tenantCache) evictLocked(now time.Time) {
	for key, entry := range c.applied {
		if now.Sub(entry.at) > targetCacheTTL {
			delete(c.applied, key)
		}
	}
	for tenant, entry := range c.state {
		if now.Sub(entry.at) > targetCacheTTL {
			delete(c.state, tenant)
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

func (c *tenantCache) trimStateLocked() {
	for len(c.state) > targetCacheLimit {
		var oldestKey string
		var oldest time.Time
		first := true
		for key, entry := range c.state {
			if first || entry.at.Before(oldest) {
				oldestKey = key
				oldest = entry.at
				first = false
			}
		}
		delete(c.state, oldestKey)
	}
}
