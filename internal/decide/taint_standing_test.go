package decide_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

func taintStandingBackends(t *testing.T) []string {
	t.Helper()
	out := []string{filepath.Join(t.TempDir(), "taint-standing.db")}
	if dsn := os.Getenv("DATABASE_URL"); dsn != "" {
		out = append(out, dsn)
	}
	return out
}

func openTaintStanding(t *testing.T, dsn string) *engine.Factory {
	t.Helper()
	f, err := engine.Open(dsn, offline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func defineTaintApproval(t *testing.T, f *engine.Factory) model.Domain {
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

func proposeCheckedParcel(t *testing.T, f *engine.Factory, domainID, item string) (model.Case, model.Proposal) {
	t.Helper()
	c, err := f.Admit(domainID, item, nil, "")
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
	return got, prop
}

func TestStandingPermissionCannotDecideTaintedRequireApproval(t *testing.T) {
	for _, dsn := range taintStandingBackends(t) {
		f := openTaintStanding(t, dsn)
		d := defineTaintApproval(t, f)
		attach(f, d.ID)
		perm, err := f.GrantStanding("owner-1", d.ID, "parcel", "decide", 1, 99, 0, "", 1)
		if err != nil {
			t.Fatal(err)
		}
		got, prop := proposeCheckedParcel(t, f, d.ID, "parcel-1")
		if !got.Tainted {
			t.Fatalf("%s memory evidence should taint the run", dsn)
		}
		if _, err := f.Decide(prop.ID, "", "accept", "", perm.ID); err == nil {
			t.Fatalf("%s standing permission decided a tainted case that requires approval", dsn)
		}
	}
}

func TestStandingPermissionCannotDecideFailedChecks(t *testing.T) {
	for _, dsn := range taintStandingBackends(t) {
		f := openTaintStanding(t, dsn)
		d := define(t, f)
		attach(f, d.ID)
		perm, err := f.GrantStanding("owner-1", d.ID, "parcel", "decide", 1, 99, 0, "", 1)
		if err != nil {
			t.Fatal(err)
		}
		_, prop := proposeCheckedParcel(t, f, d.ID, "parcel-1")
		found, err := f.Store.Find("check", "proposal_id", prop.ID)
		if err != nil || len(found) == 0 {
			t.Fatalf("%s checks missing: %v", dsn, err)
		}
		for _, raw := range found {
			check, err := store.Decode[model.CheckResult](raw)
			if err != nil {
				t.Fatal(err)
			}
			check.Finding = model.CheckFailed
			check.Detail = "forced failure"
			if err := f.Store.Put("check", check.ID, check); err != nil {
				t.Fatal(err)
			}
		}
		stored, err := store.GetTyped[model.Proposal](f.Store, "proposal", prop.ID)
		if err != nil {
			t.Fatal(err)
		}
		for i := range stored.CheckResults {
			stored.CheckResults[i].Finding = model.CheckFailed
			stored.CheckResults[i].Detail = "forced failure"
		}
		if err := f.Store.Put("proposal", stored.ID, stored); err != nil {
			t.Fatal(err)
		}
		if _, err := f.Decide(prop.ID, "", "accept", "", perm.ID); err == nil {
			t.Fatalf("%s standing permission decided a proposal whose checks failed", dsn)
		}
	}
}

func TestStandingPermissionCanDecideAfterChecksRerun(t *testing.T) {
	for _, dsn := range taintStandingBackends(t) {
		f := openTaintStanding(t, dsn)
		d := define(t, f)
		attach(f, d.ID)
		perm, err := f.GrantStanding("owner-1", d.ID, "parcel", "decide", 1, 99, 0, "", 1)
		if err != nil {
			t.Fatal(err)
		}
		c, err := f.Admit(d.ID, "parcel-1", nil, "")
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
		if _, err := f.Check(prop.ID, map[string]bool{"citations": true}); err != nil {
			t.Fatal(err)
		}
		if _, err := f.Decide(prop.ID, "", "accept", "", perm.ID); err == nil {
			t.Fatalf("%s standing permission decided while a required check was skipped", dsn)
		}
		if _, err := f.Check(prop.ID, nil); err != nil {
			t.Fatal(err)
		}
		dec, err := f.Decide(prop.ID, "", "accept", "", perm.ID)
		if err != nil {
			t.Fatalf("%s standing permission could not decide after checks passed on a rerun: %v", dsn, err)
		}
		if dec.ActorKind != "standing_permission" || dec.Verdict != "accept" {
			t.Fatalf("%s decision=%#v", dsn, dec)
		}
	}
}

func TestStandingPermissionCannotDecideMissingRequiredCheck(t *testing.T) {
	for _, dsn := range taintStandingBackends(t) {
		f := openTaintStanding(t, dsn)
		d := define(t, f)
		attach(f, d.ID)
		perm, err := f.GrantStanding("owner-1", d.ID, "parcel", "decide", 1, 99, 0, "", 1)
		if err != nil {
			t.Fatal(err)
		}
		_, prop := proposeCheckedParcel(t, f, d.ID, "parcel-1")
		stored, err := store.GetTyped[model.Proposal](f.Store, "proposal", prop.ID)
		if err != nil {
			t.Fatal(err)
		}
		kept := make([]model.CheckResult, 0, len(stored.CheckResults))
		for _, check := range stored.CheckResults {
			if check.CheckName != "citations" {
				kept = append(kept, check)
			}
		}
		stored.CheckResults = kept
		if err := f.Store.Put("proposal", stored.ID, stored); err != nil {
			t.Fatal(err)
		}
		if _, err := f.Decide(prop.ID, "", "accept", "", perm.ID); err == nil {
			t.Fatalf("%s standing permission decided a proposal missing a required check", dsn)
		}
	}
}

func TestHumanApprovalStillDecidesTaintedCase(t *testing.T) {
	for _, dsn := range taintStandingBackends(t) {
		f := openTaintStanding(t, dsn)
		d := defineTaintApproval(t, f)
		attach(f, d.ID)
		got, prop := proposeCheckedParcel(t, f, d.ID, "parcel-1")
		if !got.Tainted {
			t.Fatalf("%s memory evidence should taint the run", dsn)
		}
		dec, err := f.Decide(prop.ID, owner().ID, "accept", "human reviewed taint", "")
		if err != nil {
			t.Fatalf("%s human approval of a tainted case failed: %v", dsn, err)
		}
		if dec.ActorKind != "person" || dec.Verdict != "accept" {
			t.Fatalf("%s human decision=%#v", dsn, dec)
		}
	}
}
