package providers

import "testing"

func TestProvidersSendTemperatureAndSeedWhenSet(t *testing.T) {
	temp := 0.0
	req := Request{Temperature: &temp, TemperatureSet: true, Seed: 868}
	cases := []struct {
		kind, model, wire string
		seed              bool
	}{
		{"openai", "gpt-4.1", "openai", true},
		{"anthropic", "claude-sonnet-5", "anthropic", false},
		{"gemini", "gemini-3.8-flash", "gemini", true},
	}
	for _, tc := range cases {
		p := newHTTP(tc.kind, "http://localhost", "k", tc.model, tc.wire, defaultOptions())
		_, raw, _ := p.buildCall(req, "hi", true)
		payload := raw.(map[string]any)
		got := payload
		if tc.wire == "gemini" {
			got = payload["generationConfig"].(map[string]any)
		}
		if got["temperature"] != 0.0 {
			t.Errorf("%s temperature=%v", tc.kind, got["temperature"])
		}
		_, hasSeed := got["seed"]
		if hasSeed != tc.seed {
			t.Errorf("%s seed sent=%v want %v payload=%v", tc.kind, hasSeed, tc.seed, got)
		}
	}
}

func TestProvidersOmitSamplingWhenUnset(t *testing.T) {
	p := newHTTP("openai", "http://localhost", "k", "gpt-4.1", "openai", defaultOptions())
	_, raw, _ := p.buildCall(Request{}, "hi", true)
	payload := raw.(map[string]any)
	if _, ok := payload["temperature"]; ok {
		t.Fatalf("temperature sent without a request value: %v", payload)
	}
	if _, ok := payload["seed"]; ok {
		t.Fatalf("seed sent without a request value: %v", payload)
	}
}
