package providers_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestSupportRequestsSchemaAllowsCannotAnswer(t *testing.T) {
	schema := providers.CompileProposalSchema([]string{"returns:high", "general:normal", "billing:normal", "person"}, nil)
	props, _ := schema["properties"].(map[string]any)
	kind, _ := props["answer_kind"].(map[string]any)
	enum, _ := kind["enum"].([]any)
	found := false
	for _, item := range enum {
		if item == "cannot_answer" {
			found = true
		}
	}
	if !found {
		t.Fatalf("cannot_answer missing: %#v", enum)
	}
}

func TestGeminiSchemaIsSanitized(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []map[string]any{{
				"content":      map[string]any{"parts": []map[string]string{{"text": `{"answer":"complete","answer_kind":"complete","reasons":["ok"],"doubt":0.1,"cited_evidence":[]}`}}},
				"finishReason": "STOP",
			}},
		})
	}))
	defer srv.Close()
	req := providers.Request{
		AllowedAnswers: []string{"complete"},
		AnswerFields: []map[string]any{
			{"name": "status", "type": "enum", "required": true, "enum": []any{"ok", "hold"}},
			{"name": "score", "type": "number"},
		},
	}
	if _, err := providers.NewGemini(srv.URL, "k", "mock").Complete(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	cfg, _ := got["generationConfig"].(map[string]any)
	schema, _ := cfg["responseSchema"].(map[string]any)
	raw, _ := json.Marshal(schema)
	text := string(raw)
	if strings.Contains(text, "additionalProperties") {
		t.Fatalf("gemini schema still has additionalProperties: %s", text)
	}
	if strings.Contains(text, `"null"`) && strings.Contains(text, `"type":[`) {
		t.Fatalf("gemini schema still has type unions: %s", text)
	}
	if strings.Contains(text, `"value":{}`) {
		t.Fatalf("untyped value remains: %s", text)
	}
}

func TestGeminiAndAnthropicSchemaFallbackOn400(t *testing.T) {
	var geminiCalls atomic.Int32
	g := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := geminiCalls.Add(1)
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		cfg, _ := payload["generationConfig"].(map[string]any)
		if n == 1 {
			if cfg["responseSchema"] == nil {
				t.Errorf("first gemini call should send responseSchema")
			}
			w.WriteHeader(400)
			_, _ = io.WriteString(w, `{"error":"Invalid JSON payload: responseSchema"}`)
			return
		}
		if cfg["responseSchema"] != nil {
			t.Errorf("fallback should drop responseSchema")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []map[string]any{{
				"content":      map[string]any{"parts": []map[string]string{{"text": `{"answer":"complete","reasons":["ok"],"doubt":0.1,"cited_evidence":[]}`}}},
				"finishReason": "STOP",
			}},
		})
	}))
	defer g.Close()
	if _, err := providers.NewGemini(g.URL, "k", "mock").Complete(context.Background(), providers.Request{AllowedAnswers: []string{"complete"}}); err != nil {
		t.Fatal(err)
	}

	var anthropicCalls atomic.Int32
	a := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := anthropicCalls.Add(1)
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		if n == 1 {
			if payload["output_config"] == nil {
				t.Errorf("first anthropic call should send output_config")
			}
			w.WriteHeader(400)
			_, _ = io.WriteString(w, `{"error":"output_config schema rejected"}`)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"content":     []map[string]string{{"type": "text", "text": `{"answer":"complete","reasons":["ok"],"doubt":0.1,"cited_evidence":[]}`}},
			"stop_reason": "end_turn",
		})
	}))
	defer a.Close()
	if _, err := providers.NewAnthropic(a.URL, "k", "mock").Complete(context.Background(), providers.Request{AllowedAnswers: []string{"complete"}}); err != nil {
		t.Fatal(err)
	}
}

func TestOpenAIStreamUsageAndToolCalls(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		opts, _ := payload["stream_options"].(map[string]any)
		if opts["include_usage"] != true {
			t.Errorf("stream_options=%v", payload["stream_options"])
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"function\":{\"name\":\"lookup\",\"arguments\":\"{\\\"q\\\":\"}}]}}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"arguments\":\"\\\"a\\\"}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":11,\"completion_tokens\":7,\"total_tokens\":18}}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	resp, err := providers.CompleteStreaming(context.Background(), providers.NewOpenAICompatible("openai-compatible", srv.URL, "k", "mock"), providers.Request{
		Tools: []providers.ToolDef{{Type: "function", Function: providers.ToolFunction{Name: "lookup"}}},
	}, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.ToolCalls) != 1 || resp.ToolCalls[0].Function.Name != "lookup" || resp.ToolCalls[0].Function.Arguments != `{"q":"a"}` {
		t.Fatalf("tool calls=%#v", resp.ToolCalls)
	}
	if resp.Usage.PromptTokens != 11 || resp.Usage.CompletionTokens != 7 {
		t.Fatalf("usage=%#v", resp.Usage)
	}
}

func TestAnthropicStreamMergesUsageAndToolUse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":9,\"output_tokens\":1}}}\n\n")
		_, _ = io.WriteString(w, "data: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"tool_use\",\"id\":\"tu_1\",\"name\":\"lookup\",\"input\":{}}}\n\n")
		_, _ = io.WriteString(w, "data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{\\\"q\\\":\\\"a\\\"}\"}}\n\n")
		_, _ = io.WriteString(w, "data: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"tool_use\"},\"usage\":{\"output_tokens\":4}}\n\n")
	}))
	defer srv.Close()
	resp, err := providers.CompleteStreaming(context.Background(), providers.NewAnthropic(srv.URL, "k", "mock"), providers.Request{
		Tools: []providers.ToolDef{{Type: "function", Function: providers.ToolFunction{Name: "lookup"}}},
	}, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Usage.PromptTokens != 9 {
		t.Fatalf("prompt tokens overwritten: %#v", resp.Usage)
	}
	if resp.Usage.CompletionTokens != 4 {
		t.Fatalf("completion tokens=%#v", resp.Usage)
	}
	if len(resp.ToolCalls) != 1 || resp.ToolCalls[0].Function.Name != "lookup" || !strings.Contains(resp.ToolCalls[0].Function.Arguments, `"q"`) {
		t.Fatalf("tool calls=%#v", resp.ToolCalls)
	}
}

func TestNamedFallbackDoesNotAttachDefaultKeyToCustomBase(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "sk-default")
	var sawAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAuth = r.Header.Get("Authorization")
		writeOpenAI(w, `{"answer":"complete","reasons":["ok"],"doubt":0.1,"cited_evidence":[]}`)
	}))
	defer srv.Close()
	p := providers.NamedFallback("openai", "mock", srv.URL, "")
	_, _ = p.Complete(context.Background(), providers.Request{})
	if strings.Contains(sawAuth, "sk-default") {
		t.Fatalf("default key attached to custom base: %q", sawAuth)
	}
}

func TestMultiFieldSchemaHasCannotAnswerKind(t *testing.T) {
	schema := providers.CompileProposalSchema(nil, []model.AnswerField{{Name: "status", Type: "string", Required: true}})
	props, _ := schema["properties"].(map[string]any)
	kind, _ := props["answer_kind"].(map[string]any)
	enum, _ := kind["enum"].([]any)
	if len(enum) != 2 || enum[1] != "cannot_answer" {
		t.Fatalf("answer_kind=%#v", kind)
	}
}
