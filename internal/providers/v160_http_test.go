package providers_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestPromptCacheKeyInjectedOnCompatibleRequests(t *testing.T) {
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var got map[string]any
		_ = json.NewDecoder(r.Body).Decode(&got)
		bodies = append(bodies, got)
		writeOpenAI(w, `{"answer":"complete","reasons":["ok"],"doubt":0.1,"cited_evidence":[]}`)
	}))
	defer srv.Close()
	p := providers.NewOpenAICompatible("openai-compatible", srv.URL, "k", "mock-cache")
	ctx := providers.WithCacheIdentity(context.Background(), providers.CacheIdentity{RunID: "run-a", Role: "worker", Model: "mock-cache"})
	if _, err := p.Complete(ctx, providers.Request{Purpose: "turn"}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Complete(ctx, providers.Request{Purpose: "turn"}); err != nil {
		t.Fatal(err)
	}
	if len(bodies) != 2 {
		t.Fatalf("calls %d", len(bodies))
	}
	k1, _ := bodies[0]["prompt_cache_key"].(string)
	k2, _ := bodies[1]["prompt_cache_key"].(string)
	if k1 == "" || k1 != k2 {
		t.Fatalf("cache keys %q %q", k1, k2)
	}
}

func TestModelFactsRetryOnceAndLeaveUnknownErrors(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		var got map[string]any
		_ = json.NewDecoder(r.Body).Decode(&got)
		if n == 1 {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"this model does not support tools"}}`))
			return
		}
		if _, ok := got["tools"]; ok {
			t.Errorf("retry still sent tools: %#v", got["tools"])
		}
		writeOpenAI(w, `{"answer":"complete","reasons":["ok"],"doubt":0.1,"cited_evidence":[]}`)
	}))
	defer srv.Close()
	p := providers.NewOpenAICompatible("openai-compatible", srv.URL, "k", "learn-tools")
	_, err := p.Complete(context.Background(), providers.Request{
		Purpose: "turn",
		Tools:   []providers.ToolDef{{Type: "function", Function: providers.ToolFunction{Name: "lookup"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("expected one retry, calls=%d", calls.Load())
	}

	unknown := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"billing exploded"}}`))
	}))
	defer unknown.Close()
	p2 := providers.NewOpenAICompatible("openai-compatible", unknown.URL, "k", "learn-unknown")
	if _, err := p2.Complete(context.Background(), providers.Request{Purpose: "turn"}); err == nil {
		t.Fatal("unrecognized error must propagate")
	}
}
