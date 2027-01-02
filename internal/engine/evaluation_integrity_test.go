package engine

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/publicbench"
)

func TestVerifyEvaluatorLockNeedsALock(t *testing.T) {
	f := openProveIt(t)
	_, err := f.VerifyEvaluatorLock("eval", "never-locked", "", nil)
	if err == nil || !strings.Contains(err.Error(), "evaluator_lock_missing") {
		t.Fatalf("got %v", err)
	}
	locks, err := f.ListEvaluatorLocks("eval")
	if err != nil || len(locks) != 0 {
		t.Fatalf("verifying created a lock: %#v %v", locks, err)
	}
}

func TestReleaseHoldoutNeedsAConfigHash(t *testing.T) {
	f := openProveIt(t)
	if _, err := f.FreezeRelease("v9", map[string]any{"prompt": "a"}); err != nil {
		t.Fatal(err)
	}
	domains := map[string]any{}
	for _, d := range ProveItCatalog() {
		domains[d.ID] = map[string]any{}
	}
	got, err := f.EvaluateReleaseHoldout("v9", "", map[string]any{"domains": domains}, nil, 99)
	if err != nil {
		t.Fatal(err)
	}
	if got["passed"] != false || !strings.Contains(got["reason"].(string), "config_hash is required") {
		t.Fatalf("got %#v", got)
	}
}

func TestPatternRawPDoesNotInventSignificance(t *testing.T) {
	for _, cand := range []detectedPattern{{Support: 20}, {Support: 20, Effect: 3}, {Support: 20, Effect: 3, PValue: 1.5}} {
		if p := patternRawP(cand); p != 1 {
			t.Errorf("%#v got p=%v, want 1", cand, p)
		}
	}
	if p := patternRawP(detectedPattern{Support: 20, PValue: 0.03}); p != 0.03 {
		t.Errorf("tested p-value changed to %v", p)
	}
}

func TestScorecardDoesNotClaimReplication(t *testing.T) {
	f := openProveIt(t)
	got, err := f.GenerateProveItScorecard(map[string]any{
		"datasets": []any{map[string]any{"dataset_id": "retail", "metric": "mae", "agent_factory": 0.4}},
	}, "1.4.0", "abc", "")
	if err != nil {
		t.Fatal(err)
	}
	if rep := got["scorecard"].(map[string]any)["replication"]; rep != nil {
		t.Fatalf("replication without repeated runs: %#v", rep)
	}
}

func TestChallengePackCannotReachTheLiveFactory(t *testing.T) {
	f := openProveIt(t)
	pack := filepath.Join(t.TempDir(), "pack")
	if err := os.CopyFS(pack, os.DirFS(filepath.Join("..", "..", "benchmarks", "challenges", "example-late-delivery"))); err != nil {
		t.Fatal(err)
	}
	rec, err := f.IntakeChallengePack("owner-1", pack, false)
	if err != nil {
		t.Fatal(err)
	}
	got, err := f.EvaluateChallengePack(rec.ID)
	if err != nil || got.Status != "evaluated" {
		t.Fatalf("evaluate %#v %v", got, err)
	}
	stored, err := f.Store.Get("domain", "challenge-late-delivery")
	if err != nil || stored != nil || f.Domains["challenge-late-delivery"].ID != "" || f.Sources["challenge-late-delivery"] != nil {
		t.Fatalf("the pack changed the live factory: %#v %v", stored, err)
	}

	manifest := filepath.Join(pack, "domain.yaml")
	raw, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(t.TempDir(), "ran")
	raw = append(raw, "\nmcp:\n  - name: tool\n    command: touch\n    args: [\""+filepath.ToSlash(marker)+"\"]\n"...)
	if err := os.WriteFile(manifest, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := f.EvaluateChallengePack(rec.ID); err == nil {
		t.Fatal("a pack that starts a program must be refused")
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the pack ran a program")
	}
}

func TestOutputDirectoriesStayInsideTheAllowedRoot(t *testing.T) {
	f := openProveIt(t)
	root, outside := t.TempDir(), t.TempDir()
	submit := func(out, allowed string) error {
		_, err := f.PreparePublicSubmission("owner-1", PublicSubmissionInput{
			Benchmark: "tsb-ad", Dataset: "official", OutDir: out, OutputRoot: allowed, License: "Apache-2.0",
			TSBAD: []publicbench.Point{{SeriesID: "s", Timestamp: "1", Score: 0.2}},
		})
		return err
	}
	curve := func(out, allowed string) error {
		_, err := f.RunLearningCurveReplay(LearningCurveRequest{WorkDir: out, OutputRoot: allowed, StopAfter: 1})
		return err
	}
	for name, run := range map[string]func(string, string) error{"submission": submit, "learning curve": curve} {
		for _, path := range []string{outside, filepath.Join(outside, "new"), "../escape", filepath.Join(root, "..", "escape")} {
			var forbidden *errs.Forbidden
			if err := run(path, root); !errors.As(err, &forbidden) {
				t.Errorf("%s to %s: got %v", name, path, err)
			}
			if err := run(path, ""); err == nil {
				t.Errorf("%s to %s without a root was accepted", name, path)
			}
		}
		if err := run("inside/"+strings.ReplaceAll(name, " ", "-"), root); err != nil {
			t.Errorf("%s inside the root: %v", name, err)
		}
	}
	if left, _ := os.ReadDir(outside); len(left) != 0 {
		t.Fatalf("files were written outside the root: %v", left)
	}
}
