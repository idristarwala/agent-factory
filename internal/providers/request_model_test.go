package providers

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRequestModelOverridesTheProviderModel(t *testing.T) {
	var sent []string
	fail := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Model string }
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		if strings.Contains(r.URL.Path, ":generateContent") {
			body.Model = strings.TrimSuffix(r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:], ":generateContent")
		}
		sent = append(sent, body.Model)
		if fail && body.Model == "cheap" {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		switch {
		case strings.Contains(r.URL.Path, "/messages"):
			_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"{}"}]}`))
		case strings.Contains(r.URL.Path, ":generateContent"):
			_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"{}"}]}}]}`))
		default:
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{}"}}]}`))
		}
	}))
	defer srv.Close()
	ctx := context.Background()
	for name, p := range map[string]Provider{
		"openai": NewOpenAICompatible("request-model", srv.URL, "", "own"), "anthropic": NewAnthropic(srv.URL, "", "own"), "gemini": NewGemini(srv.URL, "", "own"),
	} {
		sent = nil
		for _, model := range []string{"cheap", ""} {
			if _, err := p.Complete(ctx, Request{Purpose: PurposeTriage, Model: model}); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
		}
		if strings.Join(sent, ",") != "cheap,own" || ModelOf(p) != "own" {
			t.Errorf("%s: sent %v, provider keeps %s", name, sent, ModelOf(p))
		}
	}

	// A fallback provider may not know the model, so it uses its own.
	sent, fail = nil, true
	first := NewOpenAICompatible("request-model", srv.URL, "", "own").(*httpProvider)
	first.retries = 0
	chain := &Chain{Providers: []Provider{first, NewOpenAICompatible("request-model", srv.URL, "", "backup")}}
	if _, err := chain.Complete(ctx, Request{Purpose: PurposeTriage, Model: "cheap"}); err != nil {
		t.Fatal(err)
	}
	if strings.Join(sent, ",") != "cheap,backup" {
		t.Errorf("chain sent %v", sent)
	}
}
