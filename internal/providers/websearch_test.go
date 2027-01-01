package providers_test

import (
	"context"
	"encoding/json"
	"io"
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

func TestOtherProvidersSearchTheWebWithSources(t *testing.T) {
	const a, b = "https://a.example/x", "https://b.example/y?utm_source=openai"
	note := func(url, title string) map[string]any {
		return map[string]any{"type": "url_citation", "url": url, "title": title, "start_index": 0, "end_index": 1}
	}
	responses := func(text string, notes ...map[string]any) map[string]any {
		return map[string]any{"status": "completed", "output": []map[string]any{
			{"type": "web_search_call", "status": "completed", "action": map[string]any{"type": "search", "queries": []string{"zurich price"}}},
			{"type": "web_search_call", "status": "completed", "action": map[string]any{"type": "open_page", "url": a}},
			{"type": "message", "content": []map[string]any{{"type": "output_text", "text": text, "annotations": notes}}},
		}, "usage": map[string]any{"input_tokens": 10, "output_tokens": 5}}
	}
	router := func(usage map[string]any) map[string]any {
		return map[string]any{"choices": []map[string]any{{"finish_reason": "stop", "message": map[string]any{
			"content":     "Zürich: 20 € [a.example](" + a + "). It rose [b](" + b + "). See [this](https://made-up.example/z).",
			"annotations": []map[string]any{{"type": "url_citation", "url_citation": map[string]any{"url": a, "title": "A"}}, {"type": "url_citation", "url_citation": map[string]any{"url": b, "title": "B"}}},
		}}}, "usage": usage}
	}
	open := "Zürich: 20 €. It rose."
	for _, tc := range []struct {
		name     string
		provider func(base string) providers.Provider
		reply    map[string]any
		path     string
		sent     string
		text     string
		titles   string
		fee      float64
	}{
		{"claude", func(base string) providers.Provider { return providers.NewAnthropic(base, "k", "claude-haiku-5-5") }, map[string]any{
			"stop_reason": "end_turn", "usage": map[string]any{"input_tokens": 10, "output_tokens": 5, "server_tool_use": map[string]any{"web_search_requests": 2}},
			"content": []map[string]any{
				{"type": "server_tool_use", "name": "web_search", "input": map[string]any{"query": "zurich price"}},
				{"type": "web_search_tool_result", "content": []map[string]any{{"type": "web_search_result", "url": a}}},
				{"type": "text", "text": "Zürich: 20 €", "citations": []map[string]any{{"type": "web_search_result_location", "url": a, "title": "A"}}},
				{"type": "text", "text": ". It rose", "citations": []map[string]any{{"type": "web_search_result_location", "url": b, "title": "B"}}},
				{"type": "text", "text": "."},
			}}, "/v1/messages", `"tools":[{"max_uses":3,"name":"web_search","type":"web_search_20250305"}]`, open, "A B", 0.02},
		{"openai", func(base string) providers.Provider { return providers.NewOpenAI(base, "k", "gpt-6-luna") },
			responses("Zürich: 20 € ([a.example]("+a+")). It rose ([b.example]("+b+")).", note(a, "A"), note(b, "B")),
			"/responses", `"tools":[{"type":"web_search"}]`, open, "A B", 0.01},
		{"grok", func(base string) providers.Provider {
			return providers.NewOpenAICompatible("xai", base, "k", "grok-4.3")
		},
			responses("Zürich: 20 €[[1]]("+a+"). It rose[[2]]("+b+")[[1]]("+a+").", note(a, "1"), note(b, "2")),
			"/responses", `"tools":[{"type":"web_search"}]`, open, "a.example b.example", 0.01},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var sent json.RawMessage
			path := ""
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				path = r.URL.Path
				_ = json.NewDecoder(r.Body).Decode(&sent)
				_ = json.NewEncoder(w).Encode(tc.reply)
			}))
			defer srv.Close()
			resp, err := tc.provider(srv.URL).Complete(context.Background(), providers.Request{Purpose: "web_search", WebSearch: true,
				Tools: []providers.ToolDef{{Type: "function", Function: providers.ToolFunction{Name: "lookup"}}}, Messages: []providers.Message{{Role: "user", Content: "Price?"}}})
			if err != nil {
				t.Fatal(err)
			}
			if path != tc.path || !strings.Contains(string(sent), tc.sent) || strings.Contains(string(sent), "lookup") {
				t.Fatalf("sent to %s: %s", path, sent)
			}
			checkCited(t, resp, tc.text, tc.titles, tc.fee)
			if len(resp.Search.Queries) != 1 || resp.Search.Queries[0] != "zurich price" {
				t.Fatalf("queries %v", resp.Search.Queries)
			}
		})
	}
	// OpenRouter is known by its address, so its transport is replaced here.
	for _, cost := range []float64{0, 0.03} {
		var sent json.RawMessage
		old := http.DefaultTransport
		http.DefaultTransport = roundTrip(func(r *http.Request) *http.Response {
			_ = json.NewDecoder(r.Body).Decode(&sent)
			rec := httptest.NewRecorder()
			_ = json.NewEncoder(rec).Encode(router(map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "cost": cost}))
			return rec.Result()
		})
		resp, err := providers.NewOpenAICompatible("openai-compatible", "https://openrouter.ai/api/v1", "k", "deepseek/x").Complete(context.Background(),
			providers.Request{Purpose: "web_search", WebSearch: true, Messages: []providers.Message{{Role: "user", Content: "Price?"}}})
		http.DefaultTransport = old
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(sent), `"plugins":[{"engine":"exa","id":"web","max_results":5}]`) || strings.Contains(string(sent), "response_format") {
			t.Fatalf("sent %s", sent)
		}
		// A link that OpenRouter does not vouch for is not a source.
		checkCited(t, resp, open+" See [this](https://made-up.example/z).", "A B", 0.007)
		if resp.Usage.CostUSD != cost {
			t.Fatalf("reported cost %v, want %v", resp.Usage.CostUSD, cost)
		}
	}
}

type roundTrip func(*http.Request) *http.Response

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r), nil }

// checkCited expects the price to come from the first page and the rise from the second.
func checkCited(t *testing.T, resp providers.Response, text, titles string, fee float64) {
	t.Helper()
	got := resp.Search
	if resp.Text != text || got == nil || len(got.Sources) != 2 || got.Sources[0].Title+" "+got.Sources[1].Title != titles {
		t.Fatalf("text %q, search %+v", resp.Text, got)
	}
	if len(got.Citations) != 2 || got.Citations[0].Sources[0] != 0 || got.Citations[1].Sources[0] != 1 ||
		resp.Text[:got.Citations[0].End] != "Zürich: 20 €" || resp.Text[:got.Citations[1].End] != "Zürich: 20 €. It rose" ||
		got.Citations[0].Text != "Zürich: 20 €" || !strings.HasSuffix(got.Citations[1].Text, "It rose") {
		t.Fatalf("citations %+v", got.Citations)
	}
	if math.Abs(resp.Usage.ToolUSD-fee) > 1e-9 {
		t.Fatalf("searches cost %v, want %v", resp.Usage.ToolUSD, fee)
	}
}

func TestPausedClaudeSearchIsContinued(t *testing.T) {
	cited := func(text, url, title string) map[string]any {
		return map[string]any{"type": "text", "text": text, "citations": []map[string]any{{"type": "web_search_result_location", "url": url, "title": title, "encrypted_index": "keep"}}}
	}
	first, second := cited("Zürich: 20 €", "https://a.example/x", "A"), cited(". It rose", "https://b.example/y", "B")
	for _, finishes := range []bool{true, false} {
		var bodies []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			bodies = append(bodies, string(raw))
			stop, content := "pause_turn", []map[string]any{first}
			if finishes && len(bodies) == 2 {
				stop, content = "end_turn", []map[string]any{second, {"type": "text", "text": "."}}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"stop_reason": stop, "content": content,
				"usage": map[string]any{"input_tokens": 10, "output_tokens": 5, "server_tool_use": map[string]any{"web_search_requests": 1}}})
		}))
		resp, err := providers.NewAnthropic(srv.URL, "k", "claude-haiku-5-5").Complete(context.Background(),
			providers.Request{Purpose: "web_search", WebSearch: true, Messages: []providers.Message{{Role: "user", Content: "Price?"}}})
		srv.Close()
		if !finishes {
			// Half an answer is not an answer, but all of it is paid for.
			if err == nil || resp.Text != "" || resp.Search != nil || len(bodies) != 4 || math.Abs(resp.Usage.ToolUSD-0.04) > 1e-9 || resp.Usage.PromptTokens != 40 {
				t.Fatalf("after %d calls: %+v, %v", len(bodies), resp, err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		checkCited(t, resp, "Zürich: 20 €. It rose.", "A B", 0.02)
		if resp.Usage.PromptTokens != 20 || len(bodies) != 2 || !strings.Contains(bodies[1], `"encrypted_index":"keep"`) || !strings.Contains(bodies[1], `"role":"assistant"`) {
			t.Fatalf("usage %+v, sent %v", resp.Usage, bodies)
		}
	}
}
