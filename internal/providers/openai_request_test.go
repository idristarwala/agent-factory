package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestOpenAIRequestsFitTheModel(t *testing.T) {
	tool := []ToolDef{{Type: "function"}}
	tool[0].Function.Name = "lookup"
	for _, tc := range []struct {
		name, model string
		tools       []ToolDef
		asked       string
		tokens      string
		effort      any
	}{
		{"openai", "gpt-6-luna", nil, "", "max_completion_tokens", nil},
		{"openai", "gpt-6-luna", nil, "low", "max_completion_tokens", "low"},
		{"openai", "gpt-5", tool, "low", "max_completion_tokens", "low"},
		{"openai", "gpt-4.1", tool, "", "max_tokens", nil},
		{"openrouter", "openai/gpt-6-luna", tool, "low", "max_tokens", "low"},
	} {
		p := newHTTP(tc.name, "http://localhost", "k", tc.model, "openai", defaultOptions())
		_, raw, _ := p.buildCall(Request{Tools: tc.tools, ReasoningEffort: tc.asked}, "hi", len(tc.tools) == 0)
		payload := raw.(map[string]any)
		if payload[tc.tokens] == nil || (payload["max_tokens"] != nil && payload["max_completion_tokens"] != nil) {
			t.Errorf("%+v: token limit is not in %s: %v", tc, tc.tokens, payload)
		}
		if payload["reasoning_effort"] != tc.effort {
			t.Errorf("%+v: effort %v", tc, payload["reasoning_effort"])
		}
		if _, sent := payload["reasoning"]; sent != (tc.name != "openai" && tc.asked != "") {
			t.Errorf("%+v: reasoning object sent=%v", tc, sent)
		}
	}
}

const turnWithTools = `{"id":"resp_1","model":"gpt-6-luna-2026-10-01","status":"completed","output":[
{"type":"reasoning","id":"rs_1","summary":[],"encrypted_content":"secret-1"},
{"type":"message","role":"assistant","phase":"commentary","content":[{"type":"output_text","text":"Let me look."}]},
{"type":"reasoning","id":"rs_2","summary":[],"encrypted_content":"secret-2"},
{"type":"function_call","id":"fc_1","call_id":"call_a","name":"lookup","arguments":"{\"q\":1}","status":"completed"},
{"type":"function_call","id":"fc_2","call_id":"call_b","name":"lookup","arguments":"{}","status":"completed"}],
"usage":{"input_tokens":100,"output_tokens":50,"output_tokens_details":{"reasoning_tokens":30},"total_tokens":150}}`

// The model's reasoning goes back with the tool results, in the order it came.
func TestOpenAIKeepsReasoningBetweenToolCalls(t *testing.T) {
	var path string
	var sent map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, sent = r.URL.Path, nil
		_ = json.NewDecoder(r.Body).Decode(&sent)
		if sent["stream"] != true {
			_, _ = fmt.Fprint(w, turnWithTools)
			return
		}
		for _, event := range []string{
			`{"type":"response.created","response":{"status":"in_progress","output":[]}}`,
			`{"type":"response.output_text.delta","delta":"Let me "}`, `{"type":"response.output_text.delta","delta":"look."}`,
			`{"type":"response.completed","response":` + strings.ReplaceAll(turnWithTools, "\n", "") + `}`,
		} {
			_, _ = fmt.Fprintf(w, "data: %s\n\n", event)
		}
	}))
	defer srv.Close()
	tool := ToolDef{Type: "function", Function: ToolFunction{Name: "lookup"}}
	p := newHTTP("openai", srv.URL, "k", "gpt-6-luna", "openai", defaultOptions())
	req := Request{Purpose: "turn", Instructions: "Be brief.", Tools: []ToolDef{tool}, ReasoningEffort: "high",
		Messages: []Message{{Role: "user", Content: "Look it up."}}, Images: []ImagePart{{URL: "https://img.example/a.png"}}}
	streamed := ""
	for name, call := range map[string]func() (Response, error){
		"whole":    func() (Response, error) { return p.Complete(context.Background(), req) },
		"streamed": func() (Response, error) { return p.Stream(context.Background(), req, func(s string) { streamed += s }) },
	} {
		resp, err := call()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if path != "/responses" || sent["store"] != false || sent["instructions"] != "Be brief." || sent["max_output_tokens"] == nil || sent["stream_options"] != nil ||
			!reflect.DeepEqual(sent["reasoning"], map[string]any{"effort": "high"}) || !strings.Contains(string(mustJSON(sent)), `{"image_url":"https://img.example/a.png","type":"input_image"}`) {
			t.Fatalf("%s: sent to %s: %v", name, path, sent)
		}
		if resp.Text != "Let me look." || len(resp.ToolCalls) != 2 || resp.ToolCalls[0].ID != "call_a" || resp.Usage.PromptTokens != 100 || resp.Usage.CompletionTokens != 50 || resp.Usage.ReasoningTokens != 30 {
			t.Fatalf("%s: %+v", name, resp)
		}
		next := req
		next.Messages = append(append([]Message{}, req.Messages...), Message{Role: "assistant", Content: resp.Text, ToolCalls: resp.ToolCalls},
			Message{Role: "tool", ToolCallID: "call_a", Name: "lookup", Content: "one"}, Message{Role: "tool", ToolCallID: "call_b", Name: "lookup", Content: "two"})
		if _, err := p.Complete(context.Background(), next); err != nil {
			t.Fatal(err)
		}
		want := []string{"reasoning secret-1 <nil> <nil> <nil>", "<nil> <nil> commentary <nil> <nil>", "reasoning secret-2 <nil> <nil> <nil>",
			"function_call <nil> <nil> call_a <nil>", "function_call <nil> <nil> call_b <nil>", "function_call_output <nil> <nil> call_a one", "function_call_output <nil> <nil> call_b two"}
		var got []string
		for _, raw := range sent["input"].([]any)[1:] {
			item := raw.(map[string]any)
			got = append(got, strings.TrimSpace(fmt.Sprintln(item["type"], item["encrypted_content"], item["phase"], item["call_id"], item["output"])))
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: sent back\n%v\nwant\n%v", name, got, want)
		}
		// Nobody else can read the reasoning.
		for _, other := range []*httpProvider{
			newHTTP("openai", srv.URL, "k", "gpt-6-astra", "openai", defaultOptions()), newHTTP("openrouter", srv.URL, "k", "m", "openai", defaultOptions()),
			newHTTP("gemini", srv.URL, "k", "m", "gemini", defaultOptions()), newHTTP("anthropic", srv.URL, "k", "m", "anthropic", defaultOptions()),
		} {
			_, payload, _ := other.buildCall(next, "", false)
			if strings.Contains(string(mustJSON(payload)), "secret") {
				t.Fatalf("%s %s got OpenAI's reasoning", other.name, other.model)
			}
		}
	}
	if streamed != "Let me look." {
		t.Fatalf("streamed %q", streamed)
	}
}

func TestOpenAIResponsesEndings(t *testing.T) {
	for _, tc := range []struct {
		body, finish string
		truncated    bool
		calls        int
		fails        bool
	}{
		{`{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"type":"function_call","call_id":"a","name":"x","arguments":"{\"q","status":"incomplete"}]}`, "length", true, 0, false},
		{`{"status":"incomplete","incomplete_details":{"reason":"content_filter"},"output":[]}`, "content_filter", false, 0, false},
		{`{"status":"failed","error":{"message":"server broke"},"output":[]}`, "", false, 0, true},
		{`{"status":"completed","output":[]}`, "", false, 0, true},
		{`{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"hi"}]}]}`, "stop", false, 0, false},
	} {
		_, truncated, calls, finish, err := extractChat(responsesKind, []byte(tc.body))
		if truncated != tc.truncated || len(calls) != tc.calls || finish != tc.finish || (err != nil) != tc.fails {
			t.Errorf("%s: %v %v %q %v", tc.body, truncated, calls, finish, err)
		}
	}
	_, _, _, _, err := readSSETokens(responsesKind, strings.NewReader("data: {\"type\":\"response.output_text.delta\",\"delta\":\"hi\"}\n\n"), nil)
	if err == nil {
		t.Error("a stream that broke off was taken as a full answer")
	}
}

func TestOpenAIToolCallsUseTheAPIThatTakesThem(t *testing.T) {
	for model, want := range map[string]string{
		"gpt-4o": "/chat/completions", "gpt-4.1": "/chat/completions", "gpt-5": "/chat/completions", "gpt-5-2025-08-07": "/chat/completions", "gpt-5.2": "/chat/completions",
		"gpt-5.4-mini": "/responses", "gpt-5.5": "/responses", "gpt-5.6-luna": "/responses", "gpt-6-luna": "/responses", "gpt-6.1-terra": "/responses",
		"gpt-6.2-sol": "/responses", "gpt-6.3-astra": "/responses",
	} {
		p := newHTTP("openai", "", "k", model, "openai", defaultOptions())
		for _, effort := range []string{"", "low"} {
			url, raw, _ := p.buildCall(Request{Tools: []ToolDef{{Type: "function"}}, ReasoningEffort: effort}, "hi", false)
			if url != want || strings.Contains(string(mustJSON(raw)), `"none"`) {
				t.Errorf("%s: sent to %s: %v", model, url, raw)
			}
		}
		if url, _, _ := p.buildCall(Request{}, "hi", true); url != "/chat/completions" {
			t.Errorf("%s without tools: sent to %s", model, url)
		}
	}
}
