package predicate

import "testing"

func TestCrossFieldDiffAndRatio(t *testing.T) {
	diff, err := Parse(map[string]any{"op": "diff", "field": "on_hand", "right": "sales", "compare": "gt", "value": 0})
	if err != nil {
		t.Fatal(err)
	}
	ctx := Context{Input: map[string]any{"on_hand": 12.0, "sales": 0.0}, Compat: true}
	if got := Eval(diff, ctx); !got.OK {
		t.Fatalf("diff missed: %#v", got)
	}
	ratio, err := Parse(map[string]any{"op": "ratio", "field": "sales", "right": "on_hand", "compare": "eq", "value": 0})
	if err != nil {
		t.Fatal(err)
	}
	if got := Eval(ratio, ctx); !got.OK {
		t.Fatalf("ratio missed: %#v", got)
	}
}

func TestCrossRecordComparisons(t *testing.T) {
	expr, err := Parse(map[string]any{"field": "record.delay", "op": "gt", "right": "peer.delay"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := Context{
		Record: map[string]any{"delay": 9.0, "store": "south"},
		Peer:   map[string]any{"delay": 2.0, "store": "south"},
	}
	if got := Eval(expr, ctx); !got.OK {
		t.Fatalf("cross-record gt missed: %#v", got)
	}
	eq, err := Parse(map[string]any{"field": "record.store", "op": "eq", "right": "peer.store"})
	if err != nil {
		t.Fatal(err)
	}
	if got := Eval(eq, ctx); !got.OK {
		t.Fatalf("categorical cross-record eq missed: %#v", got)
	}
	some, err := Parse(map[string]any{"some": map[string]any{"in": "records", "assert": map[string]any{"field": "sales", "op": "eq", "value": 0}}})
	if err != nil {
		t.Fatal(err)
	}
	ctx.Records = []map[string]any{{"sales": 4.0}, {"sales": 0.0}}
	if got := Eval(some, ctx); !got.OK {
		t.Fatalf("records quantifier missed: %#v", got)
	}
}

func TestLegacyScopesStillEvaluate(t *testing.T) {
	expr, err := Parse(map[string]any{"kind": "field_equals", "field": "sku", "equals": "A1"})
	if err != nil {
		t.Fatal(err)
	}
	if got := Eval(expr, Context{Fields: map[string]any{"sku": "A1"}, Compat: true}); !got.OK {
		t.Fatalf("legacy scope broke: %#v", got)
	}
}
