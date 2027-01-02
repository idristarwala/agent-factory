package engine

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/decide"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func ptrDone(v float64) *float64 { return &v }

func openDoneFactory(t *testing.T) *Factory {
	t.Helper()
	f, err := Open(filepath.Join(t.TempDir(), "done.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func defineDoneDomain(t *testing.T, f *Factory, mode string, criteria *model.DoneCriteria) model.Domain {
	t.Helper()
	d, _, err := f.Define(DefineInput{
		Goal: "Decide a synthetic record", Examples: []map[string]any{{"id": "item-1"}},
		Authorities:    map[string][]string{"owner": {"decide", "act", "policy"}},
		People:         []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "decide", "policy"}}},
		AllowedAnswers: []string{"yes", "no"}, AllowedActions: []string{"mark"},
		CaseDefinition: "item", Risk: "low", SpendingLimit: 50, HMax: 0.05,
		ExpertTimeLimit: 20, CannotAnswerScore: 0, PersonMustDecideScore: 1,
		RandomReviewRate: Float64Ptr(-1), GovernanceMode: mode, MaxAttempts: 2,
		DoneCriteria: criteria,
	})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestDoneCriteriaRejectsInvalidContract(t *testing.T) {
	f := openDoneFactory(t)
	_, _, err := f.Define(DefineInput{
		Goal: "x", AllowedAnswers: []string{"yes"}, CaseDefinition: "item",
		Risk: "low", SpendingLimit: 10, HMax: 0.1, ExpertTimeLimit: 5,
		DoneCriteria: &model.DoneCriteria{},
	})
	if err == nil {
		t.Fatal("expected empty contract rejection")
	}
	d := defineDoneDomain(t, f, "", nil)
	_, err = f.AdmitCase(AdmitOptions{
		DomainID: d.ID, ItemID: "bad", AutoAdvance: doneBoolPtr(false),
		DoneCriteria: &model.DoneCriteria{Checks: []model.DoneCheck{{ID: "x", Kind: "unknown"}}},
	})
	if err == nil {
		t.Fatal("expected unknown kind rejection")
	}
}

func TestUncheckedCaseKeepsLegacyCompletion(t *testing.T) {
	f := openDoneFactory(t)
	d := defineDoneDomain(t, f, model.GovernanceHybrid, nil)
	c, err := f.AdmitCase(AdmitOptions{DomainID: d.ID, ItemID: "legacy", AutoAdvance: doneBoolPtr(false)})
	if err != nil {
		t.Fatal(err)
	}
	if !c.DoneUnchecked {
		t.Fatal("expected unchecked flag")
	}
	got, err := f.setCondition(c, model.CaseCompleted, "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Condition != model.CaseCompleted {
		t.Fatalf("unchecked case should complete, got %s", got.Condition)
	}
}

func TestEarlyCompletionClaimWaitsForChecks(t *testing.T) {
	for _, mode := range []string{model.GovernanceAutonomous, model.GovernanceHybrid, model.GovernanceHumanGoverned} {
		t.Run(mode, func(t *testing.T) {
			f := openDoneFactory(t)
			criteria := &model.DoneCriteria{Checks: []model.DoneCheck{{
				ID: "acc", Kind: model.DoneCheckMetric, Metric: "holdout_accuracy", Operator: ">=", Value: ptrDone(0.90),
			}}}
			d := defineDoneDomain(t, f, mode, criteria)
			c, err := f.AdmitCase(AdmitOptions{
				DomainID: d.ID, ItemID: "early-" + mode, AutoAdvance: doneBoolPtr(false),
				Input: map[string]any{"holdout_accuracy": 0.5},
			})
			if err != nil {
				t.Fatal(err)
			}
			claimed, err := f.setCondition(c, model.CaseCompleted, "agent claimed done")
			if err != nil {
				t.Fatal(err)
			}
			if claimed.Condition == model.CaseCompleted {
				t.Fatal("failing checks must not complete the run")
			}
			if claimed.Condition != model.CaseInProgress {
				t.Fatalf("expected retry, got %s", claimed.Condition)
			}
			evals, err := f.ListDoneEvaluations("case", c.ID)
			if err != nil || len(evals) == 0 || evals[0].Passed {
				t.Fatalf("expected failed evaluation %#v %v", evals, err)
			}
			if evals[0].Results[0].Expected == "" || evals[0].Results[0].Observed == "" {
				t.Fatalf("expected expected/observed values: %#v", evals[0].Results)
			}
			claimed.Input = map[string]any{"holdout_accuracy": 0.95}
			if err := f.Store.Put("case", claimed.ID, claimed); err != nil {
				t.Fatal(err)
			}
			doneCase, err := f.setCondition(claimed, model.CaseCompleted, "")
			if err != nil {
				t.Fatal(err)
			}
			if doneCase.Condition != model.CaseCompleted {
				t.Fatalf("passing checks should complete, got %s", doneCase.Condition)
			}
		})
	}
}

func TestDoneCriteriaEndsIncompleteAfterLimit(t *testing.T) {
	f := openDoneFactory(t)
	criteria := &model.DoneCriteria{Checks: []model.DoneCheck{{
		ID: "acc", Kind: model.DoneCheckMetric, Metric: "holdout_accuracy", Operator: ">=", Value: ptrDone(0.90),
	}}}
	d := defineDoneDomain(t, f, "", criteria)
	c, err := f.AdmitCase(AdmitOptions{
		DomainID: d.ID, ItemID: "limit", AutoAdvance: doneBoolPtr(false),
		Input: map[string]any{"holdout_accuracy": 0.1},
	})
	if err != nil {
		t.Fatal(err)
	}
	first, err := f.setCondition(c, model.CaseCompleted, "")
	if err != nil {
		t.Fatal(err)
	}
	second, err := f.setCondition(first, model.CaseCompleted, "")
	if err != nil {
		t.Fatal(err)
	}
	if second.Condition != model.CaseIncomplete {
		t.Fatalf("expected incomplete after limit, got %s", second.Condition)
	}
}

func TestDoneCriteriaArtifactAndMCP(t *testing.T) {
	f := openDoneFactory(t)
	t.Setenv(decide.ArtifactRootEnv, t.TempDir())
	packDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(packDir, "out.json"), []byte(`{"ok":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	d := defineDoneDomain(t, f, "", &model.DoneCriteria{Checks: []model.DoneCheck{
		{ID: "art", Kind: model.DoneCheckArtifact, Path: "out.json", Schema: "json"},
		{ID: "test", Kind: model.DoneCheckTest, Test: "always_pass"},
	}})
	d.DomainDir = packDir
	if err := f.Store.Put("domain", d.ID, d); err != nil {
		t.Fatal(err)
	}
	c, err := f.AdmitCase(AdmitOptions{DomainID: d.ID, ItemID: "art", AutoAdvance: doneBoolPtr(false)})
	if err != nil {
		t.Fatal(err)
	}
	// The domain folder is shared by every case and tenant, so a file there is
	// not this case's artifact.
	if eval, err := f.EvaluateCaseDone(c.ID); err != nil || eval.Passed {
		t.Fatalf("a file in the domain folder passed the check: %#v %v", eval, err)
	}
	dir := decide.ArtifactDir(f.Store.CurrentTenant(), "case", c.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "out.json"), []byte(`{"ok":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	eval, err := f.EvaluateCaseDone(c.ID)
	if err != nil || !eval.Passed {
		t.Fatalf("artifact checks %#v %v", eval, err)
	}
	listed, err := f.HandleOperatorMCP("owner-1", "tools/call", map[string]any{
		"name": "evaluate_done_criteria", "arguments": map[string]any{"case_id": c.ID},
	})
	if err != nil || listed == nil {
		t.Fatalf("mcp %#v %v", listed, err)
	}
}

func doneBoolPtr(v bool) *bool { return &v }
