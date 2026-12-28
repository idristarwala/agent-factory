package engine

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func TestScopeAppliesCaseAndFieldRules(t *testing.T) {
	facts := []model.Evidence{{Name: "destination", Status: model.EvidencePresent, Value: "north"}}
	if got := scopeApplies(map[string]any{"kind": "case", "case_id": "case-a"}, facts, "case-b"); got != "does_not_apply" {
		t.Fatalf("case scope bled: %s", got)
	}
	if got := scopeApplies(map[string]any{"kind": "case", "case_id": "case-a"}, facts, "case-a"); got != "applies" {
		t.Fatalf("case scope missed target: %s", got)
	}
	if got := scopeApplies(map[string]any{"kind": "field"}, facts, "case-a"); got != "does_not_apply" {
		t.Fatalf("empty field matched: %s", got)
	}
	if got := scopeApplies(map[string]any{"kind": "unknown"}, facts, "case-a"); got != "does_not_apply" {
		t.Fatalf("unknown scope matched: %s", got)
	}
	if got := scopeApplies(map[string]any{"kind": "field", "field": "destination", "equals": "north"}, facts, "case-a"); got != "applies" {
		t.Fatalf("field scope missed: %s", got)
	}
	if got := scopeApplies(map[string]any{"kind": "field", "field": "destination", "equals": "south"}, facts, "case-a"); got != "does_not_apply" {
		t.Fatalf("field value mismatch applied: %s", got)
	}
	if got := scopeApplies(map[string]any{"kind": "all"}, facts, "case-a"); got != "applies" {
		t.Fatalf("all scope should apply: %s", got)
	}
}
