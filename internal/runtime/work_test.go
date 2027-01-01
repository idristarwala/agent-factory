package runtime

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func TestFailWorkBackoffAndDeadLetter(t *testing.T) {
	h := newFakeHost()
	h.work["work-1"] = map[string]any{"attempts": 2.0}
	r := New(h)
	if err := r.FailWork("work-1", "fence"); err != nil {
		t.Fatal(err)
	}
	h.work["work-dead"] = map[string]any{"attempts": 8.0}
	if err := r.FailWork("work-dead", "fence"); err != nil {
		t.Fatal(err)
	}
}

func TestAdvanceCaseObservesProposesAndChecks(t *testing.T) {
	h := newFakeHost()
	h.domains["d1"] = model.Domain{ID: "d1", MaxAttempts: 3}
	h.cases["case-1"] = model.Case{ID: "case-1", DomainID: "d1", Condition: model.CaseInProgress}
	h.propose = model.Proposal{ID: "prop-1"}
	r := New(h)
	got, err := r.AdvanceCase("case-1")
	if err != nil {
		t.Fatal(err)
	}
	if got.SnapshotID != "snap-1" || got.ProposalID != "prop-1" {
		t.Fatalf("advanced=%#v", got)
	}
}

func TestAdvanceCaseFencedRejectsStaleToken(t *testing.T) {
	h := newFakeHost()
	h.fenceOK = false
	h.domains["d1"] = model.Domain{ID: "d1", MaxAttempts: 3}
	h.cases["case-1"] = model.Case{ID: "case-1", DomainID: "d1", Condition: model.CaseInProgress}
	r := New(h)
	if _, err := r.AdvanceCaseFenced("case-1", "work-1", "stale"); err == nil {
		t.Fatal("stale fence should refuse")
	}
}

func TestRecoverMarksUnprovenSentActionsUnknown(t *testing.T) {
	h := newFakeHost()
	h.actions = []model.Action{{ID: "act-1", CaseID: "case-1", State: model.ActionSent}}
	r := New(h)
	if err := r.Recover(); err != nil {
		t.Fatal(err)
	}
	if len(h.saved) < 2 {
		t.Fatalf("saved=%v", h.saved)
	}
}

func TestRecoverLeavesLiveLeasedSentActions(t *testing.T) {
	h := newFakeHost()
	h.actions = []model.Action{{ID: "act-1", CaseID: "case-live", State: model.ActionSent}}
	h.live["case-live"] = true
	r := New(h)
	if err := r.Recover(); err != nil {
		t.Fatal(err)
	}
	if len(h.saved) != 0 {
		t.Fatalf("live lease should not rewrite action: %v", h.saved)
	}
}
