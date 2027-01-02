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

func TestStarlarkBuiltinAndSliceCopiesRespectMemoryCap(t *testing.T) {
	limits := codemode.Limits{Timeout: 3 * time.Second, MemoryMB: 8, MaxSteps: 200000}
	cases := []string{
		"a = [1] * 100000\nresult = [a[:] for i in range(300)]",
		"a = [1] * 100000\nresult = [enumerate(a) for i in range(100)]",
		"a = [1] * 100000\nresult = [zip(a, a) for i in range(100)]",
		"a = [1] * 100000\nresult = [reversed(a) for i in range(100)]",
		"s = ',' * 400000\nresult = [s.split(',') for i in range(15)]",
		"s = 'x' * 100000\nout = []\nfor i in range(1000):\n    b = s\n    b += 'y'\n    out.append(b)\nresult = len(out)",
	}
	for _, script := range cases {
		_, err := codemode.EvalPure(context.Background(), script, nil, limits)
		if err == nil {
			t.Fatalf("expected memory cap for %q", script)
		}
	}
}

func TestStarlarkIndexAssignmentEvaluatesIndexOnce(t *testing.T) {
	limits := codemode.Limits{Timeout: 2 * time.Second, MemoryMB: 8, MaxSteps: 10000}
	got, err := codemode.EvalPure(context.Background(), `
q = [1, 2, 3, 4]
d = {}
d[q.pop()] = 'a'
result = [d, q]
`, nil, limits)
	if err != nil {
		t.Fatal(err)
	}
	value, _ := got.Value.(map[string]any)
	items, _ := value["result"].([]any)
	dict, _ := items[0].(map[string]any)
	queue, _ := items[1].([]any)
	if len(dict) != 1 || dict["4"] != "a" || len(queue) != 3 {
		t.Fatalf("index assignment ran twice: %#v", got.Value)
	}

	got, err = codemode.EvalPure(context.Background(), `
q = [1, 2]
a = [10, 20, 30]
a[q.pop()] += 5
result = a
`, nil, limits)
	if err != nil {
		t.Fatal(err)
	}
	value, _ = got.Value.(map[string]any)
	added, _ := value["result"].([]any)
	if len(added) != 3 || fmtLen(added[2]) != 35 {
		t.Fatalf("index += changed the wrong slot: %#v", got.Value)
	}

	got, err = codemode.EvalPure(context.Background(), `
q = [1, 2]
a = [10, 20, 30]
a[q.pop()] *= 5
result = a
`, nil, limits)
	if err != nil {
		t.Fatal(err)
	}
	value, _ = got.Value.(map[string]any)
	scaled, _ := value["result"].([]any)
	if len(scaled) != 3 || fmtLen(scaled[2]) != 150 {
		t.Fatalf("index *= changed the wrong slot: %#v", got.Value)
	}
}

func TestStarlarkIndexPlusEqualsKeepsListIdentity(t *testing.T) {
	limits := codemode.Limits{Timeout: 3 * time.Second, MemoryMB: 64, MaxSteps: 200000}
	got, err := codemode.EvalPure(context.Background(), `
g = {'a': []}
for i in range(4000):
    g['a'] += [i]
result = len(g['a'])
`, nil, limits)
	if err != nil {
		t.Fatal(err)
	}
	value, _ := got.Value.(map[string]any)
	if fmtLen(value["result"]) != 4000 {
		t.Fatalf("dict list += stopped early: %#v", got.Value)
	}

	got, err = codemode.EvalPure(context.Background(), `
b = [[1]]
c = b[0]
b[0] += [9]
result = [c, b[0]]
`, nil, limits)
	if err != nil {
		t.Fatal(err)
	}
	value, _ = got.Value.(map[string]any)
	items, _ := value["result"].([]any)
	left, _ := items[0].([]any)
	right, _ := items[1].([]any)
	if len(left) != 2 || len(right) != 2 || fmtLen(left[1]) != 9 {
		t.Fatalf("index += replaced the shared list: %#v", got.Value)
	}

	got, err = codemode.EvalPure(context.Background(), `
d = {'l': [1]}
d['l'] += (2, 3)
result = d['l']
`, nil, limits)
	if err != nil {
		t.Fatal(err)
	}
	value, _ = got.Value.(map[string]any)
	grown, _ := value["result"].([]any)
	if len(grown) != 3 || fmtLen(grown[2]) != 3 {
		t.Fatalf("dict list += tuple failed: %#v", got.Value)
	}
}

func TestStarlarkBuiltinNamesCanBeParameters(t *testing.T) {
	got, err := codemode.EvalPure(context.Background(), `
f = lambda list: list(3)
g = lambda str: str(4)
result = [f(lambda x: x + 1), g(lambda x: x + 2)]
`, nil, codemode.Limits{Timeout: 2 * time.Second, MemoryMB: 8, MaxSteps: 10000})
	if err != nil {
		t.Fatal(err)
	}
	value, _ := got.Value.(map[string]any)
	items, _ := value["result"].([]any)
	if len(items) != 2 || fmtLen(items[0]) != 4 || fmtLen(items[1]) != 6 {
		t.Fatalf("parameter names list and str must stay local, got %#v", got.Value)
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
