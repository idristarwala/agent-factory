package providers

import "testing"

func TestGeminiStreamAssignsUniqueToolCallIDs(t *testing.T) {
	acc := &streamToolAcc{}
	acc.geminiParts([]any{map[string]any{"functionCall": map[string]any{"name": "lookup", "args": map[string]any{"id": "1"}}}})
	acc.geminiParts([]any{map[string]any{"functionCall": map[string]any{"name": "lookup", "args": map[string]any{"id": "2"}}}})
	if len(acc.calls) != 2 {
		t.Fatalf("calls=%d", len(acc.calls))
	}
	if acc.calls[0].ID == "" || acc.calls[0].ID == acc.calls[1].ID {
		t.Fatalf("ids=%q %q", acc.calls[0].ID, acc.calls[1].ID)
	}
}

func TestSanitizeGeminiSchemaConvertsAnyOfNull(t *testing.T) {
	got := sanitizeGeminiSchema(map[string]any{
		"anyOf": []any{
			map[string]any{"type": "string"},
			map[string]any{"type": "null"},
		},
	}).(map[string]any)
	if got["nullable"] != true {
		t.Fatalf("schema=%#v", got)
	}
	if _, ok := got["anyOf"]; ok {
		t.Fatalf("anyOf should be rewritten: %#v", got)
	}
	if got["type"] != "string" {
		t.Fatalf("type=%v", got["type"])
	}
}

func TestRepairToolPairingDedupsCallIDs(t *testing.T) {
	got := RepairToolPairing([]Message{
		{Role: "assistant", ToolCalls: []ToolCall{
			{ID: "gemini_0", Type: "function", Function: ToolCallFunction{Name: "a"}},
			{ID: "gemini_0", Type: "function", Function: ToolCallFunction{Name: "b"}},
		}},
		{Role: "tool", ToolCallID: "gemini_0", Content: "one"},
		{Role: "tool", Content: "two"},
	})
	if err := ValidateToolPairing(got); err != nil {
		t.Fatal(err)
	}
}
