package runtime

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func TestValidateProposalSchemaSingleAndMultiField(t *testing.T) {
	single := model.Domain{AllowedAnswers: []string{"approve", "reject"}}
	schema := ProposalSchemaFor(single)
	ok := map[string]any{"answer": "approve", "answer_kind": "approve", "reasons": []any{"ok"}, "doubt": 0.1, "cited_evidence": []any{}}
	if err := ValidateProposalSchema(ok, schema); err != nil {
		t.Fatal(err)
	}
	if err := ValidateProposalSchema(map[string]any{"answer": "approve"}, schema); err == nil {
		t.Fatal("expected missing fields to fail")
	}

	multi := model.Domain{AnswerFields: []model.AnswerField{{Name: "sku", Type: "string", Required: true}}}
	mschema := ProposalSchemaFor(multi)
	good := map[string]any{
		"answer":         map[string]any{"sku": "A1"},
		"answer_kind":    "structured",
		"fields":         []any{map[string]any{"name": "sku", "value": "A1", "reason": "seen", "cited_evidence": []any{}}},
		"reasons":        []any{"seen"},
		"doubt":          0.2,
		"cited_evidence": []any{},
	}
	if err := ValidateProposalSchema(good, mschema); err != nil {
		t.Fatal(err)
	}
}
