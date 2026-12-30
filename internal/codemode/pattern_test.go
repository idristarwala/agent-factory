package codemode

import (
	"context"
	"fmt"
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
