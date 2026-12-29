package providers

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestSupportsAssistantPrefillDefaultsFalse(t *testing.T) {
	for _, pair := range [][2]string{{"gemini", "gemini-3.8-flash"}, {"anthropic", "claude-haiku-5.5"}, {"openai-compatible", "google/gemini-3.8-flash"}, {"openai", "gpt-6"}} {
		if SupportsAssistantPrefill(pair[0], pair[1]) {
			t.Fatalf("%s/%s should not support prefill", pair[0], pair[1])
		}
	}
}

func TestNormalizeTrailingAssistantAndConsecutiveAssistants(t *testing.T) {
	got := NormalizeMessages([]Message{
		{Role: "user", Content: "hello"},
		{Role: "assistant", Content: "first"},
		{Role: "assistant", Content: "second"},
	}, false)
	if len(got) != 3 || got[1].Role != "assistant" || got[1].Content != "first\nsecond" || got[2].Role != "user" {
		t.Fatalf("normalized=%#v", got)
	}
	empty := NormalizeMessages([]Message{{Role: "user", Content: "hi"}, {Role: "assistant", Content: ""}}, false)
	if len(empty) != 1 || empty[0].Role != "user" {
		t.Fatalf("empty trailing assistant should drop: %#v", empty)
	}
	prefill := NormalizeMessages([]Message{{Role: "user", Content: "hi"}, {Role: "assistant", Content: "keep"}}, true)
	if len(prefill) != 2 || prefill[1].Role != "assistant" {
		t.Fatalf("prefill providers may keep trailing assistant: %#v", prefill)
	}
}

func TestNormalizeToolResultOrdering(t *testing.T) {
	got := NormalizeMessages([]Message{
		{Role: "user", Content: "lookup"},
		{Role: "tool", Name: "search", ToolCallID: "c1", Content: "found"},
		{Role: "assistant", ToolCalls: []ToolCall{{ID: "c1", Function: ToolCallFunction{Name: "search", Arguments: "{}"}}}},
	}, false)
	if len(got) < 3 || got[1].Role != "assistant" || got[2].Role != "tool" {
		t.Fatalf("tool results must follow assistant tool calls: %#v", got)
	}
	if got[len(got)-1].Role == "assistant" {
		t.Fatalf("request still ends on assistant: %#v", got)
	}
	if err := ValidateToolPairing(got); err != nil {
		t.Fatal(err)
	}
}

func TestTauBenchPrefillFixtureReplaysOffline(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "taubench_prefill.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Provider string    `json:"provider"`
		Model    string    `json:"model"`
		Messages []Message `json:"messages"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	got := NormalizeMessages(fixture.Messages, SupportsAssistantPrefill(fixture.Provider, fixture.Model))
	if len(got) == 0 || got[len(got)-1].Role == "assistant" {
		t.Fatalf("tau-bench fixture still ends on assistant: %#v", got)
	}
	offline := NewOffline()
	if _, err := offline.Complete(nil, Request{Purpose: "turn", Messages: fixture.Messages, AllowedAnswers: []string{"ok", "cannot_answer"}}); err != nil {
		t.Fatal(err)
	}
}
