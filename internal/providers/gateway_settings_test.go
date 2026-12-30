package providers_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/redact"
)

func TestProviderExtraHeadersAreSentAndRedacted(t *testing.T) {
	secret := "gateway-secret-header-value"
	t.Setenv("OPENAI_COMPATIBLE_HEADERS", `{"X-Gateway-Key":"`+secret+`","HTTP-Referer":"https://example.test"}`)
	var gotKey, gotReferer, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey = r.Header.Get("X-Gateway-Key")
		gotReferer = r.Header.Get("HTTP-Referer")
		gotAuth = r.Header.Get("Authorization")
		http.Error(w, "upstream rejected "+secret, http.StatusUnauthorized)
	}))
	defer srv.Close()

	_, err := providers.NewOpenAICompatible("openai-compatible", srv.URL, "k", "mock").Complete(context.Background(), providers.Request{})
	if err == nil {
		t.Fatal("expected provider error")
	}
	if gotKey != secret {
		t.Fatalf("X-Gateway-Key=%q", gotKey)
	}
	if gotReferer != "https://example.test" {
		t.Fatalf("HTTP-Referer=%q", gotReferer)
	}
	if gotAuth != "Bearer k" {
		t.Fatalf("Authorization=%q", gotAuth)
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("error leaked header secret: %v", err)
	}
	if !strings.Contains(redact.Text("leak "+secret), "[redacted]") {
		t.Fatal("header value was not registered with the redactor")
	}
}

func TestMaxCompletionTokensField(t *testing.T) {
	t.Setenv("AGENT_FACTORY_USE_MAX_COMPLETION_TOKENS", "true")
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		writeOpenAI(w, `{"answer":"complete","reasons":["ok"],"doubt":0.1,"cited_evidence":[]}`)
	}))
	defer srv.Close()
	if _, err := providers.NewOpenAI(srv.URL, "k", "mock").Complete(context.Background(), providers.Request{}); err != nil {
		t.Fatal(err)
	}
	if got["max_completion_tokens"] != float64(8192) {
		t.Fatalf("max_completion_tokens=%v payload=%v", got["max_completion_tokens"], got)
	}
	if _, ok := got["max_tokens"]; ok {
		t.Fatalf("max_tokens should be omitted when max_completion_tokens is configured: %v", got)
	}
}

func TestProviderMaxTokensFieldOverride(t *testing.T) {
	t.Setenv("AGENT_FACTORY_MAX_TOKENS_FIELD", "max_tokens")
	t.Setenv("OPENAI_COMPATIBLE_MAX_TOKENS_FIELD", "max_completion_tokens")
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		writeOpenAI(w, `{"answer":"complete","reasons":["ok"],"doubt":0.1,"cited_evidence":[]}`)
	}))
	defer srv.Close()
	if _, err := providers.NewOpenAICompatible("openai-compatible", srv.URL, "k", "mock").Complete(context.Background(), providers.Request{}); err != nil {
		t.Fatal(err)
	}
	if got["max_completion_tokens"] != float64(8192) {
		t.Fatalf("provider override lost: %v", got)
	}
}

func TestGeminiSingleMessageIncludesRole(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []map[string]any{{
				"content":      map[string]any{"parts": []map[string]string{{"text": `{"answer":"complete","reasons":["ok"],"doubt":0.1,"cited_evidence":[]}`}}},
				"finishReason": "STOP",
			}},
		})
	}))
	defer srv.Close()
	if _, err := providers.NewGemini(srv.URL, "k", "mock").Complete(context.Background(), providers.Request{}); err != nil {
		t.Fatal(err)
	}
	contents, _ := got["contents"].([]any)
	if len(contents) != 1 {
		t.Fatalf("contents=%#v", contents)
	}
	msg, _ := contents[0].(map[string]any)
	if msg["role"] != "user" {
		t.Fatalf("single Gemini message missing role: %#v", msg)
	}
}

func TestInvalidProviderHeadersFailFast(t *testing.T) {
	t.Setenv("AGENT_FACTORY_PROVIDER_HEADERS", "{not-json")
	if err := providers.ValidateEnv(); err == nil {
		t.Fatal("expected invalid headers to fail")
	}
}

func TestRoleHeadersCreateOverride(t *testing.T) {
	secret := "role-header-secret"
	t.Setenv("AGENT_FACTORY_WORKER_HEADERS", "X-Worker-Key: "+secret)
	t.Setenv("OPENAI_COMPATIBLE_BASE_URL", "http://127.0.0.1:9")
	live := providers.NewOpenAICompatible("openai-compatible", "http://127.0.0.1:9", "k", "global-model")
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("X-Worker-Key")
		writeOpenAI(w, `{"answer":"complete","reasons":["ok"],"doubt":0.1,"cited_evidence":[]}`)
	}))
	defer srv.Close()
	t.Setenv("AGENT_FACTORY_WORKER_PROVIDER", "openai-compatible")
	t.Setenv("AGENT_FACTORY_WORKER_BASE_URL", srv.URL)
	t.Setenv("AGENT_FACTORY_WORKER_API_KEY", "k")
	t.Setenv("AGENT_FACTORY_WORKER_MODEL", "worker-model")
	roles := providers.BindRoles(live)
	if _, err := roles.For("worker").Complete(context.Background(), providers.Request{}); err != nil {
		t.Fatal(err)
	}
	if got != secret {
		t.Fatalf("worker header=%q", got)
	}
}
