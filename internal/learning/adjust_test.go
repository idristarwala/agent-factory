package learning

import (
	"math"
	"testing"
)

func TestPercentOffsetMultiplyAndBounds(t *testing.T) {
	pct := 15.0
	got, traces := ApplyNumericAdjustments(100.0, []NumericAdjustment{{Percent: &pct}})
	if got != 115.0 {
		t.Fatalf("+15%% of 100 = %v traces=%#v", got, traces)
	}
	neg := -10.0
	got, _ = ApplyNumericAdjustments(100.0, []NumericAdjustment{{Percent: &neg}})
	if got != 90.0 {
		t.Fatalf("-10%% of 100 = %v", got)
	}
	mul := 1.1
	got, _ = ApplyNumericAdjustments(100.0, []NumericAdjustment{{Multiply: &mul}})
	if math.Abs(got.(float64)-110) > 1e-9 {
		t.Fatalf("x1.1 = %v", got)
	}
	off := -3.0
	got, _ = ApplyNumericAdjustments(100.0, []NumericAdjustment{{Offset: &off}})
	if got != 97.0 {
		t.Fatalf("-3 = %v", got)
	}
	min, max := 0.0, 120.0
	big := 50.0
	got, _ = ApplyNumericAdjustments(100.0, []NumericAdjustment{{Percent: &big, Min: &min, Max: &max}})
	if got != 120.0 {
		t.Fatalf("clamp max = %v", got)
	}
	got, _ = ApplyNumericAdjustments(0.0, []NumericAdjustment{{Percent: &pct}})
	if got != 0.0 {
		t.Fatalf("0 * 1.15 = %v", got)
	}
}

func TestCombinedAdjustmentsUseDocumentedOrder(t *testing.T) {
	pct := 10.0
	off := -3.0
	got, _ := ApplyNumericAdjustments(100.0, []NumericAdjustment{{Offset: &off}, {Percent: &pct}})
	if got != 107.0 {
		t.Fatalf("percent then offset should yield 107, got %v", got)
	}
}

func TestInvalidTargetsAreFlagged(t *testing.T) {
	pct := 15.0
	got, traces := ApplyNumericAdjustments("shoes", []NumericAdjustment{{Percent: &pct}})
	if got != "shoes" {
		t.Fatalf("non-numeric answer mutated: %v", got)
	}
	if len(traces) != 1 || traces[0].Applied || traces[0].Reason == "" {
		t.Fatalf("expected flagged invalid target: %#v", traces)
	}
	nan := math.NaN()
	got, traces = ApplyNumericAdjustments(100.0, []NumericAdjustment{{Percent: &nan}})
	if got != 100.0 {
		t.Fatalf("NaN percent mutated answer: %v", got)
	}
}

func TestParseAdjustmentWords(t *testing.T) {
	adj, ok := ParseAdjustmentWords("increase the forecast by +15%")
	if !ok || adj.Percent == nil || *adj.Percent != 15 {
		t.Fatalf("parse +15%%: %#v %v", adj, ok)
	}
	adj, ok = ParseAdjustmentWords("apply x1.1 to demand")
	if !ok || adj.Multiply == nil || *adj.Multiply != 1.1 {
		t.Fatalf("parse x1.1: %#v", adj)
	}
	adj, ok = ParseAdjustmentWords("subtract -3 units from quantity")
	if !ok || adj.Offset == nil || *adj.Offset != -3 {
		t.Fatalf("parse -3 units: %#v", adj)
	}
}

func TestAdjustmentConflicts(t *testing.T) {
	left := map[string]any{"adjustments": []any{map[string]any{"percent": 15.0, "field": "forecast"}}}
	right := map[string]any{"adjustments": []any{map[string]any{"percent": -20.0, "field": "forecast"}}}
	if !AdjustmentsConflict(left, right) {
		t.Fatal("opposing percents should conflict")
	}
	same := map[string]any{"adjustments": []any{map[string]any{"percent": 15.0, "field": "forecast"}}}
	if AdjustmentsConflict(left, same) {
		t.Fatal("identical adjustments should not conflict")
	}
	fixed := map[string]any{"fields": map[string]any{"forecast": 100.0}}
	if !AdjustmentsConflict(left, fixed) {
		t.Fatal("fixed replacement and numeric adjustment on the same field should conflict")
	}
	other := map[string]any{"fields": map[string]any{"category": "shoes"}}
	if AdjustmentsConflict(left, other) {
		t.Fatal("unrelated fixed field should not conflict")
	}
}

func TestFieldScopedAdjustmentLeavesOtherFields(t *testing.T) {
	pct := 15.0
	answer := map[string]any{"forecast": 100.0, "category": "shoes"}
	got, _ := ApplyNumericAdjustments(answer, []NumericAdjustment{{Field: "forecast", Percent: &pct}})
	m := got.(map[string]any)
	if m["forecast"] != 115.0 || m["category"] != "shoes" {
		t.Fatalf("scoped adjust %#v", m)
	}
	scalar, traces := ApplyNumericAdjustments(100.0, []NumericAdjustment{{Field: "forecast", Percent: &pct}})
	if scalar != 115.0 || len(traces) == 0 || !traces[0].Applied {
		t.Fatalf("scalar field-tagged adjust %#v %#v", scalar, traces)
	}
}
