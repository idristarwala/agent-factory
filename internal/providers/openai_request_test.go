package providers

import "testing"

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
		{"openai", "gpt-6-luna", tool, "", "max_completion_tokens", "none"},
		{"openai", "gpt-6-luna", tool, "high", "max_completion_tokens", "none"},
		{"openai", "gpt-5.4-mini", tool, "", "max_completion_tokens", "none"},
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
