package codemode_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/codemode"
)

func TestStarlarkRejectsHugeRepeatAndRange(t *testing.T) {
	limits := codemode.Limits{Timeout: 2 * time.Second, MemoryMB: 8, MaxSteps: 10000}
	cases := []string{
		`result = "a" * 1000000000`,
		`result = [0] * 100000000`,
		`result = range(1000000000)`,
		`result = "a" * (10**9)`,
		`result = [0] * (10**8)`,
		`result = range(10**9)`,
	}
	for _, script := range cases {
		start := time.Now()
		_, err := codemode.EvalPure(context.Background(), script, nil, limits)
		elapsed := time.Since(start)
		if err == nil {
			t.Fatalf("expected fast rejection for %q", script)
		}
		if elapsed > time.Second {
			t.Fatalf("%q took %s; guard must reject before allocating", script, elapsed)
		}
	}
}

func TestStarlarkAllowsSmallRepeatAndRange(t *testing.T) {
	script := `
s = "ab" * 3
xs = [0] * 4
n = 0
for i in range(50):
    n += 1
result = {"s": s, "xs": xs, "n": n}
`
	got, err := codemode.EvalPure(context.Background(), script, nil, codemode.Limits{Timeout: 2 * time.Second, MemoryMB: 4, MaxSteps: 10000})
	if err != nil {
		t.Fatal(err)
	}
	value, _ := got.Value.(map[string]any)
	result, _ := value["result"].(map[string]any)
	if result["s"] != "ababab" {
		t.Fatalf("small string repeat failed: %#v", got.Value)
	}
	xs, _ := result["xs"].([]any)
	if len(xs) != 4 {
		t.Fatalf("small list repeat failed: %#v", result["xs"])
	}
	if fmtCount(result["n"]) != 50 {
		t.Fatalf("range(50) failed: %#v", result["n"])
	}
}

func TestEvalPureUnwrapsReturnWithoutLeakingCodemode(t *testing.T) {
	got, err := codemode.EvalPure(context.Background(), `return {"sku": "A1", "n": 2}`, nil, codemode.Limits{Timeout: time.Second, MemoryMB: 4, MaxSteps: 1000})
	if err != nil {
		t.Fatal(err)
	}
	value, ok := got.Value.(map[string]any)
	if !ok {
		t.Fatalf("return dict must unwrap, got %#v", got.Value)
	}
	if value["sku"] != "A1" {
		t.Fatalf("unwrapped return=%#v", got.Value)
	}
	if _, leak := value["__codemode"]; leak {
		t.Fatalf("__codemode leaked into EvalPure value: %#v", value)
	}
	if _, leak := value["__result__"]; leak {
		t.Fatalf("__result__ leaked into EvalPure value: %#v", value)
	}

	assigned, err := codemode.EvalPure(context.Background(), `result = {"sku": "B2"}`, nil, codemode.Limits{Timeout: time.Second, MemoryMB: 4, MaxSteps: 1000})
	if err != nil {
		t.Fatal(err)
	}
	globals, _ := assigned.Value.(map[string]any)
	result, _ := globals["result"].(map[string]any)
	if result["sku"] != "B2" {
		t.Fatalf("assignment-style EvalPure changed: %#v", assigned.Value)
	}
}

func TestChargeRowsEnforcesByteBudget(t *testing.T) {
	_, err := codemode.EvalPure(context.Background(), `result = stats.binomial(0, 20000)`, nil, codemode.Limits{
		MaxRows: 20000, MaxSteps: 100000, Timeout: time.Second, MemoryMB: 1,
	})
	if err == nil {
		t.Fatal("chargeRows must charge row bytes against the memory cap")
	}
	if !strings.Contains(err.Error(), "allocation") && !strings.Contains(err.Error(), "MB") && !strings.Contains(err.Error(), "memory") {
		t.Fatalf("expected memory/allocation error, err=%v", err)
	}

	got, err := codemode.EvalPure(context.Background(), `result = stats.binomial(1, 10)`, nil, codemode.AnalyticsLimits())
	if err != nil {
		t.Fatal(err)
	}
	value, _ := got.Value.(map[string]any)
	if asF(value["result"]) <= 0 {
		t.Fatalf("small binomial should still run: %#v", got.Value)
	}
}
