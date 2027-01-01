package providers_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestJSONSchemaResponseFormat(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		writeOpenAI(w, `{"answer":"complete","reasons":["ok"],"doubt":0.1,"cited_evidence":[]}`)
	}))
	defer srv.Close()
	req := providers.Request{AllowedAnswers: []string{"complete", "incomplete"}}
	_, err := providers.NewOpenAICompatible("openai-compatible", srv.URL, "k", "mock").Complete(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	rf, _ := got["response_format"].(map[string]any)
	if rf["type"] != "json_schema" {
		t.Fatalf("response_format=%v", got["response_format"])
	}
	js, _ := rf["json_schema"].(map[string]any)
	if js["strict"] != true {
		t.Fatalf("json_schema=%v", js)
	}
}

func TestOpenAIStreamTokens(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		if payload["stream"] != true {
			t.Errorf("stream=%v", payload["stream"])
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hel\"}}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"lo\"},\"finish_reason\":\"stop\"}]}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	var tokens []string
	resp, err := providers.CompleteStreaming(context.Background(), providers.NewOpenAICompatible("openai-compatible", srv.URL, "k", "mock"), providers.Request{}, func(delta string) {
		tokens = append(tokens, delta)
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Text != "hello" || strings.Join(tokens, "") != "hello" {
		t.Fatalf("resp=%#v tokens=%v", resp, tokens)
	}
}

type stubProvider struct {
	name string
	err  error
	resp providers.Response
	n    int
}

func (s *stubProvider) Name() string { return s.name }
func (s *stubProvider) Complete(context.Context, providers.Request) (providers.Response, error) {
	s.n++
	return s.resp, s.err
}

func TestFallbackChainOnRateLimit(t *testing.T) {
	primary := &stubProvider{name: "primary", err: &providers.ProviderError{Kind: providers.ErrRate, Message: "429"}}
	secondary := &stubProvider{name: "secondary", resp: providers.Response{Text: `{"answer":"complete"}`, Parsed: map[string]any{"answer": "complete"}}}
	chain := &providers.Chain{Providers: []providers.Provider{primary, secondary}}
	resp, err := chain.Complete(context.Background(), providers.Request{})
	if err != nil {
		t.Fatal(err)
	}
	if primary.n != 1 || secondary.n != 1 || resp.Parsed["answer"] != "complete" {
		t.Fatalf("primary=%d secondary=%d resp=%#v", primary.n, secondary.n, resp)
	}
}
