package providers

import "testing"

func TestPromptCacheKeyStableAndDistinct(t *testing.T) {
	a := PromptCacheKey(CacheIdentity{RunID: "run-1", Role: "worker", Model: "gpt"})
	b := PromptCacheKey(CacheIdentity{RunID: "run-1", Role: "worker", Model: "gpt"})
	c := PromptCacheKey(CacheIdentity{RunID: "run-1", Role: "judge", Model: "gpt"})
	d := PromptCacheKey(CacheIdentity{RunID: "run-2", Role: "worker", Model: "gpt"})
	if a == "" || a != b {
		t.Fatalf("same identity should reuse key: %q %q", a, b)
	}
	if a == c || a == d {
		t.Fatal("different role or run must not share a cache key")
	}
}

func TestShouldSendCacheKeySkipsOllama(t *testing.T) {
	if shouldSendCacheKey("openai-compatible", "http://127.0.0.1:11434/v1", "llama") {
		t.Fatal("ollama should skip prompt_cache_key")
	}
	if !shouldSendCacheKey("openai", "https://api.openai.com/v1", "gpt-4.1") {
		t.Fatal("openai should send prompt_cache_key")
	}
}
