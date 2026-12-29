package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/providers"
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
	csvOut, markdown := WriteScorecardGolden(recorded, "1.3.0")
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
	if FormatScorecardNumber(0.4) != "0.400000" || FormatScorecardNumber(1.2) != "1.200000" || FormatScorecardNumber(-0.3) != "-0.300000" {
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
	f, err := Open(filepath.Join(t.TempDir(), "scorecard.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	dir := t.TempDir()
	if _, err := f.GenerateProveItScorecard(recorded, "1.3.0", "testdata", dir); err != nil {
		t.Fatal(err)
	}
	if errs := VerifyProveItScorecard(dir, "other-commit", true); len(errs) == 0 {
		t.Fatal("expected commit mismatch")
	}

	recorded["missing_datasets"] = []any{"phase-1-retail-catalog"}
	scorecard, _ := BuildProveItScorecard(recorded, "1.3.0")
	if asBool(scorecard["complete"]) {
		t.Fatal("missing dataset should mark incomplete")
	}
	recorded["missing_datasets"] = []any{}
	gate := recorded["fdr_gate"].(map[string]any)
	gate["passed"] = false
	scorecard, _ = BuildProveItScorecard(recorded, "1.3.0")
	if asBool(nestedMap(scorecard["gates"])["fdr_passed"]) {
		t.Fatal("failed gate should be recorded")
	}

	leak := t.TempDir()
	_ = os.WriteFile(filepath.Join(leak, "SCORECARD.md"), []byte("OPENROUTER_API_KEY=sk-secretvalue\npath /home/ubuntu/x\nlabels/ground_truth.json\n"), 0o644)
	found := scanScorecardPublication(leak)
	if len(found) < 3 {
		t.Fatalf("redaction scan %#v", found)
	}
}
