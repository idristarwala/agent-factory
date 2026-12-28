package predicate

import "testing"

func TestBooleanCompositionAndNamespaces(t *testing.T) {
	expr, err := Parse(map[string]any{
		"all": []any{
			map[string]any{"field": "input.sku", "op": "eq", "value": "A1"},
			map[string]any{"field": "proposal.price", "op": "gt", "value": 0},
			map[string]any{"not": map[string]any{"field": "evidence.blocked", "op": "eq", "value": true}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := Context{
		Input:    map[string]any{"sku": "A1"},
		Proposal: map[string]any{"price": 4.0},
		Evidence: map[string]any{"blocked": false},
	}
	if got := Eval(expr, ctx); !got.OK {
		t.Fatalf("composed predicate missed: %#v", got)
	}
	ctx.Proposal["price"] = 0.0
	if got := Eval(expr, ctx); got.OK {
		t.Fatal("price 0 should fail")
	}
}

func TestStrictNamespaceDoesNotBleed(t *testing.T) {
	expr, err := Parse(map[string]any{"field": "evidence.sku", "op": "eq", "value": "A1"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := Context{Input: map[string]any{"sku": "A1"}, Evidence: map[string]any{}}
	if got := Eval(expr, ctx); got.OK {
		t.Fatal("evidence.sku must not read input.sku")
	}
}

func TestQuantifiersAndTolerances(t *testing.T) {
	every, err := Parse(map[string]any{
		"every": map[string]any{"in": "listings", "assert": map[string]any{"field": "width", "op": "required"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := Context{Listings: []any{
		map[string]any{"width": "regular"},
		map[string]any{"width": "wide"},
	}}
	if got := Eval(every, ctx); !got.OK {
		t.Fatalf("every missed: %#v", got)
	}
	distinct, err := Parse(map[string]any{"distinct": map[string]any{"in": "listings", "key": "model", "op": "gt", "value": 1}})
	if err != nil {
		t.Fatal(err)
	}
	ctx.Listings = []any{map[string]any{"model": "M1"}, map[string]any{"model": "M2"}}
	if got := Eval(distinct, ctx); !got.OK {
		t.Fatalf("distinct missed: %#v", got)
	}
	within, err := Parse(map[string]any{"field": "proposal.price", "op": "within", "value": 10, "tolerance": 0.5})
	if err != nil {
		t.Fatal(err)
	}
	if got := Eval(within, Context{Proposal: map[string]any{"price": 10.4}}); !got.OK {
		t.Fatalf("tolerance missed: %#v", got)
	}
	date, err := Parse(map[string]any{"field": "input.day", "op": "date_within", "value": "2026-01-02", "tolerance": "24h"})
	if err != nil {
		t.Fatal(err)
	}
	if got := Eval(date, Context{Input: map[string]any{"day": "2026-01-02"}}); !got.OK {
		t.Fatalf("date tolerance missed: %#v", got)
	}
}

func TestUnknownEvidenceStaysUnknown(t *testing.T) {
	expr, err := Parse(map[string]any{"kind": "field", "field": "brands"})
	if err != nil {
		t.Fatal(err)
	}
	got := Eval(expr, Context{ScopeMode: true, Facts: []Fact{{Name: "product_record", Status: "unknown"}}})
	if !got.Unknown {
		t.Fatalf("unknown evidence collapsed: %#v", got)
	}
}

func TestOverlapDetectsDisjointEquals(t *testing.T) {
	left, _ := Parse(map[string]any{"field": "sku", "op": "eq", "value": "A"})
	right, _ := Parse(map[string]any{"field": "sku", "op": "eq", "value": "B"})
	if Overlap(left, right) {
		t.Fatal("sku=A and sku=B must not overlap")
	}
	open, _ := Parse(map[string]any{"field": "price", "op": "gt", "value": 0})
	if !Overlap(left, open) {
		t.Fatal("sku=A and price>0 can both hold")
	}
	if ScopeOverlap(
		map[string]any{"kind": "field_equals", "field": "sku", "equals": "A"},
		map[string]any{"kind": "field_equals", "field": "sku", "equals": "B"},
	) {
		t.Fatal("legacy field equals should stay disjoint")
	}
	if !ScopeOverlap(
		map[string]any{"kind": "all"},
		map[string]any{"kind": "field", "field": "sku"},
	) {
		t.Fatal("domain scope overlaps everything")
	}
	notA, _ := Parse(map[string]any{"not": map[string]any{"field": "sku", "op": "eq", "value": "A"}})
	if Overlap(left, notA) {
		t.Fatal("sku=A and not sku=A must not overlap")
	}
}
