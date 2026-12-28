package learning_test

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/learning"
)

func TestDecisionWouldChangeComparesMultiFieldMaps(t *testing.T) {
	settled := map[string]any{"sale_price": 12.0, "category": "shoes"}
	same := []any{
		map[string]any{"sale_price": 12, "category": "shoes"},
		map[string]any{"sale_price": 12.0, "category": "shoes"},
		map[string]any{"category": "shoes", "sale_price": 12.0},
		map[string]any{"sale_price": 12.0, "category": "shoes"},
		map[string]any{"sale_price": 12.0, "category": "shoes"},
	}
	changed, err := learning.DecisionWouldChange(same, settled, 5)
	if err != nil {
		t.Fatal(err)
	}
	if changed {
		t.Fatal("identical multi-field answers must not count as a decision change")
	}

	differing := []any{
		map[string]any{"sale_price": 9.5, "category": "shoes"},
		map[string]any{"sale_price": 9.5, "category": "shoes"},
		map[string]any{"sale_price": 9.5, "category": "shoes"},
		map[string]any{"sale_price": 12.0, "category": "shoes"},
		map[string]any{"sale_price": 12.0, "category": "shoes"},
	}
	changed, err = learning.DecisionWouldChange(differing, settled, 5)
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Fatal("majority multi-field disagreement must count as a decision change")
	}
}

func TestAnswersEqualNormalizesNumericMaps(t *testing.T) {
	if !learning.AnswersEqual(
		map[string]any{"sale_price": 12, "nested": map[string]any{"n": 1}},
		map[string]any{"sale_price": 12.0, "nested": map[string]any{"n": 1.0}},
	) {
		t.Fatal("numeric map answers should compare equal")
	}
	if learning.AnswersEqual([]any{"a", "b"}, []any{"a", "c"}) {
		t.Fatal("different slices must not compare equal")
	}
}

func TestScopesAndEffectsUseCanonicalEquality(t *testing.T) {
	left := map[string]any{"kind": "field", "field": "sku", "equals": map[string]any{"sale_price": 12}}
	right := map[string]any{"kind": "field", "field": "sku", "equals": map[string]any{"sale_price": 12.0}}
	if !learning.ScopesOverlap(left, right) {
		t.Fatal("map equals values should overlap")
	}
	if learning.EffectsConflict(
		map[string]any{"answer": map[string]any{"sale_price": 12}},
		map[string]any{"answer": map[string]any{"sale_price": 12.0}},
	) {
		t.Fatal("identical multi-field effects must not conflict")
	}
	if !learning.EffectsConflict(
		map[string]any{"answer": map[string]any{"sale_price": 12}},
		map[string]any{"answer": map[string]any{"sale_price": 9}},
	) {
		t.Fatal("different multi-field effects must conflict")
	}
}
