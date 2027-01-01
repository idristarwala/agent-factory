package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func openReplicationFactory(t *testing.T) *Factory {
	t.Helper()
	f, err := Open(filepath.Join(t.TempDir(), "repl.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func defineReplicationDomain(t *testing.T, f *Factory, n int, limit float64) model.Domain {
	t.Helper()
	d, _, err := f.Define(DefineInput{
		Goal: "Decide a synthetic record", Examples: []map[string]any{{"id": "item-1"}},
		Authorities:    map[string][]string{"owner": {"decide", "act", "policy"}},
		People:         []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "decide", "policy"}}},
		AllowedAnswers: []string{"yes", "no"}, AllowedActions: []string{"mark"},
		CaseDefinition: "item", Risk: "low", SpendingLimit: limit, HMax: 0.05,
		ExpertTimeLimit: 20, CannotAnswerScore: 0, PersonMustDecideScore: 1,
		RandomReviewRate: Float64Ptr(-1),
		Replication:      model.ReplicationPolicy{N: n, Threshold: 1, CostUSD: 0.01},
	})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestReplicationTwoOfThreeRejectedThreeOfThreePromoted(t *testing.T) {
	f := openReplicationFactory(t)
	d := defineReplicationDomain(t, f, 3, 50)
	f.ReplicationScorer = func(req ReplicationRequest) model.ReplicationRun {
		passed := req.Index < 2
		score := 0.0
		if passed {
			score = 1
		}
		return model.ReplicationRun{Score: score, Passed: passed, DoneOK: true}
	}
	gate, err := f.RunReplicationGate(d.ID, "pattern", "cand-2", 1, true)
	if err != nil {
		t.Fatal(err)
	}
	if gate.Passed || gate.N != 3 || len(gate.Runs) != 3 {
		t.Fatalf("2 of 3 must fail %#v", gate)
	}
	stored, err := f.ListReplicationGates("pattern", "cand-2")
	if err != nil || len(stored) != 1 || stored[0].Reason == "" {
		t.Fatalf("stored %#v %v", stored, err)
	}

	f.ReplicationScorer = func(req ReplicationRequest) model.ReplicationRun {
		return model.ReplicationRun{Score: 1, Passed: true, DoneOK: true}
	}
	gate, err = f.RunReplicationGate(d.ID, "pattern", "cand-3", 1, true)
	if err != nil || !gate.Passed || gate.Worst != 1 || gate.Mean != 1 {
		t.Fatalf("3 of 3 %#v %v", gate, err)
	}
}

func TestReplicationConfigurableNAndBudget(t *testing.T) {
	f := openReplicationFactory(t)
	d := defineReplicationDomain(t, f, 2, 50)
	f.ReplicationScorer = func(req ReplicationRequest) model.ReplicationRun {
		return model.ReplicationRun{Score: 1, Passed: true, DoneOK: true}
	}
	gate, err := f.RunReplicationGate(d.ID, "lesson", "les-n", 1, true)
	if err != nil || gate.N != 2 || !gate.Passed {
		t.Fatalf("n=2 %#v %v", gate, err)
	}
	f.ReplicationScorer = nil

	tight := defineReplicationDomain(t, f, 3, 0.015)
	exhausted, err := f.RunReplicationGate(tight.ID, "finding", "fnd-1", 1, true)
	if err != nil {
		t.Fatal(err)
	}
	if exhausted.Passed || !exhausted.BudgetExhausted {
		t.Fatalf("budget %#v", exhausted)
	}
	if _, err := f.RequireReplication(tight.ID, "finding", "fnd-2", 1, true); err == nil {
		t.Fatal("budget exhaustion must refuse promotion")
	}

	// A domain from before limits were checked may hold zero. That is not "no limit".
	tight.SpendingLimit = 0
	if err := f.save("domain", tight.ID, tight); err != nil {
		t.Fatal(err)
	}
	if gate, err := f.RunReplicationGate(tight.ID, "finding", "fnd-3", 1, true); err != nil || gate.Passed || !gate.BudgetExhausted || len(gate.Runs) != 0 {
		t.Fatalf("zero limit %#v %v", gate, err)
	}
}

func TestEvaluatorLockTamperAndWriteRefusal(t *testing.T) {
	f := openReplicationFactory(t)
	dir := t.TempDir()
	score := filepath.Join(dir, "scoring.json")
	check := filepath.Join(dir, "checks", "done.yaml")
	if err := os.MkdirAll(filepath.Dir(check), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(score, []byte("threshold: 0.9\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(check, []byte("id: acc\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	d, _, err := f.Define(DefineInput{
		Goal: "Decide a synthetic record", Examples: []map[string]any{{"id": "item-1"}},
		Authorities:    map[string][]string{"owner": {"decide", "act", "policy"}},
		People:         []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "decide", "policy"}}},
		AllowedAnswers: []string{"yes", "no"}, CaseDefinition: "item", Risk: "low",
		SpendingLimit: 50, HMax: 0.05, ExpertTimeLimit: 20, DomainDir: dir,
		RandomReviewRate: Float64Ptr(-1),
	})
	if err != nil {
		t.Fatal(err)
	}
	lock, err := f.LockEvaluator("eval", "run-1", d.ID, []string{score, check})
	if err != nil || lock.Hash == "" {
		t.Fatalf("lock %#v %v", lock, err)
	}
	if _, err := f.VerifyEvaluatorLock("eval", "run-1", d.ID, []string{score, check}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(score, []byte("threshold: 0.1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = f.VerifyEvaluatorLock("eval", "run-1", d.ID, []string{score, check})
	if err == nil || !strings.Contains(err.Error(), "evaluator_tampered") || !strings.Contains(err.Error(), "scoring.json") {
		t.Fatalf("tamper scoring %v", err)
	}

	if err := os.WriteFile(score, []byte("threshold: 0.9\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := f.LockEvaluator("eval", "run-2", d.ID, []string{score, check}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(check, []byte("id: changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = f.VerifyEvaluatorLock("eval", "run-2", d.ID, []string{score, check})
	if err == nil || !strings.Contains(err.Error(), "evaluator_tampered") {
		t.Fatalf("tamper check %v", err)
	}

	if err := f.refuseProtectedWrite(map[string]any{"path": "graders/score.py"}); err == nil {
		t.Fatal("grader write must be refused")
	}
	if err := f.refuseProtectedWrite(map[string]any{"path": "notes/todo.txt"}); err != nil {
		t.Fatal(err)
	}
}

func TestDefaultReplicationRescoresInsteadOfCopyingTheFirstVerdict(t *testing.T) {
	f := openReplicationFactory(t)
	d := defineReplicationDomain(t, f, 3, 50)
	gate, err := f.RunReplicationGate(d.ID, "pattern", "missing-pattern", 1, true)
	if err != nil {
		t.Fatal(err)
	}
	if gate.Passed {
		t.Fatalf("copying a passing verdict is not replication: %#v", gate)
	}
	if len(gate.Runs) == 0 || gate.Runs[0].Error == "" {
		t.Fatalf("expected a fresh re-score error, got %#v", gate.Runs)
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
	scorecard, _ := BuildProveItScorecard(recorded, "1.4.0")
	if scorecard["evaluator_hash"] != "abc123" {
		t.Fatalf("hash %#v", scorecard["evaluator_hash"])
	}
	rep := nestedMap(scorecard["replication"])
	if rep["n"] != 3 && fmtInt(rep["n"]) != 3 {
		t.Fatalf("replication %#v", rep)
	}
	_, markdown := WriteScorecardGolden(recorded, "1.4.0")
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
