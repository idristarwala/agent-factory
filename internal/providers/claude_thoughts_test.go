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

func TestClaudeKeepsReasoningBetweenToolCalls(t *testing.T) {
	const reply = `{"stop_reason":"tool_use","usage":{"input_tokens":9,"output_tokens":9},"content":[
		{"type":"thinking","thinking":"","signature":"sig-1"},
		{"type":"text","text":"Looking."},
		{"type":"tool_use","id":"c1","name":"look","input":{"at":1}},
		{"type":"redacted_thinking","data":"blob"},
		{"type":"tool_use","id":"c2","name":"look","input":{"at":2}}]}`
	events := []string{
		`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig-1"}}`,
		`{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"Looking."}}`,
		`{"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"c1","name":"look","input":{}}}`,
		`{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"at\":1}"}}`,
		`{"type":"content_block_start","index":3,"content_block":{"type":"redacted_thinking","data":"blob"}}`,
		`{"type":"content_block_start","index":4,"content_block":{"type":"tool_use","id":"c2","name":"look","input":{}}}`,
		`{"type":"content_block_delta","index":4,"delta":{"type":"input_json_delta","partial_json":"{\"at\":2}"}}`,
		`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":9}}`,
		`{"type":"message_stop"}`,
	}
	var body, beta string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		body, beta = string(raw), r.Header.Get("anthropic-beta")
		if !strings.Contains(body, `"stream":true`) {
			_, _ = io.WriteString(w, reply)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, event := range events {
			_, _ = io.WriteString(w, "data: "+event+"\n\n")
		}
	}))
	defer srv.Close()
	p := newHTTP("anthropic", srv.URL, "k", "claude-opus-5-6", "anthropic", defaultOptions())
	tool := ToolDef{Type: "function", Function: ToolFunction{Name: "look"}}
	ask := Request{Purpose: "turn", Tools: []ToolDef{tool}, Messages: []Message{{Role: "user", Content: "Go"}}}
	const turn = `[{"signature":"sig-1","thinking":"","type":"thinking"},{"text":"Looking.","type":"text"},{"id":"c1","input":{"at":1},"name":"look","type":"tool_use"},` +
		`{"data":"blob","type":"redacted_thinking"},{"id":"c2","input":{"at":2},"name":"look","type":"tool_use"}]`
	for _, streamed := range []bool{false, true} {
		var resp Response
		var err error
		if streamed {
			resp, err = p.Stream(context.Background(), ask, func(string) {})
		} else {
			resp, err = p.Complete(context.Background(), ask)
		}
		if err != nil || len(resp.ToolCalls) != 2 {
			t.Fatalf("streamed=%v: %+v, %v", streamed, resp, err)
		}
		if beta != "" || strings.Contains(body, "block_binding") {
			t.Errorf("a request without reasoning asks for the reasoning check: %q %s", beta, body)
		}
		next := ask
		next.Messages = append(append([]Message{}, ask.Messages...), Message{Role: "assistant", Content: resp.Text, ToolCalls: resp.ToolCalls},
			Message{Role: "tool", ToolCallID: "c1", Content: "a"}, Message{Role: "tool", ToolCallID: "c2", Content: "b"})
		sent := func(model, effort string) (string, map[string]any, string) {
			req := next
			req.ReasoningEffort = effort
			_, raw, headers := newHTTP("anthropic", srv.URL, "k", model, "anthropic", defaultOptions()).buildCall(req, "", false)
			payload := raw.(map[string]any)
			content, _ := json.Marshal(payload["messages"].([]map[string]any)[1]["content"])
			thinking, _ := payload["thinking"].(map[string]any)
			return string(content), thinking, headers["anthropic-beta"]
		}
		content, thinking, header := sent("claude-opus-5-6", "")
		if content != turn || thinking["type"] != "adaptive" || thinking["block_binding"] == nil || header != "thinking-binding-controls-2026-08-01" {
			t.Errorf("streamed=%v: sent %s with %v and %q", streamed, content, thinking, header)
		}
		// Models that do not reason on this call get the turn without it.
		for model, effort := range map[string]string{"claude-haiku-5-5": "none", "claude-haiku-4-5": ""} {
			if content, thinking, header := sent(model, effort); strings.Contains(content, "sig-1") || thinking["block_binding"] != nil || header != "" {
				t.Errorf("%s: sent %s with %v and %q", model, content, thinking, header)
			}
		}
		// Other providers cannot read it.
		for _, kind := range []string{"openai", "gemini"} {
			_, raw, _ := newHTTP(kind, srv.URL, "k", "m", kind, defaultOptions()).buildCall(next, "", false)
			if strings.Contains(string(mustJSON(raw)), "sig-1") {
				t.Errorf("%s got Claude's reasoning", kind)
			}
		}
	}
}
