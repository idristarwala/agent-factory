package providers_test

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/providers"
)

func searchReply(parts []map[string]any, meta map[string]any) map[string]any {
	return map[string]any{
		"candidates": []map[string]any{{"content": map[string]any{"parts": parts}, "finishReason": "STOP", "groundingMetadata": meta}},
		"usageMetadata": map[string]any{
			"promptTokenCount": 10, "candidatesTokenCount": 5, "totalTokenCount": 15,
		},
	}
}

func askSearch(t *testing.T, model string, reply map[string]any) (providers.Response, map[string]any) {
	t.Helper()
	var sent map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&sent)
		_ = json.NewEncoder(w).Encode(reply)
	}))
	defer srv.Close()
	resp, err := providers.NewGemini(srv.URL, "k", model).Complete(context.Background(), providers.Request{
		Purpose: "web_search", WebSearch: true, Messages: []providers.Message{{Role: "user", Content: "Who won?"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return resp, sent
}

func TestGeminiWebSearchReturnsCitedSources(t *testing.T) {
	first, second := "Prix à Zürich: 20 €.", "It rose in May."
	resp, sent := askSearch(t, "gemini-3.8-flash", searchReply(
		[]map[string]any{{"text": "thinking", "thought": true}, {"text": first}, {"text": second}},
		map[string]any{
			"webSearchQueries": []string{"price zurich", "", "price may"},
			"searchEntryPoint": map[string]any{"renderedContent": "<div>chips</div>"},
			"groundingChunks": []map[string]any{
				{"web": map[string]any{"uri": "javascript:alert(1)", "title": "bad"}},
				{"web": map[string]any{"uri": "https://a.example/x", "title": "a.example"}},
				{"web": map[string]any{"uri": "https://b.example/y", "title": "b.example"}},
			},
			"groundingSupports": []map[string]any{
				{"segment": map[string]any{"partIndex": 1, "endIndex": len(first), "text": first}, "groundingChunkIndices": []int{0, 1}},
				{"segment": map[string]any{"partIndex": 2, "endIndex": len(second), "text": second}, "groundingChunkIndices": []int{2, 9}},
				{"segment": map[string]any{"partIndex": 2, "endIndex": 999}, "groundingChunkIndices": []int{2}},
				{"segment": map[string]any{"partIndex": 1, "endIndex": 6}, "groundingChunkIndices": []int{1}},
			},
		}))
	raw, _ := json.Marshal(sent)
	if !strings.Contains(string(raw), `"tools":[{"google_search":{}}]`) || strings.Contains(string(raw), "response") {
		t.Fatalf("request: %s", raw)
	}
	got := resp.Search
	if got == nil || len(got.Queries) != 2 || got.SuggestionsHTML != "<div>chips</div>" || len(got.Sources) != 2 || got.Sources[0].URL != "https://a.example/x" {
		t.Fatalf("search: %+v", got)
	}
	// The third passage ends past its part and the fourth ends inside "à".
	if len(got.Citations) != 2 {
		t.Fatalf("citations: %+v", got.Citations)
	}
	for i, want := range []string{first, first + "\n" + second} {
		cite := got.Citations[i]
		if resp.Text[:cite.End] != want || len(cite.Sources) != 1 || cite.Sources[0] != i {
			t.Fatalf("citation %d ends after %q: %+v", i, resp.Text[:cite.End], cite)
		}
	}
	if math.Abs(resp.Usage.ToolUSD-0.028) > 1e-9 {
		t.Fatalf("two searches cost %v", resp.Usage.ToolUSD)
	}
}

func TestGeminiWebSearchFees(t *testing.T) {
	parts := []map[string]any{{"text": "ok"}}
	two := map[string]any{"webSearchQueries": []string{"a", "b"}}
	if resp, _ := askSearch(t, "gemini-2.5-flash", searchReply(parts, two)); math.Abs(resp.Usage.ToolUSD-0.035) > 1e-9 {
		t.Fatalf("older models are billed per prompt, got %v", resp.Usage.ToolUSD)
	}
	if resp, _ := askSearch(t, "gemini-3.8-flash", searchReply(parts, nil)); resp.Usage.ToolUSD != 0 || len(resp.Search.Sources) != 0 {
		t.Fatalf("no search was run: %+v", resp)
	}
}

func TestWebSearchIsRefusedWhereItIsNotSupported(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	defer srv.Close()
	p := providers.NewOpenAI(srv.URL, "k", "m")
	if _, err := p.Complete(context.Background(), providers.Request{WebSearch: true}); err == nil || called || providers.SupportsWebSearch(p) {
		t.Fatalf("an answer without a search must not pass as one: err=%v called=%v", err, called)
	}
}

// A model that cannot search may still call functions.
func TestRefusedWebSearchKeepsOtherTools(t *testing.T) {
	var sawTools bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var sent struct {
			Tools []map[string]any `json:"tools"`
		}
		_ = json.NewDecoder(r.Body).Decode(&sent)
		if len(sent.Tools) > 0 && sent.Tools[0]["google_search"] != nil {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"Search Grounding tool is not supported: unsupported tool"}}`))
			return
		}
		sawTools = len(sent.Tools) > 0
		_ = json.NewEncoder(w).Encode(searchReply([]map[string]any{{"text": "ok"}}, nil))
	}))
	defer srv.Close()
	p := providers.NewGemini(srv.URL, "k", "gemini-refuses-search")
	if _, err := p.Complete(context.Background(), providers.Request{Purpose: "turn", WebSearch: true}); err == nil {
		t.Fatal("the refusal must be reported")
	}
	_, err := p.Complete(context.Background(), providers.Request{Purpose: "turn", Tools: []providers.ToolDef{{Type: "function", Function: providers.ToolFunction{Name: "lookup"}}}})
	if err != nil || !sawTools {
		t.Fatalf("function tools were dropped: %v", err)
	}
}
