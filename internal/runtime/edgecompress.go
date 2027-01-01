package runtime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

// EdgeCompressConfig is the opt-in lightweight compression stage.
type EdgeCompressConfig = model.EdgeCompressConfig

type edgeCacheEntry struct {
	text string
}

var (
	edgeMu    sync.Mutex
	edgeCache = map[string]edgeCacheEntry{}
)

func edgeCacheKey(tool, key, raw string) string {
	sum := sha256.Sum256([]byte(tool + "\x00" + key + "\x00" + raw))
	return hex.EncodeToString(sum[:])
}

func (r *Runner) CompressToolOutput(ctx context.Context, d model.Domain, toolName, raw string) string {
	cfg := d.EdgeCompress
	if !cfg.Enabled {
		return raw
	}
	if cfg.ByteThreshold <= 0 {
		cfg.ByteThreshold = 4000
	}
	if len(raw) < cfg.ByteThreshold {
		return raw
	}
	if exactReadTools[toolName] {
		return raw
	}
	cacheKey := edgeCacheKey(toolName, d.ID, raw)
	edgeMu.Lock()
	if hit, ok := edgeCache[cacheKey]; ok {
		edgeMu.Unlock()
		return hit.text
	}
	edgeMu.Unlock()

	compressed, err := r.RunEdgeCompressor(ctx, d, toolName, raw, cfg)
	if err != nil || strings.TrimSpace(compressed) == "" {
		return raw
	}
	compressed = preserveExemptJSON(raw, compressed)
	edgeMu.Lock()
	edgeCache[cacheKey] = edgeCacheEntry{text: compressed}
	edgeMu.Unlock()
	return compressed
}

func (r *Runner) RunEdgeCompressor(ctx context.Context, d model.Domain, toolName, raw string, cfg EdgeCompressConfig) (string, error) {
	if r.host.EdgeCompressor() != nil {
		return r.host.EdgeCompressor()(ctx, toolName, raw)
	}
	provider := r.host.Provider()
	if r.host.Roles().Worker != nil {
		provider = r.host.Roles().Worker
	}
	if provider == nil {
		return raw, nil
	}
	if cfg.TimeoutMS <= 0 {
		cfg.TimeoutMS = 2500
	}
	if cfg.MaxOutputChars <= 0 {
		cfg.MaxOutputChars = 1200
	}
	if ctx == nil {
		ctx = context.Background()
	}
	cctx, cancel := context.WithTimeout(ctx, time.Duration(cfg.TimeoutMS)*time.Millisecond)
	defer cancel()
	sample := raw
	if len(sample) > 12000 {
		sample = sample[:12000]
	}
	req := providers.Request{
		Purpose:      "edge_compress",
		Instructions: "Compress the tool output for a later model call. Keep errors, paths, identifiers, and diagnostics. Return plain text only.",
		Snapshot:     map[string]any{"tool": toolName, "text": sample, "domain_id": d.ID},
		MaxTokens:    400,
	}
	resp, err := provider.Complete(cctx, req)
	if err != nil {
		return "", err
	}
	text := strings.TrimSpace(resp.Text)
	if text == "" && resp.Parsed != nil {
		if v, ok := resp.Parsed["text"].(string); ok {
			text = v
		} else {
			encoded, _ := json.Marshal(resp.Parsed)
			text = string(encoded)
		}
	}
	if cfg.MaxOutputChars > 0 && len(text) > cfg.MaxOutputChars {
		text = text[:cfg.MaxOutputChars]
	}
	return text, nil
}
