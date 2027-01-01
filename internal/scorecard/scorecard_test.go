package scorecard

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func scorecardTestdata(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("caller")
	}
	return filepath.Join(filepath.Dir(file), "..", "..", "benchmarks", "proveit", "testdata")
}

func TestScorecardGoldenAndDeterministicFormat(t *testing.T) {
	root := scorecardTestdata(t)
	raw, err := os.ReadFile(filepath.Join(root, "recorded.json"))
	if err != nil {
		t.Fatal(err)
	}
	var recorded map[string]any
	if err := json.Unmarshal(raw, &recorded); err != nil {
		t.Fatal(err)
	}
	csvOut, markdown := WriteGolden(recorded, "1.3.0")
	for name, got := range csvOut {
		want, err := os.ReadFile(filepath.Join(root, "golden", name))
		if err != nil {
			t.Fatal(err)
		}
		if got != strings.ReplaceAll(string(want), "\r\n", "\n") {
			t.Fatalf("%s mismatch\nGOT:\n%s\nWANT:\n%s", name, got, want)
		}
		if strings.Contains(got, "\\") {
			t.Fatalf("%s contains backslash", name)
		}
	}
	wantMD, err := os.ReadFile(filepath.Join(root, "golden", "SCORECARD.md"))
	if err != nil {
		t.Fatal(err)
	}
	if markdown != strings.ReplaceAll(string(wantMD), "\r\n", "\n") {
		t.Fatalf("markdown mismatch\nGOT:\n%s\nWANT:\n%s", markdown, wantMD)
	}
	if FormatNumber(0.4) != "0.400000" || FormatNumber(1.2) != "1.200000" || FormatNumber(-0.3) != "-0.300000" {
		t.Fatal("numeric format")
	}
}

func TestScorecardPublicationGates(t *testing.T) {
	root := scorecardTestdata(t)
	raw, err := os.ReadFile(filepath.Join(root, "recorded.json"))
	if err != nil {
		t.Fatal(err)
	}
	var recorded map[string]any
	if err := json.Unmarshal(raw, &recorded); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	card, tables := Build(recorded, "1.3.0")
	markdown := RenderMarkdown(card, tables)
	if err := WriteArtifacts(dir, "1.3.0", "testdata", recorded, card, tables, markdown); err != nil {
		t.Fatal(err)
	}
	if errs := Verify(dir, "other-commit", true); len(errs) == 0 {
		t.Fatal("expected commit mismatch")
	}

	recorded["missing_datasets"] = []any{"phase-1-retail-catalog"}
	scorecard, _ := Build(recorded, "1.3.0")
	if asBool(scorecard["complete"]) {
		t.Fatal("missing dataset should mark incomplete")
	}
	recorded["missing_datasets"] = []any{}
	gate := recorded["fdr_gate"].(map[string]any)
	gate["passed"] = false
	scorecard, _ = Build(recorded, "1.3.0")
	if asBool(nestedMap(scorecard["gates"])["fdr_passed"]) {
		t.Fatal("failed gate should be recorded")
	}

	leak := t.TempDir()
	_ = os.WriteFile(filepath.Join(leak, "SCORECARD.md"), []byte("OPENROUTER_API_KEY=sk-secretvalue\npath /home/ubuntu/x\nlabels/ground_truth.json\n"), 0o644)
	found := ScanPublication(leak)
	if len(found) < 3 {
		t.Fatalf("redaction scan %#v", found)
	}
}

func TestScorecardReportsWorstOfNAndEvaluatorHash(t *testing.T) {
	recorded := map[string]any{
		"datasets": []any{map[string]any{"dataset_id": "retail", "domain_id": "retail", "split": "holdout", "mode": "offline", "metric": "mae", "agent_factory": 0.4, "best_baseline": 0.5, "higher_is_better": false}},
		"replication": map[string]any{
			"n":       3,
			"metrics": []any{map[string]any{"dataset_id": "retail", "metric": "mae", "n": 3, "mean": 0.4, "worst": 0.45}},
		},
		"evaluator_hash": "abc123",
	}
	card, _ := Build(recorded, "1.4.0")
	if card["evaluator_hash"] != "abc123" {
		t.Fatalf("hash %#v", card["evaluator_hash"])
	}
	rep := nestedMap(card["replication"])
	if rep["n"] != 3 && fmtInt(rep["n"]) != 3 {
		t.Fatalf("replication %#v", rep)
	}
	_, markdown := WriteGolden(recorded, "1.4.0")
	if !strings.Contains(markdown, "Worst") || !strings.Contains(markdown, "Evaluator hash") || !strings.Contains(markdown, "0.450000") {
		t.Fatalf("markdown %s", markdown)
	}
}

func fmtInt(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case float64:
		return int(n)
	default:
		return 0
	}
}
