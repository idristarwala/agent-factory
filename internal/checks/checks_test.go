package checks

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/predicate"
)

func TestNumericBoundsAndCrossField(t *testing.T) {
	price, err := Parse(map[string]any{
		"id": "price_positive", "message": "price must be above zero",
		"assert": map[string]any{"field": "sale_price", "op": "gt", "value": 0},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := Context{Fields: map[string]any{"sale_price": 12.5, "list_price": 10.0}}
	if got := Evaluate(price, ctx); got.Finding != "passed" {
		t.Fatalf("positive price: %#v", got)
	}
	ctx.Fields["sale_price"] = 0
	if got := Evaluate(price, ctx); got.Finding != "failed" {
		t.Fatalf("zero price should fail: %#v", got)
	}

	cross, err := Parse(map[string]any{
		"id": "sale_lte_list", "action": "retry",
		"assert": map[string]any{"left": "sale_price", "op": "lte", "right": "list_price"},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx.Fields["sale_price"] = 12.5
	got := Evaluate(cross, ctx)
	if got.Finding != "failed" || !got.Retry {
		t.Fatalf("sale above list should retry: %#v", got)
	}
}

func TestPatternEnumRequiredAndWhen(t *testing.T) {
	sku, err := Parse(map[string]any{
		"id":     "sku_pattern",
		"assert": map[string]any{"field": "sku", "op": "pattern", "pattern": "^[A-Z]{3}-[0-9]+$"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if Evaluate(sku, Context{Fields: map[string]any{"sku": "ABC-12"}}).Finding != "passed" {
		t.Fatal("sku should match")
	}
	if Evaluate(sku, Context{Fields: map[string]any{"sku": "nope"}}).Finding != "failed" {
		t.Fatal("sku should fail")
	}

	cat, err := Parse(map[string]any{
		"id":     "category_enum",
		"assert": map[string]any{"field": "category", "op": "in", "values": []any{"shoes", "apparel"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if Evaluate(cat, Context{Fields: map[string]any{"category": "shoes"}}).Finding != "passed" {
		t.Fatal("enum should pass")
	}

	req, err := Parse(map[string]any{
		"id":     "title_required",
		"when":   map[string]any{"field": "on_sale", "op": "eq", "value": true},
		"assert": map[string]any{"field": "title", "op": "required"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if Evaluate(req, Context{Fields: map[string]any{"on_sale": false}}).Finding != "passed" {
		t.Fatal("when false should skip")
	}
	if Evaluate(req, Context{Fields: map[string]any{"on_sale": true, "title": ""}}).Finding != "failed" {
		t.Fatal("required title should fail")
	}
}

func TestSingleChoiceAnswerAndInput(t *testing.T) {
	spec, err := Parse(map[string]any{
		"id":     "split_needs_two",
		"when":   map[string]any{"field": "answer", "op": "eq", "value": "split"},
		"assert": map[string]any{"field": "input.item_count", "op": "gte", "value": 2},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := Context{Answer: "grouped", Input: map[string]any{"item_count": 1}}
	if Evaluate(spec, ctx).Finding != "passed" {
		t.Fatal("grouped answer should skip the split rule")
	}
	ctx.Answer = "split"
	if Evaluate(spec, ctx).Finding != "failed" {
		t.Fatal("split with one item should fail")
	}
	ctx.Input["item_count"] = 2
	if Evaluate(spec, ctx).Finding != "passed" {
		t.Fatal("split with two items should pass")
	}
}

func TestComposedChecksAndNamespaces(t *testing.T) {
	spec, err := Parse(map[string]any{
		"id": "sku_and_price",
		"assert": map[string]any{
			"all": []any{
				map[string]any{"field": "input.sku", "op": "eq", "value": "A1"},
				map[string]any{"field": "proposal.price", "op": "within", "value": 10, "tolerance": 0.2},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := Context{Input: map[string]any{"sku": "A1"}, Fields: map[string]any{"price": 10.1}}
	if Evaluate(spec, ctx).Finding != "passed" {
		t.Fatal("composed check should pass")
	}
	ctx.Fields["price"] = 12
	if Evaluate(spec, ctx).Finding != "failed" {
		t.Fatal("price outside tolerance should fail")
	}
}

func TestUnknownEvidenceIsCouldNotTell(t *testing.T) {
	spec, err := Parse(map[string]any{
		"id": "sku_present", "assert": map[string]any{"field": "evidence.sku", "op": "present"},
		"message": "sku required",
	})
	if err != nil {
		t.Fatal(err)
	}
	got := Evaluate(spec, Context{
		Facts: []predicate.Fact{{Name: "sku", Status: "unknown"}},
	})
	if got.Finding != "could_not_tell" {
		t.Fatalf("unknown evidence should be could_not_tell, got %#v", got)
	}
}

func TestWhenResultMatchMissUnknownAndEmpty(t *testing.T) {
	ctx := Context{Fields: map[string]any{"kind": "judgment"}}
	ok, unknown := WhenResult(nil, ctx)
	if !ok || unknown || !WhenMatches(nil, ctx) {
		t.Fatalf("empty clause should match, ok=%v unknown=%v", ok, unknown)
	}
	ok, unknown = WhenResult(map[string]any{"field": "kind", "op": "eq", "value": "judgment"}, ctx)
	if !ok || unknown || !WhenMatches(map[string]any{"field": "kind", "op": "eq", "value": "judgment"}, ctx) {
		t.Fatalf("match: ok=%v unknown=%v", ok, unknown)
	}
	ok, unknown = WhenResult(map[string]any{"field": "kind", "op": "eq", "value": "rule"}, ctx)
	if ok || unknown || WhenMatches(map[string]any{"field": "kind", "op": "eq", "value": "rule"}, ctx) {
		t.Fatalf("miss: ok=%v unknown=%v", ok, unknown)
	}
	ok, unknown = WhenResult(map[string]any{"field": "evidence.sku", "op": "present"}, Context{
		Facts: []predicate.Fact{{Name: "sku", Status: "unknown"}},
	})
	if !unknown {
		t.Fatalf("unknown evidence should be unknown, ok=%v unknown=%v", ok, unknown)
	}
	if WhenMatches(map[string]any{"field": "evidence.sku", "op": "present"}, Context{
		Facts: []predicate.Fact{{Name: "sku", Status: "unknown"}},
	}) {
		t.Fatal("unknown clause must not match")
	}
}

func TestRejectsUnsafeOrUnknownOps(t *testing.T) {
	if _, err := Parse(map[string]any{"id": "bad", "assert": map[string]any{"field": "x", "op": "eval"}}); err == nil {
		t.Fatal("unknown op should fail")
	}
	if _, err := Parse(map[string]any{"id": "format", "assert": map[string]any{"field": "x", "op": "required"}}); err == nil {
		t.Fatal("reserved id should fail")
	}
	if err := ValidateAll([]map[string]any{{"name": "format"}, {"id": "ok", "assert": map[string]any{"field": "n", "op": "gte", "value": 1}}}); err != nil {
		t.Fatal(err)
	}
}
