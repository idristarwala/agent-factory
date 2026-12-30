package learning_test

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
)

func TestUnknownLessonFieldAsksInsteadOfInventing(t *testing.T) {
	d := model.Domain{
		AnswerFields: []model.AnswerField{{Name: "sku"}, {Name: "sale_price"}},
		Sources:      []map[string]any{{"name": "sku"}},
	}
	fields := learning.DomainFieldNames(d)
	unknown := learning.UnknownLessonField(learning.Reading{
		Statement: "Barcodes must be 12 digits",
		Scope:     map[string]any{"kind": "field", "field": "barcode"},
	}, fields)
	if unknown != "barcode" {
		t.Fatalf("unknown=%q fields=%v", unknown, fields)
	}
	q := learning.QuestionForUnknownField(unknown, fields)
	if q == "" || !containsAll(q, "barcode", "sku") {
		t.Fatalf("question=%q", q)
	}
	if learning.UnknownLessonField(learning.Reading{
		Statement: "SKU must stay uppercase",
		Scope:     map[string]any{"kind": "field", "field": "sku"},
	}, fields) != "" {
		t.Fatal("known field was treated as unknown")
	}
}

func containsAll(text string, parts ...string) bool {
	for _, part := range parts {
		if !contains(text, part) {
			return false
		}
	}
	return true
}

func contains(text, part string) bool {
	return len(text) >= len(part) && (text == part || len(part) == 0 || (func() bool {
		for i := 0; i+len(part) <= len(text); i++ {
			if text[i:i+len(part)] == part {
				return true
			}
		}
		return false
	})())
}
