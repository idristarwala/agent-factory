package providers

import (
	"errors"
	"testing"
)

func TestClassifyRefusalClasses(t *testing.T) {
	cases := []struct {
		msg  string
		want string
	}{
		{"this model does not support tools", CapTools},
		{"image input is not supported", CapImages},
		{"streaming is not supported", CapStream},
		{"system role is not supported", CapSystem},
		{"response_format json_schema is not supported", CapStructured},
		{"maximum context length is 8192 tokens", CapContext},
		{"unknown parameter: foo_bar", CapParam},
		{"unknown field prompt_cache_key", CapCacheKey},
	}
	for _, tc := range cases {
		got, _, window := ClassifyRefusal(errors.New(tc.msg))
		if got != tc.want {
			t.Fatalf("%q => %q want %q", tc.msg, got, tc.want)
		}
		if tc.want == CapContext && window != 8192 {
			t.Fatalf("context window %d", window)
		}
	}
	if cap, _, _ := ClassifyRefusal(errors.New("upstream timeout")); cap != "" {
		t.Fatalf("unrecognized error classified as %s", cap)
	}
}

func TestModelFactsCacheAndAdapt(t *testing.T) {
	facts := NewModelFacts()
	first := facts.Record(ModelFact{Provider: "openai", Model: "tiny", Capability: CapTools})
	second := facts.Record(ModelFact{Provider: "openai", Model: "tiny", Capability: CapTools})
	if !first || second {
		t.Fatalf("notice should fire once: first=%v second=%v", first, second)
	}
	if !facts.Has("openai", "tiny", CapTools) {
		t.Fatal("cache miss")
	}
	req := AdaptRequest(Request{Tools: []ToolDef{{Type: "function"}}, Images: []ImagePart{{URL: "https://example.test/a.png"}}, JSONSchema: map[string]any{"type": "object"}}, CapTools, 0)
	if len(req.Tools) != 0 {
		t.Fatal("tools should be stripped")
	}
}
