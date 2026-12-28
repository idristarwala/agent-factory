package engine_test

import (
	"fmt"
	"os"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
)

func specialistDomain(t *testing.T, f *engine.Factory, policy model.SpecialistPolicy, specialists []model.SpecialistTemplate) model.Domain {
	t.Helper()
	d, _, err := f.Define(engine.DefineInput{
		Goal:           "Decide whether a synthetic parcel record is complete",
		Authorities:    map[string][]string{"owner": {"decide", "act", "policy"}, "clerk": {"decide", "act"}},
		People:         []model.Person{owner(), {ID: "clerk-1", Name: "Clerk", Authorities: []string{"clerk"}}},
		AllowedAnswers: []string{"complete", "incomplete", "cannot_answer"},
		AllowedActions: []string{"mark_complete"}, CaseDefinition: "parcel", Risk: "low",
		SpendingLimit: 50, HMax: 0.05, ExpertTimeLimit: 20,
		Sources:          []map[string]any{{"name": "weight"}, {"name": "destination"}},
		Checks:           []map[string]any{{"name": "format"}, {"name": "allowed"}, {"name": "citations"}},
		RandomReviewRate: engine.Float64Ptr(-1),
		TeamMode:         model.TeamSpecialists,
		Specialists:      specialists,
		SpecialistPolicy: policy,
		OfflineRules:     []map[string]any{{"when": "default", "answer": "complete"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	attach(f, d.ID)
	return d
}

func decideOne(t *testing.T, f *engine.Factory, domainID, item, answer string) model.Case {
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
	if _, err := f.Decide(prop.ID, owner().ID, "accept", "", ""); err != nil {
		t.Fatal(err)
	}
	if answer != "" && fmt.Sprint(prop.Answer) != answer {
		if _, err := f.RecordFeedback(owner().ID, "the confirmed answer is "+answer, map[string]any{"case_id": c.ID}, c.ID, prop.ID, answer); err != nil {
			t.Fatal(err)
		}
	}
	return c
}

func TestSpecialistTeamRequiresBaselineGate(t *testing.T) {
	f := openFactory(t)
	d := specialistDomain(t, f, model.SpecialistPolicy{}, []model.SpecialistTemplate{
		{ID: "reader", Role: "reader", Prompt: "read facts", OfflineAnswer: "incomplete"},
	})
	if d.TeamMode != model.TeamSingle {
		t.Fatalf("ungated specialists should stay single, got %s", d.TeamMode)
	}
	if _, err := f.PromoteSpecialists(d.ID, owner().ID, "", false); err == nil {
		t.Fatal("promotion without a passing gate should refuse")
	}
}

func TestBaselineGatePromotesWhenSpecialistsImprove(t *testing.T) {
	f := openFactory(t)
	gateOff := false
	_ = gateOff
	d := specialistDomain(t, f, model.SpecialistPolicy{MinHeldOutCases: 1, Synthesize: "majority"}, []model.SpecialistTemplate{
		{ID: "reader", Role: "reader", Prompt: "read facts", OfflineAnswer: "incomplete"},
		{ID: "judgelet", Role: "judgelet", Prompt: "score facts", OfflineAnswer: "incomplete"},
	})
	c := decideOne(t, f, d.ID, "parcel-1", "incomplete")
	gate, err := f.EvaluateBaselineGate(d.ID, owner().ID, []string{c.ID})
	if err != nil {
		t.Fatal(err)
	}
	if gate.Status != model.GatePassed {
		t.Fatalf("gate=%#v", gate)
	}
	if traces, err := f.ListSpecialistTraces(c.ID, d.ID); err != nil {
		t.Fatal(err)
	} else if len(traces) != 0 {
		t.Fatalf("baseline gate should not persist specialist traces on held-out cases: %#v", traces)
	}
	promoted, err := f.PromoteSpecialists(d.ID, owner().ID, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if promoted.TeamMode != model.TeamSpecialists {
		t.Fatalf("team=%s", promoted.TeamMode)
	}
	c2, err := f.Admit(d.ID, "parcel-team", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Observe(c2.ID, nil); err != nil {
		t.Fatal(err)
	}
	prop, err := f.Propose(c2.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if prop.TeamMode != model.TeamSpecialists || prop.SpecialistTraceID == "" {
		t.Fatalf("proposal=%#v", prop)
	}
	if fmtAnswer(prop.Answer) != "incomplete" {
		t.Fatalf("specialist answer=%v", prop.Answer)
	}
	traces, err := f.ListSpecialistTraces(c2.ID, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(traces) == 0 || traces[0].Spawned < 1 {
		t.Fatalf("traces=%#v", traces)
	}
}

func TestSpecialistCapsStopCleanly(t *testing.T) {
	f := openFactory(t)
	require := false
	d := specialistDomain(t, f, model.SpecialistPolicy{
		MaxSpecialists: 1, MaxTotalTokens: 8, MaxCostUSD: 0.0008, MaxTurnsPerSpecialist: 1, MaxWallTimeSeconds: 30,
		RequireBaselineGate: &require, Synthesize: "majority",
	}, []model.SpecialistTemplate{
		{ID: "one", Role: "one", OfflineAnswer: "complete"},
		{ID: "two", Role: "two", OfflineAnswer: "incomplete"},
		{ID: "three", Role: "three", OfflineAnswer: "incomplete"},
	})
	if d.TeamMode != model.TeamSpecialists {
		t.Fatalf("gate disabled should enable specialists, got %s", d.TeamMode)
	}
	c, err := f.Admit(d.ID, "parcel-cap", nil, "")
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
	traces, err := f.ListSpecialistTraces(c.ID, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(traces) == 0 {
		t.Fatal("missing specialist trace")
	}
	if traces[0].Spawned != 1 {
		t.Fatalf("cap should still run the allowed specialists, spawned=%d traces=%#v", traces[0].Spawned, traces[0])
	}
	if traces[0].DegradedToSingle {
		t.Fatalf("allowed specialist should answer without degrading: %#v", traces[0])
	}
	if !traces[0].BudgetExhausted {
		t.Fatalf("expected budget exhaustion: %#v", traces[0])
	}
	if prop.Answer == nil {
		t.Fatal("proposal should still complete after a cap")
	}
}

func TestOwnerCanOverrideBaselineGate(t *testing.T) {
	f := openFactory(t)
	d := specialistDomain(t, f, model.SpecialistPolicy{}, nil)
	if _, err := f.PromoteSpecialists(d.ID, "clerk-1", "need specialists", true); err == nil {
		t.Fatal("clerk override should refuse")
	}
	promoted, err := f.PromoteSpecialists(d.ID, owner().ID, "owner accepts the extra cost", true)
	if err != nil {
		t.Fatal(err)
	}
	if promoted.TeamMode != model.TeamSpecialists || promoted.BaselineGate == nil || promoted.BaselineGate.Status != model.GateOverridden {
		t.Fatalf("override=%#v", promoted)
	}
}

func TestPostgresSpecialistGateAndCaps(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	f, err := engine.Open(dsn, offline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	require := false
	d := specialistDomain(t, f, model.SpecialistPolicy{MaxSpecialists: 1, RequireBaselineGate: &require, Synthesize: "majority"}, []model.SpecialistTemplate{
		{ID: "one", Role: "one", OfflineAnswer: "complete"},
		{ID: "two", Role: "two", OfflineAnswer: "incomplete"},
	})
	c, err := f.Admit(d.ID, "parcel-pg-spec-"+d.ID, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Observe(c.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Propose(c.ID, ""); err != nil {
		t.Fatal(err)
	}
	traces, err := f.ListSpecialistTraces(c.ID, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(traces) == 0 || traces[0].Spawned != 1 {
		t.Fatalf("postgres traces=%#v", traces)
	}
}

func fmtAnswer(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}
