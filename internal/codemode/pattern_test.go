package codemode

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestPatternStarlarkScoreAndLocalize(t *testing.T) {
	script := `
xs = [1.0, 1.1, 1.0, 1.2, 8.0, 1.1, 1.0, 1.0, 1.1, 1.0, 1.2, 1.0]
scored = pattern.score_anomalies(xs)
cps = pattern.detect_changepoints([1.0,1.0,1.0,1.0,1.0,1.0,1.0,1.0,6.0,6.0,6.0,6.0,6.0,6.0,6.0,6.0], "pelt")
result = {"n": scored["n"], "method": scored["method"], "changes": len(cps["change_points"])}
`
	got, err := EvalPure(context.Background(), script, nil, Limits{MaxSteps: 200000, Timeout: 3 * time.Second, MemoryMB: 32, Analytics: true, MaxRows: 20000})
	if err != nil {
		t.Fatal(err)
	}
	globals, _ := got.Value.(map[string]any)
	m, _ := globals["result"].(map[string]any)
	if m["n"] != int64(12) && m["n"] != 12 && m["n"] != float64(12) {
		t.Fatalf("score n=%v (%T) full=%#v", m["n"], m["n"], got.Value)
	}
}

func TestPatternHelpersRespectLimits(t *testing.T) {
	long := "[float(i % 7) for i in range(3000)]"
	for name, script := range map[string]string{
		"discover":  `result = pattern.discover_causal_graph({"a": XS, "b": XS})`,
		"estimate":  `result = pattern.estimate_causal_effect({"a": XS, "b": XS}, "a", "b")`,
		"vus":       `result = pattern.vus(XS, XS)`,
		"subseq":    `result = pattern.score_subsequences(XS)`,
		"anomalies": `result = pattern.score_anomalies(XS)`,
	} {
		script = strings.ReplaceAll(script, "XS", long)
		if _, err := EvalPure(context.Background(), script, nil, Limits{MaxRows: 100, MaxSteps: 1000000, Analytics: true}); err == nil || !strings.Contains(err.Error(), "row analytics cap") {
			t.Errorf("%s ignored MaxRows: %v", name, err)
		}
	}
}

func TestPatternHelpersChargeTheirLoops(t *testing.T) {
	for name, script := range map[string]string{
		"subseq": `result = pattern.score_subsequences([float(i % 7) for i in range(4000)])`,
		"discover": `xs = [float(i % 11) for i in range(4000)]
result = pattern.discover_causal_graph({str(k): xs for k in range(24)})`,
	} {
		_, err := EvalPure(context.Background(), script, nil, Limits{MaxSteps: 500000, MaxRows: 100000, Analytics: true})
		if err == nil || !strings.Contains(err.Error(), "step budget") {
			t.Errorf("%s ignored MaxSteps: %v", name, err)
		}
	}
	_, err := EvalPure(context.Background(), `result = pattern.score_subsequences([1.0 for i in range(5000)])`, nil, Limits{Analytics: true})
	if err == nil || !strings.Contains(err.Error(), "4096") {
		t.Errorf("5,000 points were accepted: %v", err)
	}
}

func TestPatternHelpersRunWithinLimits(t *testing.T) {
	script := `
rows = [{"site": s, "orders_baseline": 50, "orders_actual": 10 if s == "a" else 50, "visits_baseline": 100, "visits_actual": 100} for s in ["a", "b"]]
rca = pattern.localize_multidim_rca(rows, ["site"], numerator="orders", denominator="visits")
xs = [float((i * 7) % 13) for i in range(200)]
graph = pattern.discover_causal_graph({"a": xs, "b": [0.0] + xs[:-1]})
result = {"site": rca["causes"][0]["slice"]["site"], "edges": len(graph["edges"]), "roc": pattern.vus([0, 0, 0, 0], [0, 0, 1, 1])["vus_roc"]}
`
	got, err := EvalPure(context.Background(), script, nil, Limits{Analytics: true})
	if err != nil {
		t.Fatal(err)
	}
	globals, _ := got.Value.(map[string]any)
	result, _ := globals["result"].(map[string]any)
	if result["site"] != "a" || fmt.Sprint(result["roc"]) != "0.5" || fmt.Sprint(result["edges"]) == "0" {
		t.Fatalf("result=%#v", result)
	}
}

// One list or row can be aliased many times, so the limits must apply before
// anything is copied. 100 MB is the 64 MB cap plus the script itself.
func TestPatternHelpersRefuseBeforeCopying(t *testing.T) {
	for name, script := range map[string]string{
		"aliased rows":       `row = {"a": 1, "b": 2, "kpi": 1}` + "\nresult = pattern.localize_multidim_rca([row] * 1000000, ['a'])",
		"wide aliased rows":  "row = {str(i): i for i in range(20000)}\nresult = pattern.localize_multidim_rca([row] * 10000, ['1'])",
		"nested cell":        "row = {'a': [1] * 1000000, 'kpi': 1}\nresult = pattern.localize_multidim_rca([row] * 10000, ['a'])",
		"long dimensions":    "result = pattern.localize_multidim_rca([{'a': 1, 'kpi': 1}], ['a'] * 1000000)",
		"long aliased lists": "xs = [1.0] * 1000000\nresult = pattern.discover_causal_graph({str(i): xs for i in range(24)})",
		"many aliased lists": "xs = [1.0] * 4096\nresult = pattern.discover_causal_graph({str(i): xs for i in range(20000)})",
		"long series":        "result = pattern.score_anomalies([1.0] * 1000000)",
		"long scores":        "xs = [1.0] * 1000000\nresult = pattern.vus(xs, xs)",
	} {
		t.Run(name, func(t *testing.T) {
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			_, err := EvalPure(context.Background(), script, nil, Limits{Analytics: true})
			runtime.ReadMemStats(&after)
			if err == nil {
				t.Fatal("the script must be refused")
			}
			if used := (after.TotalAlloc - before.TotalAlloc) >> 20; used > 100 {
				t.Fatalf("allocated %d MB before refusing: %v", used, err)
			}
			t.Log(err)
		})
	}
}

func TestCausalEffectTakesControls(t *testing.T) {
	script := `
z = [float((i * 37) % 101) for i in range(300)]
x = [z[i] + float((i * 53) % 17) for i in range(300)]
y = [3 * z[i] + float((i * 29) % 13) for i in range(300)]
series = {"x": x, "y": y, "z": z}
plain = pattern.estimate_causal_effect(series, "x", "y")
held = pattern.estimate_causal_effect(series, "x", "y", controls=["z", "z"])
result = {"plain": plain["estimate"], "held": held["estimate"], "controls": held["controls"]}
`
	got, err := EvalPure(context.Background(), script, nil, Limits{Analytics: true})
	if err != nil {
		t.Fatal(err)
	}
	globals, _ := got.Value.(map[string]any)
	result, _ := globals["result"].(map[string]any)
	plain, _ := result["plain"].(float64)
	held, _ := result["held"].(float64)
	if plain < 1 || held > 0.5 || held < -0.5 || fmt.Sprint(result["controls"]) != "[z]" {
		t.Fatalf("the control changed nothing: %#v", result)
	}
	for name, controls := range map[string]string{
		"unknown": `["gone"]`, "treatment": `["x"]`, "too many": `["z"] * 1000`, "text": `"z"`,
	} {
		bad := strings.Replace(script, `["z", "z"]`, controls, 1)
		if _, err := EvalPure(context.Background(), bad, nil, Limits{Analytics: true}); err == nil {
			t.Errorf("%s controls were accepted", name)
		}
	}
}
