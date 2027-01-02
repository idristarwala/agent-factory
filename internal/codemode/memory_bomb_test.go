package codemode_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/codemode"
)

func TestRuntimeSizedStarlarkAllocStopsAtMemoryCap(t *testing.T) {
	script := `
n = 100000
s = "x" * n
a = [s] * 1000
result = len(a)
`
	_, err := codemode.EvalPure(context.Background(), script, nil, codemode.Limits{
		Timeout: 2 * time.Second, MemoryMB: 1, MaxSteps: 100000,
	})
	if err == nil {
		t.Fatal("runtime-sized allocation must stop at MemoryMB")
	}
	if !strings.Contains(err.Error(), "allocation") && !strings.Contains(err.Error(), "MB") && !strings.Contains(err.Error(), "memory") {
		t.Fatalf("expected memory/allocation error, err=%v", err)
	}
}

func TestStarlarkListPlusEqualsKeepsAliases(t *testing.T) {
	got, err := codemode.EvalPure(context.Background(), `
a = [1]
b = a
b += [2]
result = len(a)
`, nil, codemode.Limits{Timeout: 2 * time.Second, MemoryMB: 8, MaxSteps: 10000})
	if err != nil {
		t.Fatal(err)
	}
	value, _ := got.Value.(map[string]any)
	if fmtLen(value["result"]) != 2 {
		t.Fatalf("list += must stay in place, got %#v", got.Value)
	}
}

func TestStarlarkOrdinaryGrowthStaysUnderMemoryCap(t *testing.T) {
	limits := codemode.Limits{Timeout: 3 * time.Second, MemoryMB: 64, MaxSteps: 200000}
	for _, script := range []string{
		"l = []\nfor i in range(4000):\n    l += [i]\nresult = len(l)",
		"s = ''\nfor i in range(4000):\n    s += '0123456789'\nresult = len(s)",
		"row = [1] * 20000\nl = []\nfor i in range(300):\n    l.append(row)\nresult = len(l)",
	} {
		if _, err := codemode.EvalPure(context.Background(), script, nil, limits); err != nil {
			t.Fatalf("ordinary growth failed for %q: %v", script, err)
		}
	}
}

func TestStarlarkReplaceUpperAndFormatRespectMemoryCap(t *testing.T) {
	limits := codemode.Limits{Timeout: 3 * time.Second, MemoryMB: 8, MaxSteps: 200000}
	cases := []string{
		"s = 'x' * 200000\nresult = s.replace('x', 'y' * 900)",
		"s = 'x' * 200000\nresult = [s.upper() for i in range(80)]",
		"s = 'x' * 200000\nresult = ['%s%s' % (s, s) for i in range(80)]",
	}
	for _, script := range cases {
		_, err := codemode.EvalPure(context.Background(), script, nil, limits)
		if err == nil {
			t.Fatalf("expected memory cap for %q", script)
		}
	}
}

func TestStarlarkJoinFormatAndPercentEstimateRepeatedGrowth(t *testing.T) {
	limits := codemode.Limits{Timeout: 3 * time.Second, MemoryMB: 8, MaxSteps: 200000}
	cases := []string{
		"s = 'x' * 100000\nresult = s.join(['a'] * 1000)",
		"s = 'x' * 100000\nresult = ('{0}' * 1000).format(s)",
		"s = 'x' * 100000\nresult = ('%(a)s' * 1000) % {'a': s}",
	}
	for _, script := range cases {
		_, err := codemode.EvalPure(context.Background(), script, nil, limits)
		if err == nil {
			t.Fatalf("expected memory cap for %q", script)
		}
	}
}

func TestStarlarkCopiesAndConvertedBuiltinsRespectMemoryCap(t *testing.T) {
	limits := codemode.Limits{Timeout: 3 * time.Second, MemoryMB: 8, MaxSteps: 200000}
	cases := []string{
		"s = 'x' * 100000\nresult = [s + 'y' for i in range(300)]",
		"s = 'x' * 100000\nresult = [str([s]) for i in range(300)]",
		"s = 'x' * 100000\ng = s.replace\nresult = [g('x', 'y') for i in range(300)]",
		"s = 'x' * 100000\ng = getattr(s, 'upper')\nresult = [g() for i in range(300)]",
		"result = list(range(3000000))",
	}
	for _, script := range cases {
		_, err := codemode.EvalPure(context.Background(), script, nil, limits)
		if err == nil {
			t.Fatalf("expected memory cap for %q", script)
		}
	}
}

func fmtLen(v any) int {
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
