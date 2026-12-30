package codemode_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/codemode"
)

func TestAnalyticsHardStepCapExceedsOrdinaryCodeMode(t *testing.T) {
	script := "x = 0\nfor i in range(600000):\n    x += 1\nresult = x"
	if _, err := codemode.EvalPure(context.Background(), script, nil, codemode.Limits{
		Timeout: 15 * time.Second, MaxSteps: 20000000, MemoryMB: 32,
	}); err == nil {
		t.Fatal("ordinary CodeMode must stay under the 5e6 hard step cap")
	}
	got, err := codemode.EvalPure(context.Background(), script, nil, codemode.Limits{
		Timeout: 15 * time.Second, MaxSteps: 20000000, MemoryMB: 32, Analytics: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Steps <= 5000000 {
		t.Fatalf("analytics run used %d steps, want more than the ordinary cap", got.Steps)
	}
}

func TestEvalPureTransformsListingsWithoutIO(t *testing.T) {
	script := `
skus = []
for item in listings:
    if item["keep"]:
        skus.append(item["sku"])
result = {"skus": skus, "count": len(skus), "answer": answer}
`
	got, err := codemode.EvalPure(context.Background(), script, map[string]any{
		"answer": "complete",
		"listings": []any{
			map[string]any{"sku": "A1", "keep": true},
			map[string]any{"sku": "B2", "keep": false},
		},
	}, codemode.Limits{MaxSteps: 1000, Timeout: time.Second, MemoryMB: 4})
	if err != nil {
		t.Fatal(err)
	}
	value, _ := got.Value.(map[string]any)
	result, _ := value["result"].(map[string]any)
	if fmtCount(result["count"]) != 1 {
		t.Fatalf("value=%#v", got.Value)
	}
}

func TestEvalPureRefusesCallLoadAndGas(t *testing.T) {
	if _, err := codemode.EvalPure(context.Background(), `result = call("lookup", {})`, nil, codemode.Limits{}); err == nil {
		t.Fatal("call must be refused in pure mode")
	}
	if _, err := codemode.EvalPure(context.Background(), "load(\"x.star\", \"y\")\nresult = 1", nil, codemode.Limits{}); err == nil {
		t.Fatal("load must be refused")
	}
	if _, err := codemode.EvalPure(context.Background(), "x = 0\nfor i in range(100000):\n    x += i\nresult = x", nil, codemode.Limits{MaxSteps: 50, Timeout: time.Second}); err == nil {
		t.Fatal("gas cap must stop a long loop")
	}
	if err := codemode.Parse("result = 1"); err != nil {
		t.Fatal(err)
	}
	if err := codemode.Parse("result = "); err == nil {
		t.Fatal("invalid syntax must fail parse")
	}
}

func TestEvalPureHonorsTimeout(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err := codemode.EvalPure(ctx, "x = 0\nfor i in range(10000000):\n    x += 1\nresult = x", nil, codemode.Limits{MaxSteps: 100000000, Timeout: 20 * time.Millisecond})
	if err == nil {
		t.Fatal("expected timeout or gas failure")
	}
	if !strings.Contains(err.Error(), "timeout") && !strings.Contains(err.Error(), "steps") && !strings.Contains(err.Error(), "cancel") {
		t.Fatalf("err=%v", err)
	}
}

func fmtCount(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	default:
		return -1
	}
}
