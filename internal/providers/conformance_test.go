package providers_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestOfflineConformance(t *testing.T) {
	runConformance(t, providers.NewOffline())
}

func TestOpenAIConformance(t *testing.T) {
	srv := mockOpenAI()
	defer srv.Close()
	runConformance(t, providers.NewOpenAI(srv.URL, "test-key", "mock"))
}

func TestAnthropicConformance(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"content":     []map[string]string{{"type": "text", "text": `{"answer":"complete","reasons":["ok"],"doubt":0.1,"cited_evidence":[]}`}},
			"stop_reason": "end_turn",
		})
	}))
	defer srv.Close()
	runConformance(t, providers.NewAnthropic(srv.URL, "test-key", "mock"))
}

func TestGeminiConformance(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []map[string]any{{
				"content":      map[string]any{"parts": []map[string]string{{"text": `{"answer":"complete","reasons":["ok"],"doubt":0.1,"cited_evidence":[]}`}}},
				"finishReason": "STOP",
			}},
		})
	}))
	defer srv.Close()
	runConformance(t, providers.NewGemini(srv.URL, "test-key", "mock"))
}

func TestXAIAndCompatibleConformance(t *testing.T) {
	srv := mockOpenAI()
	defer srv.Close()
	runConformance(t, providers.NewOpenAICompatible("xai", srv.URL, "test-key", "mock"))
	runConformance(t, providers.NewOpenAICompatible("openai-compatible", srv.URL, "test-key", "mock"))
}

func TestAuthErrorIsTypedAndHidesKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
	}))
	defer srv.Close()
	_, err := providers.NewOpenAI(srv.URL, "super-secret-key", "mock").Complete(context.Background(), providers.Request{})
	if err == nil {
		t.Fatal("expected auth error")
	}
	pe, ok := err.(*providers.ProviderError)
	if !ok || pe.Kind != providers.ErrAuth {
		t.Fatalf("got %#v", err)
	}
	if contains(err.Error(), "super-secret-key") {
		t.Fatal("api key leaked")
	}
}

func runConformance(t *testing.T, p providers.Provider) {
	t.Helper()
	resp, err := p.Complete(context.Background(), providers.Request{
		Instructions: "answer", AllowedAnswers: []string{"complete"}, ConfigurationID: "cfg",
		Snapshot: map[string]any{"facts": []any{}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if p.Name() != "offline" && (resp.Parsed == nil || resp.Parsed["answer"] == nil) {
		t.Fatalf("%s missing parsed answer: %#v", p.Name(), resp)
	}
	if p.Name() == "offline" && resp.Parsed["answer"] == nil {
		t.Fatal("offline missing answer")
	}
}

func mockOpenAI() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{
				"message":       map[string]string{"content": `{"answer":"complete","reasons":["ok"],"doubt":0.1,"cited_evidence":[]}`},
				"finish_reason": "stop",
			}},
		})
	}))
}

func contains(s, needle string) bool {
	return len(s) >= len(needle) && (s == needle || index(s, needle) >= 0)
}
func index(s, needle string) int {
	for i := 0; i+len(needle) <= len(s); i++ {
		if s[i:i+len(needle)] == needle {
			return i
		}
	}
	return -1
}
