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

func TestScopeAppliesNestedJSONAndConditions(t *testing.T) {
	facts := []model.Evidence{{
		Name: "product_record", Status: model.EvidencePresent,
		Value: map[string]any{"brands": "", "quantity": nil, "left": map[string]any{"title": "oat milk"}},
	}}
	if got := scopeApplies(map[string]any{"kind": "field", "field": "brands"}, facts, "case-a"); got != "applies" {
		t.Fatalf("nested brands missed: %s", got)
	}
	if got := scopeApplies(map[string]any{"kind": "field", "field": "product_record.brands"}, facts, "case-a"); got != "applies" {
		t.Fatalf("dotted brands missed: %s", got)
	}
	if got := scopeApplies(map[string]any{"kind": "field_equals", "field": "left.title", "equals": "oat milk"}, facts, "case-a"); got != "applies" {
		t.Fatalf("dotted title missed: %s", got)
	}
	if got := scopeApplies(map[string]any{"kind": "condition", "field": "brands", "when": "empty"}, facts, "case-a"); got != "applies" {
		t.Fatalf("empty brands condition missed: %s", got)
	}
	if got := scopeApplies(map[string]any{"kind": "condition", "field": "quantity", "when": "empty"}, facts, "case-a"); got != "applies" {
		t.Fatalf("null quantity condition missed: %s", got)
	}
	missing := []model.Evidence{{
		Name: "product_record", Status: model.EvidencePresent, Value: map[string]any{"name": "oats"},
	}}
	if got := scopeApplies(map[string]any{"kind": "condition", "field": "brands", "when": "missing"}, missing, "case-a"); got != "applies" {
		t.Fatalf("missing brands condition missed: %s", got)
	}
	if got := scopeApplies(map[string]any{"kind": "field", "field": "brands"}, missing, "case-a"); got != "cannot_tell" {
		t.Fatalf("missing brands should not count as present: %s", got)
	}
	unknown := []model.Evidence{{Name: "product_record", Status: model.EvidenceUnknown}}
	if got := scopeApplies(map[string]any{"kind": "condition", "field": "brands", "when": "missing"}, unknown, "case-a"); got != "cannot_tell" {
		t.Fatalf("unknown evidence treated as missing: %s", got)
	}
	failed := []model.Evidence{{Name: "product_record", Status: model.EvidenceFailed}}
	if got := scopeApplies(map[string]any{"kind": "field", "field": "brands"}, failed, "case-a"); got != "cannot_tell" {
		t.Fatalf("failed evidence treated as absent: %s", got)
	}
	jsonFacts := []model.Evidence{{
		Name: "product_record", Status: model.EvidencePresent, Value: `{"brands":null}`,
	}}
	if got := scopeApplies(map[string]any{"kind": "field", "field": "brands"}, jsonFacts, "case-a"); got != "applies" {
		t.Fatalf("json string nested brands missed: %s", got)
	}
	inputHit := scopeAppliesLookup(map[string]any{"kind": "field", "field": "sku"}, scopeLookup{
		CaseID: "case-a", Input: map[string]any{"sku": "A1"}, Facts: facts,
	})
	if inputHit != "applies" {
		t.Fatalf("case input missed: %s", inputHit)
	}
	metaHit := scopeAppliesLookup(map[string]any{"kind": "field_equals", "field": "channel", "equals": "retail"}, scopeLookup{
		CaseID: "case-a", Metadata: map[string]any{"channel": "retail"},
	})
	if metaHit != "applies" {
		t.Fatalf("case metadata missed: %s", metaHit)
	}
	if got := scopeApplies(map[string]any{"kind": "case", "case_id": "case-a", "field": "brands"}, facts, "case-b"); got != "does_not_apply" {
		t.Fatalf("case scope bled through nested field: %s", got)
	}
}

func TestComposedScopeQuantifier(t *testing.T) {
	facts := []model.Evidence{{
		Name: "listings", Status: model.EvidencePresent,
		Value: []any{map[string]any{"width": "regular"}, map[string]any{"width": "wide"}},
	}}
	scope := map[string]any{
		"every": map[string]any{"in": "listings", "assert": map[string]any{"field": "width", "op": "required"}},
	}
	if got := scopeApplies(scope, facts, "case-a"); got != "applies" {
		t.Fatalf("every scope: %s", got)
	}
}
