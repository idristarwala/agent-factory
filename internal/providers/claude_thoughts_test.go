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

func TestClaudeTextGoesBackWhereItWasWritten(t *testing.T) {
	const s1, s2 = `{"signature":"sig-1","thinking":"","type":"thinking"}`, `{"signature":"sig-2","thinking":"","type":"thinking"}`
	const c1, c2 = `{"id":"c1","input":{"at":1},"name":"look","type":"tool_use"}`, `{"id":"c2","input":{"at":1},"name":"look","type":"tool_use"}`
	text := func(s string) string { return `{"text":"` + s + `","type":"text"}` }
	turns := map[string][]string{
		"two texts before one call": {s1, text("First."), s2, text("Second."), c1},
		"text between calls":        {s1, c1, text("Again."), s2, c2},
		"text before any reasoning": {text("First."), c1, s2, c2},
		"text after the last call":  {s1, c1, c2, text("Done.")},
	}
	for name, blocks := range turns {
		want := "[" + strings.Join(blocks, ",") + "]"
		whole, _, calls, _, err := extractChat("anthropic", []byte(`{"stop_reason":"tool_use","content":`+want+`}`))
		if err != nil {
			t.Fatal(err)
		}
		var events strings.Builder
		for i, raw := range blocks {
			var block map[string]any
			_ = json.Unmarshal([]byte(raw), &block)
			delta := map[string]any{}
			switch block["type"] {
			case "text":
				delta = map[string]any{"type": "text_delta", "text": block["text"]}
				block["text"] = ""
			case "thinking":
				delta = map[string]any{"type": "signature_delta", "signature": block["signature"]}
				block["signature"] = ""
			case "tool_use":
				delta = map[string]any{"type": "input_json_delta", "partial_json": string(mustJSON(block["input"]))}
				block["input"] = map[string]any{}
			}
			for _, event := range []map[string]any{
				{"type": "content_block_start", "index": i, "content_block": block},
				{"type": "content_block_delta", "index": i, "delta": delta},
			} {
				events.WriteString("data: " + string(mustJSON(event)) + "\n\n")
			}
		}
		streamed, _, _, streamedCalls, err := readSSETokens("anthropic", strings.NewReader(events.String()), nil)
		if err != nil {
			t.Fatal(err)
		}
		for way, msg := range map[string]Message{
			"whole":    {Role: "assistant", Content: whole, ToolCalls: calls},
			"streamed": {Role: "assistant", Content: streamed, ToolCalls: streamedCalls},
		} {
			if got := string(mustJSON(claudeTurn(msg, true))); got != want {
				t.Errorf("%s, %s:\n got %s\nwant %s", name, way, got, want)
			}
			// Text that was changed since goes back as it is now, without reasoning.
			msg.Content = "Shortened."
			if got := string(mustJSON(claudeTurn(msg, true))); strings.Contains(got, "sig-") || !strings.HasPrefix(got, "["+text("Shortened.")) {
				t.Errorf("%s, %s: changed text sent as %s", name, way, got)
			}
		}
	}
}

func TestClaudeReasoningCheckOnlyWhereItRuns(t *testing.T) {
	call := ToolCall{ID: "c1", ThoughtSignature: claudeThoughtPrefix + `[{"type":"thinking","thinking":"","signature":"sig-1"}]`}
	req := Request{ReasoningEffort: "high", Messages: []Message{{Role: "user", Content: "Go"}, {Role: "assistant", ToolCalls: []ToolCall{call}}, {Role: "tool", ToolCallID: "c1", Content: "a"}}}
	for model, checks := range map[string]bool{"claude-sonnet-4-6": false, "claude-opus-5": false, "claude-fable-5-1": true, "claude-haiku-5-5": true} {
		_, raw, headers := newHTTP("anthropic", "http://x", "k", model, "anthropic", defaultOptions()).buildCall(req, "", false)
		body := string(mustJSON(raw))
		if !strings.Contains(body, "sig-1") || strings.Contains(body, "block_binding") != checks || (headers["anthropic-beta"] != "") != checks {
			t.Errorf("%s: %q %s", model, headers["anthropic-beta"], body)
		}
	}
}
