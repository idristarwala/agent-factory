package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/discovery"
)

func integrityRepoRoot(t *testing.T) string {
	t.Helper()
	wd, _ := os.Getwd()
	for i := 0; i < 6; i++ {
		if _, err := os.Stat(filepath.Join(wd, "go.mod")); err == nil {
			return wd
		}
		wd = filepath.Dir(wd)
	}
	t.Fatal("repo root")
	return ""
}

func TestEngineHasNoBenchmarkOracles(t *testing.T) {
	root := filepath.Join("..", "..", "internal", "engine")
	if _, err := os.Stat(root); err != nil {
		root = "."
	}
	banned := []string{"detectPhase13", "DetectPhase13", "oraclePreds", "improving-metric", `scenario == "regime"`}
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		text := string(raw)
		for _, token := range banned {
			if strings.Contains(text, token) {
				t.Errorf("%s still contains %s", path, token)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestConfirmDiscoveryRejectsEmptyHoldout(t *testing.T) {
	f := openProveIt(t)
	discovery, _ := plantedPhase13Records()
	if _, err := f.ConfirmDiscovery("fixture-domain", discovery, nil); err == nil {
		t.Fatal("empty holdout must fail closed")
	}
}

func TestHoldoutConsistentRejectsSignReversedHoldout(t *testing.T) {
	mean, rest := 10.0, 6.0
	cand := discovery.Candidate{
		Slice:       discovery.Slice{Dimensions: map[string]any{"store_id": "S1"}},
		Scope:       discovery.SliceScope(map[string]any{"store_id": "S1"}),
		EffectSize:  4,
		MeasureMean: &mean,
		RestMean:    &rest,
		Support:     8,
		PValue:      0.001,
	}
	holdout := []discovery.Record{}
	for i := 0; i < 8; i++ {
		holdout = append(holdout, discovery.Record{ID: "h" + string(rune('a'+i)), Fields: map[string]any{"store_id": "S1", "delay_days": 2.0}})
		holdout = append(holdout, discovery.Record{ID: "r" + string(rune('a'+i)), Fields: map[string]any{"store_id": "S2", "delay_days": 10.0}})
	}
	if holdoutConsistent(cand, "delay_days", holdout) {
		t.Fatal("sign-reversed holdout must not confirm the discovery effect")
	}
}

func TestReleaseHoldoutRejectsEmptyResults(t *testing.T) {
	f := openProveIt(t)
	freeze, err := f.FreezeRelease("v1.3.0", map[string]any{"prompts": "v1"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := f.EvaluateReleaseHoldout("v1.3.0", freeze.ConfigHash, map[string]any{}, nil, 99)
	if err != nil {
		t.Fatal(err)
	}
	if got["passed"] == true {
		t.Fatalf("empty holdout map must fail closed: %#v", got)
	}
}

func TestGeneralityDoesNotReadOraclePredictions(t *testing.T) {
	raw, err := os.ReadFile("generality.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if strings.Contains(text, "oracle_predictions") || strings.Contains(text, "oraclePreds") || strings.Contains(text, "ground_truth.json") {
		t.Fatal("RunGeneralityEval must not read oracle or ground-truth labels")
	}
}

func TestChallengeEvalRecordsMetrics(t *testing.T) {
	root := integrityRepoRoot(t)
	f := openProveIt(t)
	rec, err := f.IntakeChallengePack("owner-1", filepath.Join(root, "benchmarks/challenges/example-late-delivery"), false)
	if err != nil {
		t.Fatal(err)
	}
	evaled, err := f.EvaluateChallengePack(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if evaled.Status != "evaluated" {
		t.Fatalf("status %s", evaled.Status)
	}
	if !strings.Contains(strings.ToLower(evaled.EvalSummary), "exact") && !strings.Contains(evaled.EvalSummary, "score") {
		t.Fatalf("challenge evaluation did not record measured metrics: %q", evaled.EvalSummary)
	}
}
