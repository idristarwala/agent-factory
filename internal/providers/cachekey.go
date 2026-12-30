package providers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

type cacheIdentityKey struct{}

// CacheIdentity is the sticky prompt-cache routing identity for one caller.
type CacheIdentity struct {
	RunID string
	Role  string
	Model string
}

// WithCacheIdentity stores cache-key identity on ctx.
func WithCacheIdentity(ctx context.Context, id CacheIdentity) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, cacheIdentityKey{}, id)
}

// CacheIdentityFrom returns the identity stored on ctx.
func CacheIdentityFrom(ctx context.Context) CacheIdentity {
	if ctx == nil {
		return CacheIdentity{}
	}
	id, _ := ctx.Value(cacheIdentityKey{}).(CacheIdentity)
	return id
}

// PromptCacheKey derives a deterministic key from run, role, and model.
func PromptCacheKey(id CacheIdentity) string {
	run := strings.TrimSpace(id.RunID)
	role := strings.TrimSpace(id.Role)
	model := strings.TrimSpace(id.Model)
	if run == "" && role == "" && model == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(run + ":" + role + ":" + model))
	return "af_" + hex.EncodeToString(sum[:16])
}

func shouldSendCacheKey(kind, base, model string) bool {
	if DefaultModelFacts().Has(kind, model, CapCacheKey) || DefaultModelFacts().Has(kind, model, CapParam) {
		if fact, ok := DefaultModelFacts().Get(kind, model, CapParam); ok && strings.Contains(strings.ToLower(fact.Detail), "prompt_cache_key") {
			return false
		}
		if DefaultModelFacts().Has(kind, model, CapCacheKey) {
			return false
		}
	}
	lower := strings.ToLower(base + " " + kind)
	if strings.Contains(lower, "ollama") || strings.Contains(lower, "127.0.0.1:11434") {
		return false
	}
	switch kind {
	case "openai", "openai-compatible", "xai":
		return true
	default:
		return false
	}
}
