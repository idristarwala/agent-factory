package governance

import (
	"encoding/json"
	"math"
	"testing"
)

func TestSpendAmountReadsEveryWayMoneyIsWritten(t *testing.T) {
	over := math.Inf(1)
	for _, tc := range []struct {
		in   any
		want float64
	}{
		{500, 500}, {12.5, 12.5}, {json.Number("500"), 500}, {json.Number("-500.25"), 500.25},
		{"500", 500}, {"$500", 500}, {"US$500", 500}, {"€1.234,50", 1234.5}, {"1,234.50 USD", 1234.5},
		{"USD 1,234", 1234}, {"1,234,567", 1234567}, {"12,50 €", 12.5}, {"1 234,50 €", 1234.5}, {"CHF 1'200.00", 1200},
		{"-$500", 500}, {"$-500", 500}, {"($500)", 500}, {-500, 500}, {"$2k", 2000}, {"1.5 million dollars", 1.5e6}, {"500 dollars", 500},
		{map[string]any{"value": "500", "currency": "USD"}, 500},
		{"five hundred", over}, {"NaN", over}, {true, over}, {[]any{500}, over},
		{"", 0}, {nil, 0}, {0, 0},
	} {
		if got := SpendAmount(map[string]any{"amount": tc.in}, "amount", "value"); got != tc.want {
			t.Errorf("amount %#v counts as %v, want %v", tc.in, got, tc.want)
		}
	}
	if got := SpendAmount(map[string]any{"value": "complete", "cost": "$9"}, "amount", "value", "cost"); got != 9 {
		t.Errorf("a value that is not money hid the cost: %v", got)
	}
}
