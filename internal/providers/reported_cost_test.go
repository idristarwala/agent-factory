package providers

import (
	"fmt"
	"testing"
)

func TestExtractUsageReadsTheReportedCharge(t *testing.T) {
	for raw, want := range map[string]float64{
		`{"usage":{"prompt_tokens":10,"completion_tokens":5,"cost":0.002}}`: 0.002,
		`{"usage":{"prompt_tokens":10,"completion_tokens":5,"cost":-1}}`:    0,
		`{"usage":{"prompt_tokens":10,"completion_tokens":5,"cost":0}}`:     0,
		`{"usage":{"prompt_tokens":10,"completion_tokens":5}}`:              0,
	} {
		if got := extractUsage([]byte(raw)); got.CostUSD != want || got.TotalTokens != 15 {
			t.Errorf("%s: %+v, want charge %v", raw, got, want)
		}
	}
}

func TestStreamKeepsAChargeSentWithoutTokens(t *testing.T) {
	for _, tc := range []struct {
		kind   string
		chunks []string
	}{
		{"openai-compatible", []string{`{"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`, `{"usage":{"cost":0.002}}`}},
		{"openai-compatible", []string{`{"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15,"cost":0.002}}`}},
		{"anthropic", []string{`{"type":"message_start","message":{"usage":{"cost":0.002}}}`, `{"type":"message_delta","usage":{"input_tokens":10,"output_tokens":5}}`}},
	} {
		var got Usage
		for _, chunk := range tc.chunks {
			_, u, _ := extractStreamDelta(tc.kind, []byte(chunk), nil)
			got = mergeStreamUsage(got, u)
		}
		if got.CostUSD != 0.002 || got.TotalTokens != 15 {
			t.Errorf("%s: %+v", tc.kind, got)
		}
	}
}

func TestSumsKeepUnpricedTokensApart(t *testing.T) {
	priced := Usage{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15, CostUSD: 0.002}
	silent := Usage{PromptTokens: 100, CompletionTokens: 50, TotalTokens: 150}
	want := UnpricedTokens{Summed: true, Prompt: 200, Completion: 100, Total: 300}
	for i, sum := range []Usage{
		AddUsage(AddUsage(priced, silent), silent),
		AddUsage(AddUsage(silent, silent), priced),
		AddUsage(Usage{}, AddUsage(silent, AddUsage(silent, priced))),
	} {
		if sum.Unpriced != want || sum.TotalTokens != 315 || fmt.Sprintf("%.4f", sum.CostUSD) != "0.0020" {
			t.Errorf("order %d: %+v", i, sum)
		}
	}
}
