package providers

import (
	"encoding/json"
	"testing"
)

func TestReasoningEffortReachesClaudeAndGemini(t *testing.T) {
	const off, low, high = `{"type":"disabled"}`, `{"effort":"low"}`, `{"effort":"high"}`
	for _, tc := range []struct{ kind, model, effort, thinking, config string }{
		{"anthropic", "claude-opus-5-6", "", "null", "null"},
		{"anthropic", "claude-opus-5-6", "high", `{"type":"adaptive"}`, high},
		{"anthropic", "claude-opus-5-6", "none", `{"type":"adaptive"}`, low},
		{"anthropic", "claude-sonnet-5-5", "none", `{"type":"adaptive"}`, low},
		{"anthropic", "claude-fable-5", "none", `{"type":"adaptive"}`, low},
		{"anthropic", "claude-sonnet-5", "none", off, "null"},
		{"anthropic", "claude-haiku-5-5", "none", off, "null"},
		{"anthropic", "claude-haiku-5-5", "minimal", `{"type":"adaptive"}`, low},
		{"anthropic", "claude-opus-4-8", "xhigh", `{"type":"adaptive"}`, `{"effort":"xhigh"}`},
		{"anthropic", "claude-sonnet-4-6", "xhigh", `{"type":"adaptive"}`, high},
		{"anthropic", "claude-haiku-4-5-20251001", "high", "null", "null"},
		{"anthropic", "claude-sonnet-4-20250514", "high", "null", "null"},
		{"gemini", "gemini-3.5-flash-lite", "", "null", ""},
		{"gemini", "gemini-3.5-flash-lite", "none", `{"thinkingLevel":"minimal"}`, ""},
		{"gemini", "gemini-3.8-flash", "none", `{"thinkingLevel":"low"}`, ""},
		{"gemini", "gemini-4-argon", "xhigh", `{"thinkingLevel":"high"}`, ""},
		{"gemini", "gemini-3-pro-preview", "medium", `{"thinkingLevel":"high"}`, ""},
		{"gemini", "gemini-2.5-flash", "none", `{"thinkingBudget":0}`, ""},
		{"gemini", "gemini-2.5-pro", "none", `{"thinkingBudget":128}`, ""},
		{"gemini", "gemini-2.5-pro", "high", `{"thinkingBudget":4096}`, ""},
		{"gemini", "gemini-2.0-flash", "high", "null", ""},
	} {
		p := newHTTP(tc.kind, "http://localhost", "k", tc.model, tc.kind, defaultOptions())
		for _, tools := range [][]ToolDef{nil, {{Type: "function", Function: ToolFunction{Name: "look"}}}} {
			_, raw, _ := p.buildCall(Request{ReasoningEffort: tc.effort, MaxTokens: 8192, Tools: tools}, "hi", false)
			payload := raw.(map[string]any)
			thinking := payload["thinking"]
			if tc.kind == "gemini" {
				thinking = payload["generationConfig"].(map[string]any)["thinkingConfig"]
			}
			if got, _ := json.Marshal(thinking); string(got) != tc.thinking {
				t.Errorf("%s at %q: thinking %s, want %s", tc.model, tc.effort, got, tc.thinking)
			}
			if got, _ := json.Marshal(payload["output_config"]); tc.config != "" && string(got) != tc.config {
				t.Errorf("%s at %q: output_config %s, want %s", tc.model, tc.effort, got, tc.config)
			}
		}
	}
	// The effort joins the answer format instead of replacing it.
	p := newHTTP("anthropic", "http://localhost", "k", "claude-opus-5-6", "anthropic", defaultOptions())
	_, raw, _ := p.buildCall(Request{ReasoningEffort: "high", JSONSchemaName: "answer", JSONSchema: map[string]any{"type": "object"}}, "hi", true)
	config := raw.(map[string]any)["output_config"].(map[string]any)
	if config["effort"] != "high" || config["format"] == nil {
		t.Errorf("output_config %v", config)
	}
}
