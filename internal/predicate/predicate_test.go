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
	got := Eval(expr, Context{ScopeMode: true, Facts: []Fact{{Name: "brands", Status: "unknown"}}})
	if !got.Unknown {
		t.Fatalf("unknown evidence collapsed: %#v", got)
	}
	eq, err := Parse(map[string]any{"field": "brands", "op": "eq", "value": "x"})
	if err != nil {
		t.Fatal(err)
	}
	unrelated := Eval(eq, Context{ScopeMode: true, Facts: []Fact{{Name: "product_record", Status: "unknown"}}})
	if unrelated.Unknown {
		t.Fatalf("unrelated unknown fact poisoned an absent field: %#v", unrelated)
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

func TestOverlapFieldToFieldToleranceNamespaceAndSets(t *testing.T) {
	fieldEq, _ := Parse(map[string]any{"field": "price", "op": "eq", "right": "msrp"})
	constEq, _ := Parse(map[string]any{"field": "price", "op": "eq", "value": 10})
	if !Overlap(fieldEq, constEq) {
		t.Fatal("field-to-field eq must stay potentially overlapping with a constant eq")
	}
	tolA, _ := Parse(map[string]any{"field": "price", "op": "eq", "value": 10.0, "tolerance": 0.5})
	tolB, _ := Parse(map[string]any{"field": "price", "op": "eq", "value": 10.4, "tolerance": 0.5})
	if !Overlap(tolA, tolB) {
		t.Fatal("eq with overlapping numeric tolerance must overlap")
	}
	tolC, _ := Parse(map[string]any{"field": "price", "op": "eq", "value": 12.0, "tolerance": 0.1})
	if Overlap(tolA, tolC) {
		t.Fatal("eq with disjoint tolerance bands must not overlap")
	}
	bare, _ := Parse(map[string]any{"field": "sku", "op": "eq", "value": "A"})
	ns, _ := Parse(map[string]any{"field": "evidence.sku", "op": "eq", "value": "B"})
	if Overlap(bare, ns) {
		t.Fatal("canonical sku vs evidence.sku with different values must stay disjoint")
	}
	inA, _ := Parse(map[string]any{"field": "color", "op": "in", "values": []any{"red", "blue"}})
	inB, _ := Parse(map[string]any{"field": "color", "op": "enum", "values": []any{"green", "blue"}})
	if !Overlap(inA, inB) {
		t.Fatal("in/enum sets that share a value must overlap")
	}
	inC, _ := Parse(map[string]any{"field": "color", "op": "in", "values": []any{"green"}})
	if Overlap(inA, inC) {
		t.Fatal("disjoint in/enum sets must not overlap")
	}
}

func TestDNFCapReturnsConservativeOverlap(t *testing.T) {
	nest := func() Expr {
		inner := Expr{Op: "eq", Field: "sku", Value: "A"}
		cur := inner
		for i := 0; i < 12; i++ {
			cur = Expr{Op: "all", All: []Expr{
				{Op: "any", Any: []Expr{cur, {Op: "eq", Field: "sku", Value: "B"}}},
				{Op: "any", Any: []Expr{{Op: "eq", Field: "color", Value: "red"}, {Op: "eq", Field: "color", Value: "blue"}}},
			}}
		}
		return cur
	}
	left := nest()
	right, _ := Parse(map[string]any{"field": "sku", "op": "eq", "value": "Z"})
	if !Overlap(left, right) {
		t.Fatal("DNF cap must conservatively report overlap")
	}
}
