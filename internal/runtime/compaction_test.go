package runtime

import (
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func TestTier1CompactionClampsStaleToolOutput(t *testing.T) {
	messages := bulkyConversation(12, 900)
	got := clampOversizedMessages(messages, 3)
	got = deduplicateReads(got)
	got = clearStaleToolResults(got, 3)
	recent := got[len(got)-1]
	if recent.Content != "latest user turn" {
		t.Fatalf("recent turn lost: %#v", recent)
	}
	if got[len(got)-2].Content != messages[len(messages)-2].Content {
		t.Fatalf("recent tool output was not kept intact: %q", got[len(got)-2].Content)
	}
	clamped := false
	for _, msg := range got {
		if strings.Contains(msg.Content, "[clamped") || strings.Contains(msg.Content, "stale tool result cleared") || strings.Contains(msg.Content, "duplicate of earlier") {
			clamped = true
		}
	}
	if !clamped {
		t.Fatalf("tier 1 did not clamp or clear: %#v", got)
	}
}

func TestTier2SummarizingCheckpointKeepsCitations(t *testing.T) {
	messages := []model.ChatMessage{{Role: "system", Content: "system prompt with ev_keep"}}
	for i := 0; i < 10; i++ {
		messages = append(messages,
			model.ChatMessage{Role: "user", Content: "look up ev_item"},
			model.ChatMessage{Role: "assistant", Content: "calling", ToolCalls: []model.ChatToolCall{{ID: "c", Function: model.ChatToolCallFunction{Name: "lookup", Arguments: `{}`}}}},
			model.ChatMessage{Role: "tool", Name: "lookup", Content: strings.Repeat("payload ev_item ", 40) + ` {"artifact_id":"art_abc"}`},
		)
	}
	messages = append(messages, model.ChatMessage{Role: "user", Content: "finish"})
	got := CompactContext(messages, CompactionOptions{
		ContextTokens: 200, Trigger: 0.1, Target: 0.2, KeepRecent: 2,
		EvidenceIDs: []string{"ev_keep"}, Survival: map[string]any{"active_plan": "keep me"},
	})
	if got.Tier < 2 {
		t.Fatalf("expected tier 2+, got %#v", got)
	}
	joined := joinMessages(got.Messages)
	if !strings.Contains(joined, "system prompt") {
		t.Fatalf("system prompt dropped: %s", joined)
	}
	if !strings.Contains(joined, "ev_keep") && !strings.Contains(joined, "ev_item") {
		t.Fatalf("evidence ids dropped: %s", joined)
	}
	if !strings.Contains(joined, "keep me") {
		t.Fatalf("survival dropped: %s", joined)
	}
}

func TestTier3HardCeilingKeepsSystemEvidenceAndSurvival(t *testing.T) {
	messages := []model.ChatMessage{{Role: "system", Content: "SYSTEM PREFIX"}}
	for i := 0; i < 30; i++ {
		messages = append(messages, model.ChatMessage{Role: "user", Content: strings.Repeat("history ev_99 ", 50)})
	}
	got := CompactContext(messages, CompactionOptions{
		ContextTokens: 80, Trigger: 0.1, Target: 0.2, KeepRecent: 2,
		EvidenceIDs: []string{"ev_99"}, Survival: map[string]any{"ownership_brief": "owner-1"},
	})
	if got.Tier != 3 && got.Tokens > 80 {
		t.Fatalf("expected hard ceiling, got %#v", got)
	}
	joined := joinMessages(got.Messages)
	if !strings.Contains(joined, "SYSTEM PREFIX") {
		t.Fatalf("system dropped: %s", joined)
	}
	if !strings.Contains(joined, "ev_99") {
		t.Fatalf("evidence dropped: %s", joined)
	}
	if !strings.Contains(joined, "owner-1") {
		t.Fatalf("survival dropped: %s", joined)
	}
}

func TestCachePrefixStabilityAndBustWarning(t *testing.T) {
	stable := []model.ChatMessage{{Role: "system", Content: "prefix-a"}, {Role: "user", Content: "one"}}
	same := []model.ChatMessage{{Role: "system", Content: "prefix-a"}, {Role: "user", Content: "two"}}
	changed := []model.ChatMessage{{Role: "system", Content: "prefix-b"}, {Role: "user", Content: "two"}}
	if CachePrefix(stable) != CachePrefix(same) {
		t.Fatal("stable prefix changed across turns")
	}
	if WarnOnCacheBust(CachePrefix(stable), CachePrefix(same)) {
		t.Fatal("identical prefix reported as bust")
	}
	if !WarnOnCacheBust(CachePrefix(stable), CachePrefix(changed)) {
		t.Fatal("changed prefix should warn")
	}
}

func bulkyConversation(turns, size int) []model.ChatMessage {
	out := []model.ChatMessage{{Role: "system", Content: "system"}}
	blob := strings.Repeat("x", size)
	for i := 0; i < turns; i++ {
		out = append(out,
			model.ChatMessage{Role: "assistant", Content: blob, ToolCalls: []model.ChatToolCall{{Function: model.ChatToolCallFunction{Name: "lookup", Arguments: `{"q":"a"}`}}}},
			model.ChatMessage{Role: "tool", Name: "lookup", Content: blob},
		)
	}
	out = append(out, model.ChatMessage{Role: "user", Content: "latest user turn"})
	return out
}

func joinMessages(messages []model.ChatMessage) string {
	var b strings.Builder
	for _, msg := range messages {
		b.WriteString(msg.Content)
		b.WriteByte('\n')
	}
	return b.String()
}
