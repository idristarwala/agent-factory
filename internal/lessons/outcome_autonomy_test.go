package lessons_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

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
		OutcomeAutonomy:  autonomyParcelConfig(),
	})
	if err != nil {
		t.Fatal(err)
	}
	attach(f, d.ID)
	return d
}

func autonomyParcelConfig() model.OutcomeAutonomyConfig {
	cfg := autonomyConfig()
	lowerBetter := false
	cfg.HigherIsBetter = &lowerBetter
	return cfg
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
	submitted, err := f.SubmitFinding(owner().ID, engine.FindingInput{
		DomainID: d.ID, Statement: "Demand regime shifted", Slice: "sku", Mechanism: "regime_shift",
		DatasetRef: "sku", Supporting: []model.FindingEvidence{{Ref: "sku-score-0"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	finding, err := f.RecordOutcome(owner().ID, engine.OutcomeInput{
		DomainID: d.ID, CaseID: c.ID, Actual: "persisted", IdempotencyKey: "find-0",
		FindingID: submitted.ID, FindingType: "regime_shift", FindingClaim: "persisted",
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
	fake.State = map[string]any{"weight": 2, "metric": 10.0}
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
	blocked.State = map[string]any{"weight": 2, "metric": 10.0}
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
	lowerBetter := false
	if _, err := f.RecordOutcome(owner().ID, engine.OutcomeInput{
		DomainID: d.ID, CaseID: action.CaseID, Actual: 20.0, ActionID: action.ID,
		PreMetric: &pre, PostMetric: &post, HigherIsBetter: &lowerBetter, FindingType: "action:fake", IdempotencyKey: "roll-1",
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
	broken.State = map[string]any{"weight": 2, "metric": 10.0}
	f2.RegisterTarget("broken", broken)
	brokenAction, _ := authorizedAutonomyAction(t, f2, dFail, "broken", "parcel-roll-fail")
	if _, err := f2.Execute(brokenAction.ID, nil); err != nil {
		t.Fatal(err)
	}
	broken.UndoDisabled = true
	if _, err := f2.RecordOutcome(owner().ID, engine.OutcomeInput{
		DomainID: dFail.ID, CaseID: brokenAction.CaseID, Actual: 20.0, ActionID: brokenAction.ID,
		PreMetric: &pre, PostMetric: &post, HigherIsBetter: &lowerBetter, FindingType: "action:broken", IdempotencyKey: "roll-fail",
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
	scoreForecasts(t, f, d.ID, 3, 50, "pol-train-")
	scoreForecasts(t, f, d.ID, 3, 100, "pol-hold-")
	after, err := f.OutcomeAutonomyStatus(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Policy.LastDiscardedChange == "" {
		t.Fatalf("a calibration that worsens holdout error must be discarded: %#v", after.Policy)
	}
	if after.Policy.CalibrationScale != 1 && after.Policy.CalibrationScale != 0 {
		t.Fatalf("discarded scale should stay at the previous value, got %#v", after.Policy)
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

func TestOutcomeAutonomyRejectsForeignActionAndFinding(t *testing.T) {
	f := openFactory(t)
	a := defineAutonomyParcelDomain(t, f, model.GovernanceAutonomous)
	b := defineAutonomyParcelDomain(t, f, model.GovernanceAutonomous)
	fake := internaltarget.NewFake()
	fake.State = map[string]any{"weight": 2, "metric": 10.0}
	f.RegisterTarget("fake", fake)
	action, _ := authorizedAutonomyAction(t, f, a, "fake", "parcel-cross-a")
	if _, err := f.Execute(action.ID, nil); err != nil {
		t.Fatal(err)
	}
	pre, post := 10.0, 20.0
	lowerBetter := false
	if _, err := f.RecordOutcome(owner().ID, engine.OutcomeInput{
		DomainID: b.ID, ActionID: action.ID, Actual: 20.0, PreMetric: &pre, PostMetric: &post,
		HigherIsBetter: &lowerBetter, IdempotencyKey: "cross-action",
	}); err == nil {
		t.Fatal("an outcome must not score or reverse an action from another domain")
	}
	raw, err := f.Store.Get("action", action.ID)
	if err != nil {
		t.Fatal(err)
	}
	if autonomySprint(raw["state"]) != string(model.ActionConfirmed) {
		t.Fatalf("foreign outcome reversed another domain's action: %#v", raw["state"])
	}
	finding, err := f.SubmitFinding(owner().ID, engine.FindingInput{
		DomainID: a.ID, Statement: "West is late", Slice: "west", Mechanism: "regime_shift",
		DatasetRef: "parcel", Supporting: []model.FindingEvidence{{Ref: "parcel-cross-a"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.RecordOutcome(owner().ID, engine.OutcomeInput{
		DomainID: b.ID, FindingID: finding.ID, FindingType: "regime_shift", Actual: "persisted",
		IdempotencyKey: "cross-finding",
	}); err == nil {
		t.Fatal("an outcome must not score a finding from another domain")
	}
}

func TestOutcomeAutonomyUnknownDirectionDoesNotRollback(t *testing.T) {
	f := openFactory(t)
	d := defineAutonomyParcelDomain(t, f, model.GovernanceAutonomous)
	loaded, err := f.Store.Get("domain", d.ID)
	if err != nil {
		t.Fatal(err)
	}
	cfg := autonomyConfig()
	loaded["outcome_autonomy"] = cfg
	if err := f.Store.Put("domain", d.ID, loaded); err != nil {
		t.Fatal(err)
	}
	fake := internaltarget.NewFake()
	fake.State = map[string]any{"weight": 2, "metric": 10.0}
	f.RegisterTarget("fake", fake)
	action, _ := authorizedAutonomyAction(t, f, d, "fake", "parcel-dir-1")
	if _, err := f.Execute(action.ID, nil); err == nil {
		t.Fatal("execute must refuse an action when higher_is_better is unset")
	}
	raw, err := f.Store.Get("action", action.ID)
	if err != nil {
		t.Fatal(err)
	}
	if autonomySprint(raw["state"]) == string(model.ActionUndone) {
		t.Fatal("a missing higher_is_better flag must not reverse a good action")
	}
}

func TestOutcomeAutonomyMissingBaselineDoesNotFail(t *testing.T) {
	f := openFactory(t)
	d := defineAutonomyParcelDomain(t, f, model.GovernanceAutonomous)
	fake := internaltarget.NewFake()
	fake.State = map[string]any{"weight": 2}
	f.RegisterTarget("fake", fake)
	action, _ := authorizedAutonomyAction(t, f, d, "fake", "parcel-base-1")
	if _, err := f.Execute(action.ID, nil); err == nil {
		t.Fatal("execute must refuse an action whose metric cannot be read")
	}
	raw, err := f.Store.Get("action", action.ID)
	if err != nil {
		t.Fatal(err)
	}
	if autonomySprint(raw["state"]) == string(model.ActionUndone) || autonomySprint(raw["state"]) == string(model.ActionConfirmed) {
		t.Fatal("a missing baseline must not send or reverse the action")
	}
}

func TestOutcomeAutonomySchedulerSkipsUnmatched(t *testing.T) {
	f := openFactory(t)
	d := defineAutonomyDomain(t, f, model.GovernanceAutonomous)
	scoreForecasts(t, f, d.ID, 5, 100, "match-")
	if _, err := f.RecordOutcome(owner().ID, engine.OutcomeInput{
		DomainID: d.ID, Actual: 1.0, IdempotencyKey: "unmatched-1", FindingType: "forecast:forecast",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.CloseOutcomeLoop(d.ID); err != nil {
		t.Fatal(err)
	}
	trust, err := f.ListFindingTypeTrust(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(trust) == 0 || trust[0].Level == model.TrustLevelDemoted {
		t.Fatalf("unmatched outcomes must not demote the type: %#v", trust)
	}
}

func TestOutcomeAutonomyCorrectionReplacesScore(t *testing.T) {
	f := openFactory(t)
	d := defineAutonomyDomain(t, f, model.GovernanceAutonomous)
	c, _ := settleForecast(t, f, d.ID, "sku-corr-0", 0)
	if _, err := f.RecordOutcome(owner().ID, engine.OutcomeInput{
		DomainID: d.ID, CaseID: c.ID, Actual: 1.0, IdempotencyKey: "corr-0", FindingType: "forecast:forecast",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.RecordOutcome(owner().ID, engine.OutcomeInput{
		DomainID: d.ID, CaseID: c.ID, Actual: 100.0, IdempotencyKey: "corr-0", Correction: true,
		FindingType: "forecast:forecast", Reason: "wrong actual",
	}); err != nil {
		t.Fatal(err)
	}
	trust, err := f.ListFindingTypeTrust(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(trust) == 0 || trust[0].ScoredOutcomes != 1 {
		t.Fatalf("a correction must replace the original score, got %#v", trust)
	}
	if trust[0].MeanScore < 0.99 {
		t.Fatalf("corrected score should be the accurate one, got %#v", trust[0])
	}
}

func TestOutcomeAutonomyCanaryReleasesAfterScoreAndPromotes(t *testing.T) {
	f := openFactory(t)
	d := defineAutonomyParcelDomain(t, f, model.GovernanceAutonomous)
	fake := internaltarget.NewFake()
	fake.State = map[string]any{"weight": 2, "metric": 10.0}
	f.RegisterTarget("fake", fake)
	lowerBetter := false
	for i := 0; i < 5; i++ {
		action, _ := authorizedAutonomyAction(t, f, d, "fake", "parcel-promo-"+autonomyItoa(i))
		if _, err := f.Execute(action.ID, nil); err != nil {
			t.Fatalf("executed action %d should run after the previous slot is scored: %v", i, err)
		}
		pre, post := 10.0, 5.0
		if _, err := f.RecordOutcome(owner().ID, engine.OutcomeInput{
			DomainID: d.ID, CaseID: action.CaseID, Actual: 5.0, ActionID: action.ID,
			PreMetric: &pre, PostMetric: &post, HigherIsBetter: &lowerBetter,
			FindingType: "action:fake", IdempotencyKey: "promo-act-" + autonomyItoa(i),
		}); err != nil {
			t.Fatal(err)
		}
	}
	trust, err := f.ListFindingTypeTrust(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range trust {
		if item.FindingType == "action:fake" && (item.Level == model.TrustLevelLimited || item.Level == model.TrustLevelTrusted) {
			found = true
		}
	}
	if !found {
		t.Fatalf("executed and scored canaries should promote the action type: %#v", trust)
	}
}

func TestOutcomeAutonomyRefusedExecuteDoesNotConsumeSlot(t *testing.T) {
	f := openFactory(t)
	d := defineAutonomyParcelDomain(t, f, model.GovernanceAutonomous)
	fake := internaltarget.NewFake()
	fake.State = map[string]any{"weight": 2, "metric": 10.0}
	f.RegisterTarget("fake", fake)
	action, _ := authorizedAutonomyAction(t, f, d, "fake", "parcel-refuse-1")
	if _, err := f.Execute(action.ID, map[string]any{"mark": "other"}); err == nil {
		t.Fatal("content that differs from the authorization must be refused")
	}
	if _, err := f.Execute(action.ID, nil); err != nil {
		t.Fatalf("a refused execute must not consume the canary slot: %v", err)
	}
}

func TestOutcomeAutonomyAppliesLearnedPolicy(t *testing.T) {
	f := openFactory(t)
	d := defineAutonomyDomain(t, f, model.GovernanceAutonomous)
	scoreForecasts(t, f, d.ID, 5, 80, "cal-")
	status, err := f.OutcomeAutonomyStatus(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if status.Policy.CalibrationScale >= 0.99 {
		t.Fatalf("biased outcomes should lower calibration scale, got %#v", status.Policy)
	}
	_, prop := settleForecast(t, f, d.ID, "sku-cal-next", 0)
	fields, _ := prop.Answer.(map[string]any)
	got, ok := fields["forecast"].(float64)
	if !ok {
		t.Fatalf("forecast field missing: %#v", prop.Answer)
	}
	if got >= 99 {
		t.Fatalf("learned calibration must change the next forecast, got %#v", prop.Answer)
	}
	if status.Policy.SelectedModel == "" && status.Policy.LastRetainedChange == "" && status.Policy.LastDiscardedChange == "" {
		t.Fatalf("policy feedback missing: %#v", status.Policy)
	}
}

func TestOutcomeAutonomyAutomaticActionOutcomes(t *testing.T) {
	f := openFactory(t)
	cfg := autonomyConfig()
	lowerBetter := false
	cfg.HigherIsBetter = &lowerBetter
	min := 0.0
	_ = min
	d := defineAutonomyParcelDomain(t, f, model.GovernanceAutonomous)
	loaded, err := f.Store.Get("domain", d.ID)
	if err != nil {
		t.Fatal(err)
	}
	loaded["outcome_autonomy"] = cfg
	if err := f.Store.Put("domain", d.ID, loaded); err != nil {
		t.Fatal(err)
	}
	fake := internaltarget.NewFake()
	fake.State = map[string]any{"weight": 2, "metric": 10.0}
	f.RegisterTarget("fake", fake)
	action, _ := authorizedAutonomyAction(t, f, d, "fake", "parcel-auto-1")
	if _, err := f.Execute(action.ID, nil); err != nil {
		t.Fatal(err)
	}
	fake.State["metric"] = 20.0
	if _, err := f.CloseAllOutcomeLoops(); err != nil {
		t.Fatal(err)
	}
	early, err := f.Store.Get("action", action.ID)
	if err != nil {
		t.Fatal(err)
	}
	if autonomySprint(early["state"]) != string(model.ActionConfirmed) {
		t.Fatalf("the loop must wait for measure_after_hours, got %#v", early["state"])
	}
	f.Clock.(*clock.Frozen).Advance(time.Hour)
	fake.State["metric"] = 20.0
	if _, err := f.CloseAllOutcomeLoops(); err != nil {
		t.Fatal(err)
	}
	raw, err := f.Store.Get("action", action.ID)
	if err != nil {
		t.Fatal(err)
	}
	if autonomySprint(raw["state"]) != string(model.ActionUndone) {
		t.Fatalf("scheduler should score the action metric and roll back a degradation, got %#v", raw["state"])
	}
}

func TestOutcomeAutonomyFindingTrustReachesActions(t *testing.T) {
	f := openFactory(t)
	d := defineAutonomyParcelDomain(t, f, model.GovernanceAutonomous)
	finding, err := f.SubmitFinding(owner().ID, engine.FindingInput{
		DomainID: d.ID, Statement: "Regime shift", Slice: "parcel", Mechanism: "regime_shift",
		DatasetRef: "parcel", Supporting: []model.FindingEvidence{{Ref: "parcel-find-1"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if _, err := f.RecordOutcome(owner().ID, engine.OutcomeInput{
			DomainID: d.ID, FindingID: finding.ID, FindingType: "regime_shift", FindingClaim: "persisted",
			Actual: "persisted", IdempotencyKey: "find-trust-" + autonomyItoa(i),
		}); err != nil {
			t.Fatal(err)
		}
	}
	fake := internaltarget.NewFake()
	fake.State = map[string]any{"weight": 2, "metric": 10.0}
	f.RegisterTarget("fake", fake)
	srcPutParcel(f, d.ID, "parcel-find-act")
	c, err := f.Admit(d.ID, "parcel-find-act", nil, "")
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
	action, preview, err := f.Preview(c.ID, "fake", map[string]any{"mark": "complete", "finding_id": finding.ID}, map[string]any{"weight": 2}, model.RestoredExactly, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if action.FindingType != "regime_shift" {
		t.Fatalf("action should keep the finding type, got %#v", action)
	}
	if _, err := f.Authorize(preview.ID, owner().ID, 1, "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Execute(action.ID, nil); err != nil {
		t.Fatal(err)
	}
	srcPutParcel(f, d.ID, "parcel-find-act-2")
	c2, err := f.Admit(d.ID, "parcel-find-act-2", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Observe(c2.ID, nil); err != nil {
		t.Fatal(err)
	}
	prop2, err := f.Propose(c2.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Check(prop2.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Decide(prop2.ID, owner().ID, "accept", "ok", ""); err != nil {
		t.Fatal(err)
	}
	action2, preview2, err := f.Preview(c2.ID, "fake", map[string]any{"mark": "complete", "finding_id": finding.ID}, map[string]any{"weight": 2}, model.RestoredExactly, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Authorize(preview2.ID, owner().ID, 1, "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Execute(action2.ID, nil); err != nil {
		t.Fatalf("promoted finding trust should let a second action of that type run: %v", err)
	}
}

func TestOutcomeAutonomyScoresActionWithSavedFindingType(t *testing.T) {
	f := openFactory(t)
	d := defineAutonomyParcelDomain(t, f, model.GovernanceAutonomous)
	finding, err := f.SubmitFinding(owner().ID, engine.FindingInput{
		DomainID: d.ID, Statement: "Regime shift", Slice: "parcel", Mechanism: "regime_shift",
		DatasetRef: "parcel", Supporting: []model.FindingEvidence{{Ref: "parcel-score-type"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	fake := internaltarget.NewFake()
	fake.State = map[string]any{"weight": 2, "metric": 10.0}
	f.RegisterTarget("fake", fake)
	srcPutParcel(f, d.ID, "parcel-score-type")
	c, err := f.Admit(d.ID, "parcel-score-type", nil, "")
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
	action, preview, err := f.Preview(c.ID, "fake", map[string]any{"mark": "complete", "finding_id": finding.ID}, map[string]any{"weight": 2}, model.RestoredExactly, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Authorize(preview.ID, owner().ID, 1, "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Execute(action.ID, nil); err != nil {
		t.Fatal(err)
	}
	pre, post := 10.0, 5.0
	lowerBetter := false
	if _, err := f.RecordOutcome(owner().ID, engine.OutcomeInput{
		DomainID: d.ID, CaseID: action.CaseID, Actual: 5.0, ActionID: action.ID,
		PreMetric: &pre, PostMetric: &post, HigherIsBetter: &lowerBetter, IdempotencyKey: "score-type-1",
	}); err != nil {
		t.Fatal(err)
	}
	trust, err := f.ListFindingTypeTrust(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range trust {
		if item.FindingType == "regime_shift" && item.ScoredOutcomes == 1 {
			found = true
		}
		if item.FindingType == "action:fake" && item.ScoredOutcomes > 0 {
			t.Fatalf("action outcome was scored under the target instead of the saved finding type: %#v", trust)
		}
	}
	if !found {
		t.Fatalf("saved finding type was not scored: %#v", trust)
	}
}

func TestOutcomeAutonomyCalibrationKeepsOtherFieldsAndStableScale(t *testing.T) {
	f := openFactory(t)
	d := defineAutonomyDomain(t, f, model.GovernanceAutonomous)
	scoreForecasts(t, f, d.ID, 40, 80, "stable-")
	status, err := f.OutcomeAutonomyStatus(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if status.Policy.CalibrationScale < 0.75 || status.Policy.CalibrationScale > 0.85 {
		t.Fatalf("constant bias should keep scale near 0.80, got %#v", status.Policy)
	}
	_, prop := settleForecast(t, f, d.ID, "sku-stable-next", 0)
	fields, _ := prop.Answer.(map[string]any)
	forecast, _ := fields["forecast"].(float64)
	if forecast < 75 || forecast > 85 {
		t.Fatalf("calibrated forecast drifted: %#v", prop.Answer)
	}
	if cat, _ := fields["category"].(string); cat != "shoes" {
		t.Fatalf("calibration changed a non-forecast field: %#v", prop.Answer)
	}
}

func TestOutcomeAutonomyUnscoredOutcomeIsNotRewritten(t *testing.T) {
	f := openFactory(t)
	d := defineAutonomyParcelDomain(t, f, model.GovernanceAutonomous)
	fake := internaltarget.NewFake()
	fake.State = map[string]any{"weight": 2, "metric": 10.0}
	f.RegisterTarget("fake", fake)
	action, _ := authorizedAutonomyAction(t, f, d, "fake", "parcel-unscored-1")
	if _, err := f.Execute(action.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.RecordOutcome(owner().ID, engine.OutcomeInput{
		DomainID: d.ID, CaseID: action.CaseID, Actual: 20.0, ActionID: action.ID, IdempotencyKey: "unscored-1",
	}); err != nil {
		t.Fatal(err)
	}
	before, err := f.Store.Find("outcome_score", "domain_id", d.ID)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if _, err := f.CloseOutcomeLoop(d.ID); err != nil {
			t.Fatal(err)
		}
	}
	after, err := f.Store.Find("outcome_score", "domain_id", d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Fatalf("unscored outcomes grew from %d to %d", len(before), len(after))
	}
}

func TestOutcomeAutonomyWeakTypeDoesNotFailOtherChecks(t *testing.T) {
	f := openFactory(t)
	d := defineAutonomyDomain(t, f, model.GovernanceAutonomous)
	scoreForecasts(t, f, d.ID, 5, 1, "weak-")
	_, prop := settleForecast(t, f, d.ID, "sku-weak-next", 0)
	if _, err := f.Check(prop.ID, nil); err != nil {
		t.Fatalf("a weak finding type must not fail every later check: %v", err)
	}
}
