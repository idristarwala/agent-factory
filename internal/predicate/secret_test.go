package predicate

import (
	"strings"
	"testing"
)

func TestSecretEvidenceCannotBeRead(t *testing.T) {
	const secret = "s3cr3t-value"
	ctx := Context{
		Fields: map[string]any{"total": "5"},
		// Evidence should not hold secrets. The fact still wins when it does.
		Evidence: map[string]any{"token": secret, "vendor": map[string]any{"key": secret}, "sku": "A1"},
		Facts: []Fact{
			{Name: "token", Status: "present", Value: secret, Secret: true},
			{Name: "vendor", Status: "present", Value: map[string]any{"key": secret}, Secret: true},
			{Name: "sku", Status: "present", Value: "A1"},
		},
	}
	for _, compat := range []bool{true, false} {
		ctx.Compat = compat
		for _, raw := range []map[string]any{
			{"field": "evidence.token", "op": "eq", "value": "guess"},
			{"field": "token", "op": "eq", "value": secret},
			{"field": "token", "op": "pattern", "pattern": "^s"},
			{"field": "token", "op": "nonempty"},
			{"field": "evidence.vendor.key", "op": "in", "values": []any{"a"}},
			{"field": "total", "op": "eq", "right": "evidence.token"},
			{"field": "total", "op": "neq", "right": "token"},
			{"count": map[string]any{"in": "evidence.vendor", "op": "gt", "value": 0}},
		} {
			expr, err := Parse(raw)
			if err != nil {
				t.Fatalf("%v: %v", raw, err)
			}
			got := Eval(expr, ctx)
			if !got.Unknown || got.OK || strings.Contains(got.Detail, secret) {
				t.Errorf("compat=%v %v: %#v", compat, raw, got)
			}
		}
		for op, ok := range map[string]bool{"required": true, "present": true, "missing": false, "absent": false} {
			expr, err := Parse(map[string]any{"field": "evidence.token", "op": op})
			if err != nil {
				t.Fatal(err)
			}
			if got := Eval(expr, ctx); got.OK != ok || got.Unknown {
				t.Errorf("%s: %#v", op, got)
			}
		}
		expr, _ := Parse(map[string]any{"field": "evidence.sku", "op": "eq", "value": "A1"})
		if got := Eval(expr, ctx); !got.OK {
			t.Errorf("other evidence: %#v", got)
		}
	}
}
