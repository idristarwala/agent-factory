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

func TestGrokKeepsReasoningBetweenToolCalls(t *testing.T) {
	const reply = `{"status":"completed","model":"grok-4.3-0901","output":[
		{"type":"reasoning","id":"r1","summary":[],"encrypted_content":"secret-1"},
		{"type":"function_call","call_id":"c1","name":"look","arguments":"{}"}],"usage":{"input_tokens":9,"output_tokens":9}}`
	var body, path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		body, path = string(raw), r.URL.Path
		if strings.Contains(body, `"stream":true`) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, `data: {"type":"response.completed","response":`+strings.ReplaceAll(reply, "\n", "")+"}\n\n")
			return
		}
		_, _ = io.WriteString(w, reply)
	}))
	defer srv.Close()
	p := newHTTP("xai", srv.URL, "k", "grok-4.3", "openai", defaultOptions())
	ask := Request{Purpose: "turn", Instructions: "Be brief.", JSONSchema: map[string]any{"type": "object"}, Messages: []Message{{Role: "user", Content: "Go"}},
		Tools: []ToolDef{{Type: "function", Function: ToolFunction{Name: "look"}}}}
	for _, streamed := range []bool{false, true} {
		var resp Response
		var err error
		if streamed {
			resp, err = p.Stream(context.Background(), ask, func(string) {})
		} else {
			resp, err = p.Complete(context.Background(), ask)
		}
		if err != nil || len(resp.ToolCalls) != 1 {
			t.Fatalf("streamed=%v: %+v, %v", streamed, resp, err)
		}
		for _, want := range []string{`"include":["reasoning.encrypted_content"]`, `"store":false`, `"role":"system"`, `"text":{"format":`} {
			if path != "/responses" || !strings.Contains(body, want) || strings.Contains(body, `"instructions"`) {
				t.Errorf("streamed=%v: sent to %s without %s: %s", streamed, path, want, body)
			}
		}
		next := ask
		next.Messages = append(append([]Message{}, ask.Messages...), Message{Role: "assistant", ToolCalls: resp.ToolCalls}, Message{Role: "tool", ToolCallID: "c1", Content: "a"})
		for _, to := range []struct {
			name, kind, model string
			reads             bool
		}{
			{"xai", "openai", "grok-4.3", true}, {"xai", "openai", "grok-4.7", true}, {"xai", "openai", "grok-4", false},
			{"openai", "openai", "gpt-6-luna", false}, {"anthropic", "anthropic", "claude-haiku-5-5", false}, {"gemini", "gemini", "gemini-3-pro", false},
		} {
			_, raw, _ := newHTTP(to.name, srv.URL, "k", to.model, to.kind, defaultOptions()).buildCall(next, "", false)
			if strings.Contains(string(mustJSON(raw)), "secret-1") != to.reads {
				t.Errorf("streamed=%v: %s: %s", streamed, to.model, mustJSON(raw))
			}
		}
	}
}

func TestGrokGetsALevelItAccepts(t *testing.T) {
	for _, tc := range [][3]string{
		{"grok-4.3", "none", "none"}, {"grok-4.3", "high", "medium"}, {"grok-4.3", "minimal", "low"},
		{"grok-4.5", "none", "low"}, {"grok-4.5", "xhigh", "high"}, {"grok-4.7", "xhigh", "xhigh"},
		{"grok-5-beta", "xhigh", "high"}, {"grok-4.7", "medium", "medium"},
	} {
		for _, tools := range [][]ToolDef{nil, {{Type: "function", Function: ToolFunction{Name: "look"}}}} {
			req := Request{ReasoningEffort: tc[1], Tools: tools, Messages: []Message{{Role: "user", Content: "Go"}}}
			_, raw, _ := newHTTP("xai", "http://x", "k", tc[0], "openai", defaultOptions()).buildCall(req, "", false)
			var sent struct {
				Reasoning struct{ Effort string } `json:"reasoning"`
			}
			_ = json.Unmarshal(mustJSON(raw), &sent)
			if sent.Reasoning.Effort != tc[2] {
				t.Errorf("%s with %s, %d tools: sent %q, want %q", tc[0], tc[1], len(tools), sent.Reasoning.Effort, tc[2])
			}
		}
	}
}
