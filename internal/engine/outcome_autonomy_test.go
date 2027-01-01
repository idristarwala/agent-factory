package engine_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	internaltarget "github.com/idristarwala/agent-factory/internal/target"
)

func autonomyConfig() model.OutcomeAutonomyConfig {
	return model.OutcomeAutonomyConfig{
		Enabled: true, MinScoredOutcomes: 5, PromoteScore: 0.80, DemoteScore: 0.50,
		DriftWindow: 5, DriftDrop: 0.15, CanaryBlastRadius: 1, ExpandedBlastRadius: 4,
		CanaryCostUSD: 1, ExpandedCostUSD: 10, RollbackDegrade: 0.10, CalibrationMinSamples: 5,
		VerificationMinScore: 0.70, LoopBudgetUSD: 1, ActionCostUSD: 0.10,
	}
}

func defineAutonomyDomain(t *testing.T, f *engine.Factory, mode string) model.Domain {
	t.Helper()
	min := 0.0
	d, _, err := f.Define(engine.DefineInput{
		Goal: "Forecast demand and act on confirmed findings", CaseDefinition: "sku",
		Authorities: map[string][]string{"owner": {"decide", "act", "policy"}, "clerk": {"decide", "act"}},
		People:      []model.Person{owner()},
		AnswerFields: []model.AnswerField{
			{Name: "forecast", Type: "number", Required: true, Min: &min, Scoring: &model.ScoringConfig{Mode: "numeric", Metric: "smape"}},
			{Name: "category", Type: "enum", Required: true, Enum: []string{"shoes", "apparel"}},
		},
		AllowedActions: []string{"update_forecast"},
		Risk:           "low", SpendingLimit: 50, HMax: 0.2, ExpertTimeLimit: 20,
		Sources:          []map[string]any{{"name": "sku"}},
		Checks:           []map[string]any{{"name": "format"}, {"name": "allowed"}, {"name": "citations"}},
		RandomReviewRate: engine.Float64Ptr(-1),
		Scoring:          &model.ScoringConfig{Mode: "numeric", Metric: "smape"},
		GovernanceMode:   mode,
		OutcomeAutonomy:  autonomyConfig(),
		OfflineRules: []map[string]any{{
			"when": "default", "fields": map[string]any{"forecast": 100.0, "category": "shoes"},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func defineAutonomyParcelDomain(t *testing.T, f *engine.Factory, mode string) model.Domain {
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
		GovernanceMode:   mode,
		OutcomeAutonomy:  autonomyConfig(),
	})
	if err != nil {
		t.Fatal(err)
	}
	attach(f, d.ID)
	return d
}

func scoreForecasts(t *testing.T, f *engine.Factory, domainID string, n int, actual float64, prefix string) {
	t.Helper()
	for i := 0; i < n; i++ {
		c, _ := settleForecast(t, f, domainID, prefix+autonomyItoa(i), 0)
		if _, err := f.RecordOutcome(owner().ID, engine.OutcomeInput{
			DomainID: domainID, CaseID: c.ID, Actual: actual, IdempotencyKey: prefix + autonomyItoa(i),
			FindingType: "forecast:forecast", ModelName: "go-fallback",
		}); err != nil {
			t.Fatal(err)
		}
	}
}

func autonomyItoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [12]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

func TestOutcomeAutonomyScoresForecastsAndFindings(t *testing.T) {
	f := openFactory(t)
	d := defineAutonomyDomain(t, f, model.GovernanceAutonomous)
	c, _ := settleForecast(t, f, d.ID, "sku-score-0", 0)
	out, err := f.RecordOutcome(owner().ID, engine.OutcomeInput{
		DomainID: d.ID, CaseID: c.ID, Actual: 100.0, IdempotencyKey: "score-0",
		FindingType: "forecast:forecast",
	})
	if err != nil {
		t.Fatal(err)
	}
	if out.Score == nil {
		t.Fatal("forecast outcome was not scored")
	}
	finding, err := f.RecordOutcome(owner().ID, engine.OutcomeInput{
		DomainID: d.ID, CaseID: c.ID, Actual: "persisted", IdempotencyKey: "find-0",
		FindingID: "fnd-1", FindingType: "regime_shift", FindingClaim: "persisted",
		VerificationIDs: []string{"holdout-1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if finding.ID == "" {
		t.Fatal("finding outcome missing")
	}
	status, err := f.OutcomeAutonomyStatus(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !status.AuditOK {
		t.Fatal("audit trail should verify")
	}
	trail, err := f.ListOutcomeAudit(d.ID)
	if err != nil || len(trail) == 0 {
		t.Fatalf("audit trail %d %v", len(trail), err)
	}
	foundFinding := false
	for _, item := range trail {
		if item.FindingType == "regime_shift" && item.Kind == "score" {
			foundFinding = true
			if len(item.VerificationIDs) == 0 {
				t.Fatal("finding score audit must keep verification evidence")
			}
		}
	}
	if !foundFinding {
		t.Fatal("finding was not scored against the realized outcome")
	}
}

func TestOutcomeAutonomyPromotesAfterMinimumScores(t *testing.T) {
	f := openFactory(t)
	d := defineAutonomyDomain(t, f, model.GovernanceAutonomous)
	scoreForecasts(t, f, d.ID, 5, 100, "promo-")
	trust, err := f.ListFindingTypeTrust(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(trust) == 0 {
		t.Fatal("expected finding-type trust")
	}
	got := trust[0]
	if got.Level != model.TrustLevelLimited && got.Level != model.TrustLevelTrusted {
		t.Fatalf("expected promotion after 5 good scores, got %#v", got)
	}
	if got.BlastRadiusCap <= 1 {
		t.Fatalf("promotion should expand blast radius, got %#v", got)
	}
}

func TestOutcomeAutonomyDemotesOnDrift(t *testing.T) {
	f := openFactory(t)
	d := defineAutonomyDomain(t, f, model.GovernanceAutonomous)
	scoreForecasts(t, f, d.ID, 5, 100, "good-")
	scoreForecasts(t, f, d.ID, 5, 1, "bad-")
	trust, err := f.ListFindingTypeTrust(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(trust) == 0 || trust[0].Level != model.TrustLevelDemoted {
		t.Fatalf("declining outcomes should demote, got %#v", trust)
	}
	if trust[0].BlastRadiusCap != 1 {
		t.Fatalf("demotion should shrink action scope, got %#v", trust[0])
	}
}

func TestOutcomeAutonomyCanaryCapAndRollbackRequired(t *testing.T) {
	f := openFactory(t)
	d := defineAutonomyParcelDomain(t, f, model.GovernanceAutonomous)
	fake := internaltarget.NewFake()
	fake.State = map[string]any{"weight": 2}
	f.RegisterTarget("fake", fake)

	action, _ := authorizedAutonomyAction(t, f, d, "fake", "parcel-canary-1")
	if _, err := f.Execute(action.ID, nil); err != nil {
		t.Fatal(err)
	}
	second, _ := authorizedAutonomyAction(t, f, d, "fake", "parcel-canary-2")
	if _, err := f.Execute(second.ID, nil); err == nil {
		t.Fatal("canary blast-radius cap should stop a second live action")
	}

	blocked := internaltarget.NewFake()
	blocked.UndoDisabled = true
	blocked.State = map[string]any{"weight": 2}
	f.RegisterTarget("no-undo", blocked)
	noUndo, _ := authorizedAutonomyAction(t, f, d, "no-undo", "parcel-canary-3")
	if _, err := f.Execute(noUndo.ID, nil); err == nil {
		t.Fatal("actions without rollback must be refused")
	}
}

func TestOutcomeAutonomyAutomaticRollbackAndFailedRollback(t *testing.T) {
	f := openFactory(t)
	d := defineAutonomyParcelDomain(t, f, model.GovernanceAutonomous)
	fake := internaltarget.NewFake()
	fake.State = map[string]any{"weight": 2, "metric": 10.0}
	f.RegisterTarget("fake", fake)
	action, _ := authorizedAutonomyAction(t, f, d, "fake", "parcel-roll-1")
	if _, err := f.Execute(action.ID, nil); err != nil {
		t.Fatal(err)
	}
	pre, post := 10.0, 20.0
	if _, err := f.RecordOutcome(owner().ID, engine.OutcomeInput{
		DomainID: d.ID, CaseID: action.CaseID, Actual: 20.0, ActionID: action.ID,
		PreMetric: &pre, PostMetric: &post, FindingType: "action:fake", IdempotencyKey: "roll-1",
	}); err != nil {
		t.Fatal(err)
	}
	raw, err := f.Store.Get("action", action.ID)
	if err != nil {
		t.Fatal(err)
	}
	if autonomySprint(raw["state"]) != string(model.ActionUndone) {
		t.Fatalf("degraded action should roll back automatically, got %#v", raw["state"])
	}

	f2 := openFactory(t)
	dFail := defineAutonomyParcelDomain(t, f2, model.GovernanceAutonomous)
	broken := internaltarget.NewFake()
	broken.State = map[string]any{"weight": 2}
	f2.RegisterTarget("broken", broken)
	brokenAction, _ := authorizedAutonomyAction(t, f2, dFail, "broken", "parcel-roll-fail")
	if _, err := f2.Execute(brokenAction.ID, nil); err != nil {
		t.Fatal(err)
	}
	broken.UndoDisabled = true
	if _, err := f2.RecordOutcome(owner().ID, engine.OutcomeInput{
		DomainID: dFail.ID, CaseID: brokenAction.CaseID, Actual: 20.0, ActionID: brokenAction.ID,
		PreMetric: &pre, PostMetric: &post, FindingType: "action:broken", IdempotencyKey: "roll-fail",
	}); err != nil {
		t.Fatal(err)
	}
	still, err := f2.Store.Get("action", brokenAction.ID)
	if err != nil {
		t.Fatal(err)
	}
	if autonomySprint(still["state"]) == string(model.ActionUndone) {
		t.Fatal("failed rollback must not report the action as undone")
	}
	trail, err := f2.ListOutcomeAudit(dFail.ID)
	if err != nil {
		t.Fatal(err)
	}
	failed := false
	for _, item := range trail {
		if item.Kind == "rollback" && item.Detail["status"] == model.RollbackFailed {
			failed = true
		}
	}
	if !failed {
		t.Fatalf("failed rollback was not audited: %#v", trail)
	}
}

func TestOutcomeAutonomyHybridWaitsForPerson(t *testing.T) {
	f := openFactory(t)
	d := defineAutonomyDomain(t, f, model.GovernanceHybrid)
	scoreForecasts(t, f, d.ID, 5, 100, "hyb-")
	trust, err := f.ListFindingTypeTrust(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(trust) == 0 || trust[0].Level != model.TrustLevelCanary || trust[0].PendingLevel == "" {
		t.Fatalf("hybrid promotion should wait for a person, got %#v", trust)
	}
	got, err := f.ConfirmFindingTrust(d.ID, trust[0].FindingType, owner().ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Level == model.TrustLevelCanary {
		t.Fatalf("person confirmation should apply the pending promotion, got %#v", got)
	}

	human := openFactory(t)
	hd := defineAutonomyDomain(t, human, model.GovernanceHumanGoverned)
	scoreForecasts(t, human, hd.ID, 5, 100, "hum-")
	htrust, err := human.ListFindingTypeTrust(hd.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(htrust) == 0 || htrust[0].PendingLevel == "" {
		t.Fatalf("human-governed promotion should wait, got %#v", htrust)
	}
}

func TestOutcomeAutonomyDiscardsWorseningPolicy(t *testing.T) {
	f := openFactory(t)
	d := defineAutonomyDomain(t, f, model.GovernanceAutonomous)
	scoreForecasts(t, f, d.ID, 5, 100, "pol-")
	status, err := f.OutcomeAutonomyStatus(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if status.Policy.CalibrationScale == 0 {
		t.Fatal("outcomes should feed calibration")
	}
	if err := f.Store.Put("outcome_policy", d.ID, model.OutcomePolicy{
		ID: d.ID, DomainID: d.ID, CalibrationScale: 1, SelectedModel: "go-fallback", VerificationMinScore: 0.70,
	}); err != nil {
		t.Fatal(err)
	}
	scoreForecasts(t, f, d.ID, 5, 40, "pol-bad-")
	after, err := f.OutcomeAutonomyStatus(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Policy.LastDiscardedChange == "" && after.Policy.LastRetainedChange == "" {
		t.Fatalf("policy feedback missing: %#v", after.Policy)
	}
}

func TestOutcomeAutonomyTamperFailsClosed(t *testing.T) {
	f := openFactory(t)
	d := defineAutonomyDomain(t, f, model.GovernanceAutonomous)
	scoreForecasts(t, f, d.ID, 1, 100, "tamp-")
	if _, err := f.ListOutcomeAudit(d.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.Store.TamperOutcomeAuditForTest(1, "deadbeef"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ListOutcomeAudit(d.ID); err == nil {
		t.Fatal("tampered audit must fail closed")
	}
}

func TestOutcomeAutonomyPostgres(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	f, err := engine.Open(dsn, offline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	d := defineAutonomyDomain(t, f, model.GovernanceAutonomous)
	scoreForecasts(t, f, d.ID, 5, 100, "pg-")
	trust, err := f.ListFindingTypeTrust(d.ID)
	if err != nil || len(trust) == 0 {
		t.Fatalf("postgres trust %#v %v", trust, err)
	}
	if _, err := f.ListOutcomeAudit(d.ID); err != nil {
		t.Fatal(err)
	}
}

func authorizedAutonomyAction(t *testing.T, f *engine.Factory, d model.Domain, targetName, item string) (model.Action, model.Preview) {
	t.Helper()
	srcPutParcel(f, d.ID, item)
	c, err := f.Admit(d.ID, item, nil, "")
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
	if _, err := f.Decide(prop.ID, owner().ID, "accept", "ok", ""); err != nil {
		t.Fatal(err)
	}
	action, preview, err := f.Preview(c.ID, targetName, map[string]any{"mark": "complete"}, map[string]any{"weight": 2}, model.RestoredExactly, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Authorize(preview.ID, owner().ID, 1, "", ""); err != nil {
		t.Fatal(err)
	}
	return action, preview
}

func srcPutParcel(f *engine.Factory, domainID, item string) {
	attachItem(f, domainID, item)
}

func autonomySprint(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func TestOutcomeAutonomySchedulerLoop(t *testing.T) {
	dir := t.TempDir()
	f, err := engine.Open(filepath.Join(dir, "loop.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	d := defineAutonomyDomain(t, f, model.GovernanceAutonomous)
	scoreForecasts(t, f, d.ID, 5, 100, "sch-")
	reports, err := f.CloseAllOutcomeLoops()
	if err != nil {
		t.Fatal(err)
	}
	if len(reports) != 1 || !reports[0].AuditOK {
		t.Fatalf("scheduler loop %#v", reports)
	}
}

func TestOutcomeAutonomyRespectsSpendingRules(t *testing.T) {
	f := openFactory(t)
	min := 0.0
	_, _, err := f.Define(engine.DefineInput{
		Goal: "Forecast demand", CaseDefinition: "sku",
		Authorities: map[string][]string{"owner": {"decide", "act", "policy"}},
		People:      []model.Person{owner()},
		AnswerFields: []model.AnswerField{
			{Name: "forecast", Type: "number", Required: true, Min: &min},
		},
		Risk: "low", SpendingLimit: 0, HMax: 0.2, ExpertTimeLimit: 20,
		OutcomeAutonomy: autonomyConfig(),
	})
	if err == nil {
		t.Fatal("a missing spending limit must stay an error; it is not unlimited")
	}

	d, _, err := f.Define(engine.DefineInput{
		Goal: "Forecast demand and act on confirmed findings", CaseDefinition: "sku",
		Authorities: map[string][]string{"owner": {"decide", "act", "policy"}, "clerk": {"decide", "act"}},
		People:      []model.Person{owner()},
		AnswerFields: []model.AnswerField{
			{Name: "forecast", Type: "number", Required: true, Min: &min, Scoring: &model.ScoringConfig{Mode: "numeric", Metric: "smape"}},
			{Name: "category", Type: "enum", Required: true, Enum: []string{"shoes", "apparel"}},
		},
		AllowedActions: []string{"update_forecast"},
		Risk:           "low", UnlimitedSpending: true, HMax: 0.2, ExpertTimeLimit: 20,
		Sources:          []map[string]any{{"name": "sku"}},
		Checks:           []map[string]any{{"name": "format"}, {"name": "allowed"}, {"name": "citations"}},
		RandomReviewRate: engine.Float64Ptr(-1),
		Scoring:          &model.ScoringConfig{Mode: "numeric", Metric: "smape"},
		GovernanceMode:   model.GovernanceAutonomous,
		OutcomeAutonomy:  autonomyConfig(),
		OfflineRules: []map[string]any{{
			"when": "default", "fields": map[string]any{"forecast": 100.0, "category": "shoes"},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !d.UnlimitedSpending || d.LimitUSD() != model.NoLimitUSD {
		t.Fatalf("unlimited domain %#v", d)
	}
	scoreForecasts(t, f, d.ID, 5, 100, "unl-")
	trust, err := f.ListFindingTypeTrust(d.ID)
	if err != nil || len(trust) == 0 {
		t.Fatalf("unlimited spending should still score outcomes: %#v %v", trust, err)
	}

	limited := defineAutonomyDomain(t, f, model.GovernanceAutonomous)
	if _, err := f.ReserveBudget(limited.ID, limited.SpendingLimit); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ReserveBudget(limited.ID, 0.01); err == nil {
		t.Fatal("an exhausted spending limit must still stop new reservations")
	}
}
