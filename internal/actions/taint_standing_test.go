package actions_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
	"github.com/idristarwala/agent-factory/internal/target"
)

func taintExecuteBackends(t *testing.T) []string {
	t.Helper()
	out := []string{filepath.Join(t.TempDir(), "taint-execute.db")}
	if dsn := os.Getenv("DATABASE_URL"); dsn != "" {
		out = append(out, dsn)
	}
	return out
}

func openTaintExecute(t *testing.T, dsn string) *engine.Factory {
	t.Helper()
	f, err := engine.Open(dsn, offline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func defineTaintApprovalExecute(t *testing.T, f *engine.Factory) model.Domain {
	t.Helper()
	d, _, err := f.Define(engine.DefineInput{
		Goal:           "Decide whether a synthetic parcel record is complete",
		Examples:       []map[string]any{{"id": "parcel-1"}},
		Authorities:    map[string][]string{"clerk": {"decide", "act"}, "owner": {"decide", "act", "policy"}},
		People:         []model.Person{owner()},
		AllowedAnswers: []string{"complete", "incomplete", "cannot_answer"},
		AllowedActions: []string{"mark_complete"},
		CaseDefinition: "parcel", Risk: "low", SpendingLimit: 50, HMax: 0.05,
		ExpertTimeLimit: 20, CannotAnswerScore: 0, PersonMustDecideScore: 1,
		Sources:          []map[string]any{{"name": "weight"}, {"name": "destination"}},
		Checks:           []map[string]any{{"name": "format"}, {"name": "allowed"}, {"name": "citations"}},
		RandomReviewRate: engine.Float64Ptr(-1),
		TaintPolicy:      model.TaintPolicy{RequireApproval: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func checkedTaintedParcel(t *testing.T, f *engine.Factory, domainID string) (model.Case, model.Proposal) {
	t.Helper()
	attach(f, domainID)
	c, err := f.Admit(domainID, "parcel-1", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Observe(c.ID, nil); err != nil {
		t.Fatal(err)
	}
	prop, err := f.Propose(c.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Check(prop.ID, nil); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetTyped[model.Case](f.Store, "case", c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Tainted {
		t.Fatal("memory evidence should taint the run")
	}
	return got, prop
}

func TestStandingPermissionCannotExecuteTaintedRequireApproval(t *testing.T) {
	for _, dsn := range taintExecuteBackends(t) {
		f := openTaintExecute(t, dsn)
		d := defineTaintApprovalExecute(t, f)
		got, prop := checkedTaintedParcel(t, f, d.ID)
		perm, err := f.GrantStanding("owner-1", d.ID, "parcel", "act", 1, 99, 0, "", 1)
		if err != nil {
			t.Fatal(err)
		}
		dec := model.Decision{
			ID: "dec-standing-" + d.ID, ProposalID: prop.ID, CaseID: got.ID,
			ActorID: perm.ID, ActorKind: "standing_permission", StandingPermissionID: perm.ID,
			Verdict: "accept", ConfirmedAnswer: prop.Answer, DecidedAt: "2026-01-01T00:00:00Z",
		}
		if err := f.Store.Put("decision", dec.ID, dec); err != nil {
			t.Fatal(err)
		}
		got.DecisionID = dec.ID
		got.Condition = model.CaseCompleted
		if err := f.Store.Put("case", got.ID, got); err != nil {
			t.Fatal(err)
		}
		fake := target.NewFake()
		fake.State = map[string]any{"weight": 2}
		f.RegisterTarget("fake", fake)
		action, preview, err := f.Preview(got.ID, "fake", map[string]any{"mark": "complete"}, map[string]any{"weight": 2}, model.RestoredExactly, nil, "")
		if err != nil {
			t.Fatalf("%s preview: %v", dsn, err)
		}
		if _, err := f.Authorize(preview.ID, owner().ID, 1, perm.ID, ""); err != nil {
			t.Fatalf("%s authorize: %v", dsn, err)
		}
		if _, err := f.Execute(action.ID, nil); err == nil {
			t.Fatalf("%s standing permission executed a tainted case that requires human approval", dsn)
		}
		if fake.EffectCount() != 0 {
			t.Fatalf("%s standing execute still sent the action", dsn)
		}
	}
}

func TestHumanApprovalStillExecutesTaintedCase(t *testing.T) {
	for _, dsn := range taintExecuteBackends(t) {
		f := openTaintExecute(t, dsn)
		d := defineTaintApprovalExecute(t, f)
		got, prop := checkedTaintedParcel(t, f, d.ID)
		if _, err := f.Decide(prop.ID, owner().ID, "accept", "human reviewed taint", ""); err != nil {
			t.Fatalf("%s human decide: %v", dsn, err)
		}
		fake := target.NewFake()
		fake.State = map[string]any{"weight": 2}
		f.RegisterTarget("fake", fake)
		action, preview, err := f.Preview(got.ID, "fake", map[string]any{"mark": "complete"}, map[string]any{"weight": 2}, model.RestoredExactly, nil, "")
		if err != nil {
			t.Fatalf("%s preview: %v", dsn, err)
		}
		if _, err := f.Authorize(preview.ID, owner().ID, 1, "", ""); err != nil {
			t.Fatalf("%s authorize: %v", dsn, err)
		}
		receipt, err := f.Execute(action.ID, nil)
		if err != nil {
			t.Fatalf("%s human execute of a tainted case failed: %v", dsn, err)
		}
		if receipt.Outcome != model.ReceiptConfirmed {
			t.Fatalf("%s receipt=%#v", dsn, receipt)
		}
	}
}
