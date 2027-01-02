package lessons

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

func TestOutcomeTruthCoversTheWholeAnswer(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "truth.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	h := newFakeHost(st)
	s := New(h)
	now := h.clock.NowISO()
	d := model.Domain{ID: "demand", GovernanceMode: model.GovernanceAutonomous, AnswerFields: []model.AnswerField{{Name: "units", Type: "number"}, {Name: "late", Type: "boolean"}}}
	h.domains[d.ID] = d
	c := model.Case{ID: "cse_1", DomainID: d.ID, CreatedAt: now}
	put := func(kind, id string, value any) {
		t.Helper()
		if err := h.Save(kind, id, value); err != nil {
			t.Fatal(err)
		}
	}
	outcome := func(id, field string, actual any) model.LiveOutcome {
		return model.LiveOutcome{ID: id, DomainID: d.ID, CaseID: c.ID, TargetField: field, Actual: actual, Source: "ledger", Method: model.OutcomeObserved, ObservedAt: now, AvailableAt: now, WindowEnd: now}
	}
	units := outcome("out_1", "units", "12")
	put("live_outcome", units.ID, units)
	if got, _, ok := s.OutcomeTruth(c, AssessOptions{}); ok {
		t.Fatalf("half an answer is not the truth: %v", got)
	}

	// The other half comes from a backtest, which has to exist and hold the case.
	late := outcome("out_2", "late", true)
	late.Method, late.VerificationIDs = model.OutcomeBacktest, []string{"pit_1"}
	put("live_outcome", late.ID, late)
	report := model.PointInTimeBacktest{ID: "pit_1", DomainID: d.ID, HistoricalCutoffEnforced: true, CaseScores: []map[string]any{{"case_id": "cse_other"}}}
	put("point_in_time_backtest", report.ID, report)
	if _, _, ok := s.OutcomeTruth(c, AssessOptions{}); ok {
		t.Fatal("a backtest without this case proved it")
	}
	report.CaseScores = append(report.CaseScores, map[string]any{"case_id": c.ID})
	put("point_in_time_backtest", report.ID, report)
	got, from, ok := s.OutcomeTruth(c, AssessOptions{})
	if !ok || !reflect.DeepEqual(got, map[string]any{"units": 12.0, "late": true}) || len(from) != 2 || from[1].VerificationIDs[0] != "pit_1" {
		t.Fatalf("got %v from %+v, %v", got, from, ok)
	}

	// Cases kept for the final score, and outcomes that disagree, teach nothing.
	h.finalIDs[c.ID] = true
	if _, _, ok := s.OutcomeTruth(c, AssessOptions{}); ok {
		t.Fatal("a final case was used for learning")
	}
	delete(h.finalIDs, c.ID)
	other := outcome("out_3", "units", 30)
	put("live_outcome", other.ID, other)
	if got, _, ok := s.OutcomeTruth(c, AssessOptions{}); ok {
		t.Fatalf("one of two different outcomes was picked: %v", got)
	}
}

func TestAPersonsDecisionOutranksAnOutcome(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "truth.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	h := newFakeHost(st)
	s := New(h)
	now := h.clock.NowISO()
	h.domains["d"] = model.Domain{ID: "d", GovernanceMode: model.GovernanceAutonomous}
	c := model.Case{ID: "cse_1", DomainID: "d", DecisionID: "dec_1", CreatedAt: now}
	out := model.LiveOutcome{ID: "out_1", DomainID: "d", CaseID: c.ID, Actual: "late", Source: "ledger", Method: model.OutcomeObserved, ObservedAt: now, AvailableAt: now, WindowEnd: now}
	if err := h.Save("live_outcome", out.ID, out); err != nil {
		t.Fatal(err)
	}
	for kind, want := range map[string]string{"person": "on time", "standing_permission": "late"} {
		dec := model.Decision{ID: "dec_1", CaseID: c.ID, ActorKind: kind, Verdict: "accept", ConfirmedAnswer: "on time"}
		if err := h.Save("decision", dec.ID, dec); err != nil {
			t.Fatal(err)
		}
		if got, ok := s.GroundTruth(c, AssessOptions{}); !ok || got != want {
			t.Fatalf("decided by %s: %v, want %s", kind, got, want)
		}
	}
}

func TestOnlyAVerifiedReadoutProvesAnExperiment(t *testing.T) {
	s, h := openLessons(t)
	now := h.clock.NowISO()
	out := model.LiveOutcome{ID: "out_1", DomainID: "orders", FindingID: "fnd_1", Actual: 3.0, Source: "experiment", Method: model.OutcomeExperiment, ObservedAt: now, AvailableAt: now, WindowEnd: now, VerificationIDs: []string{"rdt_1"}}
	for _, readout := range []struct {
		domain, finding string
		verified, want  bool
	}{{"orders", "fnd_1", true, true}, {"orders", "fnd_1", false, false}, {"other", "fnd_1", true, false}, {"orders", "fnd_2", true, false}} {
		if err := h.Save("experiment_readout", "rdt_1", map[string]any{"id": "rdt_1", "domain_id": readout.domain, "finding_id": readout.finding, "verified": readout.verified}); err != nil {
			t.Fatal(err)
		}
		if got := s.verifiedOutcome(out); got != readout.want {
			t.Errorf("%+v: verified %v", readout, got)
		}
	}
}
