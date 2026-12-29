package providers

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateToolPairingAcceptsMatchedHistory(t *testing.T) {
	err := ValidateToolPairing([]Message{
		{Role: "user", Content: "lookup"},
		{Role: "assistant", ToolCalls: []ToolCall{{ID: "c1", Function: ToolCallFunction{Name: "search"}}}},
		{Role: "tool", Name: "search", ToolCallID: "c1", Content: "found"},
		{Role: "assistant", Content: "done"},
		{Role: "user", Content: "thanks"},
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestValidateToolPairingRejectsMissingResult(t *testing.T) {
	err := ValidateToolPairing([]Message{
		{Role: "assistant", ToolCalls: []ToolCall{{ID: "c2", Function: ToolCallFunction{Name: "get_order"}}}},
		{Role: "assistant", ToolCalls: []ToolCall{{ID: "c3", Function: ToolCallFunction{Name: "get_product"}}}},
		{Role: "tool", ToolCallID: "c2", Content: "order"},
		{Role: "tool", ToolCallID: "c3", Content: "product"},
	})
	if err == nil || !strings.Contains(err.Error(), "got no result") {
		t.Fatalf("expected pairing error, got %v", err)
	}
}

func TestRepairToolPairingKeepsSequentialCallsTogether(t *testing.T) {
	got := NormalizeMessages([]Message{
		{Role: "user", Content: "exchange"},
		{Role: "assistant", ToolCalls: []ToolCall{{ID: "c2", Function: ToolCallFunction{Name: "get_order", Arguments: "{}"}}}},
		{Role: "tool", Name: "get_order", ToolCallID: "c2", Content: "order"},
		{Role: "assistant", ToolCalls: []ToolCall{{ID: "c3", Function: ToolCallFunction{Name: "get_product", Arguments: "{}"}}}},
		{Role: "tool", Name: "get_product", ToolCallID: "c3", Content: "product"},
		{Role: "assistant", Content: "confirm?"},
		{Role: "user", Content: "yes"},
	}, false)
	if err := ValidateToolPairing(got); err != nil {
		t.Fatalf("normalized history failed pairing: %v %#v", err, got)
	}
	if got[1].Role != "assistant" || got[2].Role != "tool" || got[2].ToolCallID != "c2" {
		t.Fatalf("first call lost its result: %#v", got)
	}
	if got[3].Role != "assistant" || got[4].Role != "tool" || got[4].ToolCallID != "c3" {
		t.Fatalf("second call lost its result: %#v", got)
	}
}

func TestRepairToolPairingStubsSkippedCalls(t *testing.T) {
	got := NormalizeMessages([]Message{
		{Role: "user", Content: "cancel"},
		{Role: "assistant", ToolCalls: []ToolCall{
			{ID: "c1", Function: ToolCallFunction{Name: "get_order", Arguments: "{}"}},
			{ID: "c2", Function: ToolCallFunction{Name: "cancel_order", Arguments: "{}"}},
		}},
		{Role: "tool", Name: "get_order", ToolCallID: "c1", Content: "order"},
		{Role: "user", Content: "Continue from the previous assistant response."},
	}, false)
	if err := ValidateToolPairing(got); err != nil {
		t.Fatal(err)
	}
	if got[3].ToolCallID != "c2" || !strings.Contains(got[3].Content, "cancelled or skipped") {
		t.Fatalf("skipped call missing error stub: %#v", got)
	}
}

func TestTauBenchTurn3PairingFixture(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "taubench_turn3_pairing.json"))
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
	if err := ValidateToolPairing(fixture.Messages); err != nil {
		t.Fatalf("fixture itself should already be paired: %v", err)
	}
	got := NormalizeMessages(fixture.Messages, SupportsAssistantPrefill(fixture.Provider, fixture.Model))
	if err := ValidateToolPairing(got); err != nil {
		t.Fatalf("tau-bench turn-3 history failed strict pairing: %v %#v", err, got)
	}
	if len(got) == 0 || got[len(got)-1].Role == "assistant" {
		t.Fatalf("prefill fix regressed: %#v", got)
	}
	for i, msg := range got {
		if msg.Role != "assistant" || len(msg.ToolCalls) == 0 {
			continue
		}
		if i+1 >= len(got) || got[i+1].Role != "tool" || got[i+1].ToolCallID != msg.ToolCalls[0].ID {
			t.Fatalf("call %s is not followed by its result: %#v", msg.ToolCalls[0].ID, got)
		}
	}
}

func TestPrefillNormalizationKeepsToolPairing(t *testing.T) {
	got := NormalizeMessages([]Message{
		{Role: "user", Content: "return order 15"},
		{Role: "assistant", ToolCalls: []ToolCall{{ID: "c1", Function: ToolCallFunction{Name: "get_order", Arguments: "{}"}}}},
		{Role: "tool", Name: "get_order", ToolCallID: "c1", Content: "delivered"},
		{Role: "assistant", Content: "respond"},
	}, false)
	if err := ValidateToolPairing(got); err != nil {
		t.Fatal(err)
	}
	if got[len(got)-1].Role != "user" {
		t.Fatalf("expected user continuation after trailing assistant: %#v", got)
	}
}
