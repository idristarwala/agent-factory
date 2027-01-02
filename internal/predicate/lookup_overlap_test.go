package predicate

import "testing"

func TestNotEqualComparisons(t *testing.T) {
	for _, tc := range []struct {
		left, right float64
		want        bool
	}{{1, 2, true}, {2, 2, false}} {
		if got := compareFloat(tc.left, "neq", tc.right, "x"); got.OK != tc.want {
			t.Errorf("%v neq %v: %+v", tc.left, tc.right, got)
		}
	}
	ctx := Context{Input: map[string]any{"a": 5.0, "b": 2.0}}
	for _, op := range []string{"diff", "ratio"} {
		for value, want := range map[float64]bool{99: true, map[string]float64{"diff": 3, "ratio": 2.5}[op]: false} {
			expr, err := Parse(map[string]any{"op": op, "field": "input.a", "right": "input.b", "compare": "neq", "value": value})
			if err != nil {
				t.Fatal(err)
			}
			if got := Eval(expr, ctx); got.OK != want {
				t.Errorf("%s neq %v: %+v", op, value, got)
			}
		}
	}
}

func TestMissingAnswerFieldIsNotFound(t *testing.T) {
	for name, ctx := range map[string]Context{
		"plain answer":  {Answer: "approve"},
		"mapped answer": {Answer: map[string]any{"status": "ok"}},
		"fields":        {Answer: "approve", Fields: map[string]any{"status": "ok"}},
	} {
		if v, found, _ := lookup(ctx, "answer.reason"); found || v != nil {
			t.Errorf("%s: answer.reason gave %v", name, v)
		}
		if _, found, _ := lookup(ctx, "answer"); !found {
			t.Errorf("%s: answer itself is missing", name)
		}
		if v, _, _ := lookup(ctx, "answer.status"); name != "plain answer" && v != "ok" {
			t.Errorf("%s: answer.status gave %v", name, v)
		}
	}
}

func TestOverlapOfEmptyAndUnrelatedConstraints(t *testing.T) {
	notEmpty := Expr{Op: "neq", Field: "input.a", Value: ""}
	if !conjunctionSAT([]Expr{notEmpty}) {
		t.Error("neq \"\" alone is satisfiable")
	}
	if conjunctionSAT([]Expr{{Op: "eq", Field: "input.a", Value: ""}, notEmpty}) {
		t.Error("eq \"\" and neq \"\" cannot both hold")
	}
	scope := func(field, value string) map[string]any {
		return map[string]any{"kind": "field", "field": field, "equals": value}
	}
	if !legacyOverlap(scope("brand", "a"), scope("color", "b")) {
		t.Error("scopes on different fields can overlap")
	}
	if legacyOverlap(scope("brand", "a"), scope("brand", "b")) {
		t.Error("scopes that need different values of one field cannot overlap")
	}
}
