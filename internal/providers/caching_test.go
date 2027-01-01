package providers

import (
	"math"
	"strings"
	"testing"
)

func TestClaudePromptsAreCached(t *testing.T) {
	p := newHTTP("anthropic", "http://localhost", "k", "claude-haiku-5-5", "anthropic", defaultOptions())
	tool := []ToolDef{{Type: "function", Function: ToolFunction{Name: "look"}}}
	for name, tc := range map[string]struct {
		req     Request
		history bool
	}{
		"one question": {Request{Instructions: "Be brief."}, false},
		"agent step":   {Request{Instructions: "Be brief.", Tools: tool}, true},
		"web search":   {Request{Instructions: "Be brief.", Tools: tool, WebSearch: true}, false},
	} {
		_, raw, _ := p.buildCall(tc.req, "hi", false)
		payload := raw.(map[string]any)
		if system := string(mustJSON(payload["system"])); !strings.Contains(system, `"cache_control":{"type":"ephemeral"}`) || !strings.Contains(system, "Be brief.") {
			t.Errorf("%s: system %s", name, system)
		}
		if got := payload["cache_control"] != nil; got != tc.history {
			t.Errorf("%s: history cached=%v, want %v", name, got, tc.history)
		}
	}
}

func TestCachedTokensAndLongPromptsAreCounted(t *testing.T) {
	for _, tc := range []struct {
		model, raw          string
		prompt, read, write int
		usd                 float64
	}{
		// 1,000 fresh, 2,000 written at 1.25 times the price, 7,000 read, 100 out.
		{"claude-opus-5-6", `{"usage":{"input_tokens":1000,"cache_creation_input_tokens":2000,"cache_read_input_tokens":7000,"output_tokens":100}}`, 10000, 7000, 2000,
			(1000*4 + 2000*5 + 7000*0.2 + 100*20) / 1e6},
		// Every token of a long prompt costs more, cached ones too.
		{"claude-haiku-5-5", `{"usage":{"input_tokens":1000,"cache_read_input_tokens":100000,"output_tokens":100}}`, 101000, 100000, 0,
			(1000*0.5 + 100000*0.05 + 100*2.5) / 1e6},
		{"gpt-6-luna", `{"usage":{"input_tokens":10000,"input_tokens_details":{"cached_tokens":6000,"cache_write_tokens":3000},"output_tokens":100}}`, 10000, 6000, 3000,
			(1000*0.1 + 3000*0.125 + 6000*0.01 + 100*0.5) / 1e6},
		{"grok-4.3", `{"usage":{"prompt_tokens":200000,"prompt_tokens_details":{"cached_tokens":100000},"completion_tokens":100}}`, 200000, 100000, 0,
			(100000*2.5 + 100000*0.4 + 100*5) / 1e6},
		{"gemini-3.5-flash-lite", `{"usageMetadata":{"promptTokenCount":10000,"cachedContentTokenCount":8000,"candidatesTokenCount":100}}`, 10000, 8000, 0,
			(2000*0.3 + 8000*0.03 + 100*2.5) / 1e6},
		// The price of a cached token is not known, so it counts in full.
		{"gpt-4o", `{"usage":{"prompt_tokens":1000,"prompt_tokens_details":{"cached_tokens":500},"completion_tokens":0}}`, 1000, 500, 0, 1000 * 2.5 / 1e6},
	} {
		u := extractUsage([]byte(tc.raw))
		if u.PromptTokens != tc.prompt || u.CacheReadInputTokens != tc.read || u.CacheCreationInputTokens != tc.write || u.TotalTokens != u.PromptTokens+u.CompletionTokens {
			t.Errorf("%s: usage %+v", tc.model, u)
		}
		prompt, completion, _ := TokenRatesUSD(tc.model)
		got := float64(u.PromptTokens)*prompt + float64(u.CompletionTokens)*completion + priceAdjustment(tc.model, u)
		if math.Abs(got-tc.usd) > 1e-12 {
			t.Errorf("%s: costs %v, want %v", tc.model, got, tc.usd)
		}
	}
	if got := priceAdjustment("gpt-6-luna", Usage{PromptTokens: 10, CacheReadInputTokens: 10, CostUSD: 1}); got != 0 {
		t.Errorf("a charge the provider reported was changed by %v", got)
	}
}
