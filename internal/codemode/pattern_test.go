package codemode

import (
	"context"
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
