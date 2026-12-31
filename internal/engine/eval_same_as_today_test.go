package engine_test

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNumericEvalScorecardIncludesSameAsToday(t *testing.T) {
	f := openFactory(t)
	d := defineForecastDomain(t, f, 104)
	path := filepath.Join(t.TempDir(), "forecast.jsonl")
	body := `{"observations":[{"name":"history","status":"present","value":"100, 100","source":"series","sensitivity":"internal"}],"expected":{"forecast":104,"category":"shoes"}}
{"id":"skip","input":{"sku":"x"},"expected":{"forecast":104,"category":"shoes"}}
{"observations":[{"name":"history","status":"failed","value":"100, 100","source":"series","sensitivity":"internal"}],"input":{"history":"100, 100"},"expected":{"forecast":104,"category":"shoes"}}
{"observations":[{"name":"history","value":"100, 100","source":"series","sensitivity":"internal"}],"input":{"history":"100, 100"},"expected":{"forecast":104,"category":"shoes"}}
`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	run, err := f.EvaluateLabeledCases(d.ID, "", path, "offline", nil)
	if err != nil {
		t.Fatal(err)
	}
	card := run.Scorecard
	for _, key := range []string{"design_rate", "baseline_rate", "baseline_cases", "skill", "min_skill", "same_as_today"} {
		if _, ok := card[key]; !ok {
			t.Fatalf("scorecard missing %s: %#v", key, card)
		}
	}
	if card["baseline_cases"] != 1 && card["baseline_cases"] != float64(1) {
		t.Fatalf("only the present history should count, got %v", card["baseline_cases"])
	}
}
