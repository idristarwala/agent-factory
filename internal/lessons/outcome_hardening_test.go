package lessons_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	internaltarget "github.com/idristarwala/agent-factory/internal/target"
)

// forecastRow is one realized forecast: what was predicted, by which model, and
// what happened.
type forecastRow struct {
	model             string
	predicted, actual float64
	score             float64
}

func seedForecasts(t *testing.T, f *engine.Factory, domainID string, from int, rows ...forecastRow) {
	t.Helper()
	for i, row := range rows {
		seq := from + i
		id := fmt.Sprintf("osc-%s-%03d", domainID, seq)
		if err := f.Store.Put("outcome_score", id, model.OutcomeScore{
			ID: id, DomainID: domainID, FindingType: "forecast:forecast", Kind: model.OutcomeKindForecast, Seq: seq, ModelName: row.model,
			Score: row.score, Metrics: map[string]any{"raw_predicted": row.predicted, "actual": row.actual}, CreatedAt: f.Clock.NowISO(),
		}); err != nil {
			t.Fatal(err)
		}
	}
}

func repeat(n int, rows ...forecastRow) []forecastRow {
	var out []forecastRow
	for range n {
		out = append(out, rows...)
	}
	return out
}

func policyAfterLoop(t *testing.T, f *engine.Factory, domainID string) model.OutcomePolicy {
	t.Helper()
	report, err := f.CloseOutcomeLoop(domainID)
	if err != nil || len(report.Errors) > 0 {
		t.Fatalf("loop %v %v", report.Errors, err)
	}
	return report.Policy
}

func TestPolicyIsChosenOnOlderOutcomesOnly(t *testing.T) {
	f := openFactory(t)
	d := defineAutonomyDomain(t, f, model.GovernanceAutonomous)
	theta := func(actual float64) forecastRow { return forecastRow{"theta", 100, actual, 0.9} }
	arima := func(actual float64) forecastRow { return forecastRow{"arima", 100, actual, 0.9} }
	// Theta was best in the older half. Arima is best in the newer half, which may
	// only confirm or reject theta and never suggest arima or its own scale.
	older := repeat(6, theta(100), arima(80))
	newer := repeat(6, theta(60), arima(100))
	seedForecasts(t, f, d.ID, 1, append(older, newer...)...)
	got := policyAfterLoop(t, f, d.ID)
	if got.SelectedModel != "" {
		t.Fatalf("selected %q", got.SelectedModel)
	}
	if !strings.Contains(got.LastDiscardedChange, "model theta did no better") || strings.Contains(got.LastDiscardedChange+got.LastRetainedChange, "arima") {
		t.Fatalf("kept %q, discarded %q", got.LastRetainedChange, got.LastDiscardedChange)
	}
	// 0.9 is the older half's own scale. The newer half's would be 0.8.
	if !strings.Contains(got.LastDiscardedChange+got.LastRetainedChange, "calibration scale 0.900") {
		t.Fatalf("kept %q, discarded %q", got.LastRetainedChange, got.LastDiscardedChange)
	}
}

func TestModelsAreComparedByTheirOwnError(t *testing.T) {
	f := openFactory(t)
	d := defineAutonomyDomain(t, f, model.GovernanceAutonomous)
	// Theta is used far more often and is worse. Having more rows is no merit.
	half := append(repeat(12, forecastRow{"theta", 100, 90, 0.9}, forecastRow{"theta", 100, 110, 0.9}), repeat(6, forecastRow{"arima", 100, 100, 1})...)
	seedForecasts(t, f, d.ID, 1, append(append([]forecastRow{}, half...), half...)...)
	got := policyAfterLoop(t, f, d.ID)
	if got.SelectedModel != "arima" || !strings.Contains(got.LastRetainedChange, "model arima") {
		t.Fatalf("%+v", got)
	}
}

func TestPolicyNeedsEnoughNewerOutcomesAndARealGain(t *testing.T) {
	f := openFactory(t)
	few := defineAutonomyDomain(t, f, model.GovernanceAutonomous)
	seedForecasts(t, f, few.ID, 1, repeat(4, forecastRow{"theta", 100, 80, 0.8})...)
	if got := policyAfterLoop(t, f, few.ID); got.CalibrationScale != 1 || len(got.Holdouts) != 0 {
		t.Fatalf("four outcomes changed the policy: %+v", got)
	}

	// Two models that do equally well: a tie is no reason to switch.
	tie := defineAutonomyDomain(t, f, model.GovernanceAutonomous)
	seedForecasts(t, f, tie.ID, 1, repeat(12, forecastRow{"theta", 100, 100, 1}, forecastRow{"arima", 100, 100, 1})...)
	if got := policyAfterLoop(t, f, tie.ID); got.SelectedModel != "" || !strings.Contains(got.LastDiscardedChange, "did no better") {
		t.Fatalf("a tie was kept: %+v", got)
	}

	// Only one model ran lately, so nobody knows how it compares.
	alone := defineAutonomyDomain(t, f, model.GovernanceAutonomous)
	seedForecasts(t, f, alone.ID, 1, repeat(12, forecastRow{"theta", 100, 100, 1})...)
	if got := policyAfterLoop(t, f, alone.ID); got.SelectedModel != "" || !strings.Contains(got.LastDiscardedChange, "could not be tested") {
		t.Fatalf("an untested model was kept: %+v", got)
	}
}

func TestTheVerificationFloorIsTested(t *testing.T) {
	f := openFactory(t)
	steady := repeat(20, forecastRow{"", 100, 100, 0.75})
	// Scores of 0.75 pass the floor of 0.70 and never reach the promotion score, so
	// a higher floor would have been right each time.
	d := defineAutonomyDomain(t, f, model.GovernanceAutonomous)
	seedForecasts(t, f, d.ID, 1, steady...)
	if got := policyAfterLoop(t, f, d.ID); got.VerificationMinScore <= 0.75 || !strings.Contains(got.LastRetainedChange, "verification floor") {
		t.Fatalf("%+v", got)
	}
	// When the newer outcomes are good, the same change is wrong and is dropped.
	better := defineAutonomyDomain(t, f, model.GovernanceAutonomous)
	seedForecasts(t, f, better.ID, 1, append(append([]forecastRow{}, steady[:10]...), repeat(10, forecastRow{"", 100, 100, 0.95})...)...)
	if got := policyAfterLoop(t, f, better.ID); got.VerificationMinScore != 0.70 || !strings.Contains(got.LastDiscardedChange, "verification floor") {
		t.Fatalf("%+v", got)
	}
}

func TestAHoldoutWindowJudgesOnce(t *testing.T) {
	f := openFactory(t)
	d := defineAutonomyDomain(t, f, model.GovernanceAutonomous)
	seedForecasts(t, f, d.ID, 1, repeat(10, forecastRow{"", 100, 80, 0.8})...)
	first := policyAfterLoop(t, f, d.ID)
	if len(first.Holdouts) != 1 || first.Holdouts[0].FromSeq != 6 || first.Holdouts[0].ThroughSeq != 10 || first.CalibrationScale != 0.8 {
		t.Fatalf("%+v", first)
	}
	// Nothing new to judge with, and then too little.
	seedForecasts(t, f, d.ID, 11, repeat(2, forecastRow{"", 100, 50, 0.5})...)
	if again := policyAfterLoop(t, f, d.ID); len(again.Holdouts) != 1 || again.CalibrationScale != 0.8 {
		t.Fatalf("a used window judged again: %+v", again)
	}
	seedForecasts(t, f, d.ID, 13, repeat(8, forecastRow{"", 100, 50, 0.5})...)
	second := policyAfterLoop(t, f, d.ID)
	if len(second.Holdouts) != 2 || second.Holdouts[1].FromSeq <= first.Holdouts[0].ThroughSeq || second.CalibrationScale >= 0.8 {
		t.Fatalf("%+v", second)
	}
}

// shakyTarget is a target whose undo fails in a chosen way.
type shakyTarget struct {
	*internaltarget.Fake
	refuse, loseReply, doesIt bool
	undos                     int
}

func (s *shakyTarget) Undo(key string, content, prior map[string]any) internaltarget.SendResult {
	s.undos++
	switch {
	case s.refuse:
		return internaltarget.SendResult{Applied: internaltarget.Bool(false), Proof: "503 from the target"}
	case s.loseReply:
		if s.doesIt {
			s.Fake.Undo(key, content, prior)
		}
		return internaltarget.SendResult{LostReply: true, Proof: "timeout"}
	}
	return s.Fake.Undo(key, content, prior)
}

func shakyDomain(t *testing.T, item string) (*engine.Factory, model.Domain, *shakyTarget, model.Action) {
	t.Helper()
	f := openFactory(t)
	d := defineAutonomyParcelDomain(t, f, model.GovernanceAutonomous)
	tgt := &shakyTarget{Fake: internaltarget.NewFake()}
	tgt.N, tgt.State = "shaky", map[string]any{"weight": 2, "metric": 10.0, "mark": "open"}
	f.RegisterTarget("shaky", tgt)
	action, _ := authorizedAutonomyAction(t, f, d, "shaky", item)
	if _, err := f.Execute(action.ID, nil); err != nil {
		t.Fatal(err)
	}
	return f, d, tgt, action
}

func recordHarm(t *testing.T, f *engine.Factory, d model.Domain, action model.Action) model.LiveOutcome {
	t.Helper()
	pre, post := 10.0, 20.0
	out, err := f.RecordOutcome(owner().ID, engine.OutcomeInput{
		DomainID: d.ID, CaseID: action.CaseID, ActionID: action.ID, Actual: post, PreMetric: &pre, PostMetric: &post, IdempotencyKey: "harm-" + action.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func stateOf(t *testing.T, f *engine.Factory, action model.Action) string {
	t.Helper()
	raw, err := f.Store.Get("action", action.ID)
	if err != nil {
		t.Fatal(err)
	}
	return autonomySprint(raw["state"])
}

func TestAFailedRollbackIsRetriedAndPausesItsType(t *testing.T) {
	f, d, tgt, action := shakyDomain(t, "parcel-retry-1")
	tgt.refuse = true
	out := recordHarm(t, f, d, action)
	if len(out.LoopErrors) != 1 || !strings.Contains(out.LoopErrors[0], "503 from the target") {
		t.Fatalf("the caller was not told: %v", out.LoopErrors)
	}
	status, err := f.OutcomeAutonomyStatus(d.ID)
	if err != nil || len(status.Alerts) != 1 || status.Alerts[0].ActionID != action.ID || status.Trust[0].CanaryPaused == "" {
		t.Fatalf("alerts %+v trust %+v err %v", status.Alerts, status.Trust, err)
	}
	next, _ := authorizedAutonomyAction(t, f, d, "shaky", "parcel-retry-2")
	if _, err := f.Execute(next.ID, nil); err == nil || !strings.Contains(err.Error(), "paused until the rollback") {
		t.Fatalf("a new action ran while the rollback was open: %v", err)
	}

	// It is not tried again before its time.
	if _, err := f.CloseOutcomeLoop(d.ID); err != nil || tgt.undos != 1 {
		t.Fatalf("%d undos, err %v", tgt.undos, err)
	}
	tgt.refuse = false
	f.Clock.(*clock.Frozen).Advance(time.Minute)
	report, err := f.CloseOutcomeLoop(d.ID)
	if err != nil || report.RolledBack != 1 || len(report.Alerts) != 0 || report.Trust[0].CanaryPaused != "" || stateOf(t, f, action) != string(model.ActionUndone) {
		t.Fatalf("%+v err %v", report, err)
	}
	if _, err := f.Execute(next.ID, nil); err != nil {
		t.Fatalf("the pause did not end: %v", err)
	}
}

func TestARollbackThatNeverWorksAsksAPerson(t *testing.T) {
	f, d, tgt, action := shakyDomain(t, "parcel-dead-1")
	tgt.refuse = true
	recordHarm(t, f, d, action)
	for range 10 {
		f.Clock.(*clock.Frozen).Advance(time.Hour)
		if _, err := f.CloseAllOutcomeLoops(); err != nil {
			t.Fatal(err)
		}
	}
	status, err := f.OutcomeAutonomyStatus(d.ID)
	if err != nil || tgt.undos != 6 || len(status.Alerts) != 1 || status.Alerts[0].Kind != "rollback_dead_letter" {
		t.Fatalf("%d undos, alerts %+v, err %v", tgt.undos, status.Alerts, err)
	}
	// A person reverses it, and the loop notices.
	tgt.refuse = false
	if _, err := f.UndoDelivery(action.ID, owner().ID, "by hand"); err != nil {
		t.Fatal(err)
	}
	report, err := f.CloseOutcomeLoop(d.ID)
	if err != nil || len(report.Alerts) != 0 || report.Trust[0].CanaryPaused != "" {
		t.Fatalf("%+v err %v", report, err)
	}
}

func TestAnUnknownRollbackIsReadAndNeverSentBlindly(t *testing.T) {
	for name, tt := range map[string]struct {
		worked, unreadable bool
		undos              int
		state              model.ActionState
	}{
		"it had worked":             {worked: true, undos: 1, state: model.ActionUndone},
		"it had not worked":         {undos: 2, state: model.ActionUndone},
		"the target cannot be read": {worked: true, unreadable: true, undos: 1, state: model.ActionUnknown},
	} {
		t.Run(name, func(t *testing.T) {
			f, d, tgt, action := shakyDomain(t, "parcel-unknown-1")
			tgt.loseReply, tgt.doesIt = true, tt.worked
			recordHarm(t, f, d, action)
			if got := stateOf(t, f, action); got != string(model.ActionUnknown) {
				t.Fatalf("state %s", got)
			}
			tgt.loseReply, tgt.Unreadable = false, tt.unreadable
			f.Clock.(*clock.Frozen).Advance(time.Minute)
			if _, err := f.CloseOutcomeLoop(d.ID); err != nil {
				t.Fatal(err)
			}
			if got := stateOf(t, f, action); tgt.undos != tt.undos || got != string(tt.state) {
				t.Fatalf("%d undos, state %s", tgt.undos, got)
			}
		})
	}
}

func scoreAction(t *testing.T, item string, change func(*engine.OutcomeInput)) (*engine.Factory, model.Domain, model.Action, model.OutcomeScore) {
	t.Helper()
	f, d, _, action := shakyDomain(t, item)
	pre, post, higher := 100.0, 150.0, true
	in := engine.OutcomeInput{DomainID: d.ID, CaseID: action.CaseID, ActionID: action.ID, Actual: post, PreMetric: &pre, PostMetric: &post, HigherIsBetter: &higher, IdempotencyKey: item}
	change(&in)
	if _, err := f.RecordOutcome(owner().ID, in); err != nil {
		t.Fatal(err)
	}
	rows, err := f.Store.Find("outcome_score", "domain_id", d.ID)
	if err != nil || len(rows) != 1 {
		t.Fatalf("%d scores, err %v", len(rows), err)
	}
	score := model.OutcomeScore{ActionResult: fmt.Sprint(rows[0]["action_result"]), Method: fmt.Sprint(rows[0]["method"])}
	score.Score, _ = rows[0]["score"].(float64)
	return f, d, action, score
}

func TestASeasonIsNotAnEffect(t *testing.T) {
	n := func(v float64) *float64 { return &v }
	for name, tt := range map[string]struct {
		change func(*engine.OutcomeInput)
		result string
		undone bool
	}{
		"everyone rose":                {func(in *engine.OutcomeInput) { in.ControlPre, in.ControlPost = n(1000), n(1500) }, model.ActionUnchanged, false},
		"everyone fell":                {func(in *engine.OutcomeInput) { in.PostMetric, in.ControlPre, in.ControlPost = n(50), n(1000), n(500) }, model.ActionUnchanged, false},
		"only the action's group fell": {func(in *engine.OutcomeInput) { in.PostMetric, in.ControlPre, in.ControlPost = n(50), n(1000), n(1000) }, model.ActionDegraded, true},
		"less than the season":         {func(in *engine.OutcomeInput) { in.ControlPre, in.ControlPost = n(1000), n(2000) }, model.ActionDegraded, true},
		"as the counterfactual said":   {func(in *engine.OutcomeInput) { in.Counterfactual = n(150) }, model.ActionUnchanged, false},
		"better than it said":          {func(in *engine.OutcomeInput) { in.Counterfactual = n(120) }, model.ActionImproved, false},
	} {
		t.Run(name, func(t *testing.T) {
			f, _, action, score := scoreAction(t, "parcel-season", tt.change)
			if undone := stateOf(t, f, action) == string(model.ActionUndone); score.ActionResult != tt.result || undone != tt.undone {
				t.Fatalf("%s by %s, undone %v", score.ActionResult, score.Method, undone)
			}
		})
	}
}

func TestAHalfGivenControlGroupIsRefused(t *testing.T) {
	f, d, _, action := shakyDomain(t, "parcel-half")
	one := 1.0
	if _, err := f.RecordOutcome(owner().ID, engine.OutcomeInput{DomainID: d.ID, ActionID: action.ID, Actual: 1.0, ControlPre: &one}); err == nil {
		t.Fatal("a control group without a later value was accepted")
	}
}

func TestAWorseGuardrailBlocksPromotion(t *testing.T) {
	margin, lower, higher := 0.40, 0.30, true
	f, _, action, score := scoreAction(t, "parcel-margin", func(in *engine.OutcomeInput) {
		in.Guardrails = []model.GuardrailReading{{Name: "gross_margin", Pre: &margin, Post: &lower, HigherIsBetter: &higher}}
	})
	if score.ActionResult != model.ActionDegraded || score.Score != 0 || stateOf(t, f, action) != string(model.ActionUndone) {
		t.Fatalf("%+v", score)
	}

	// Four good actions and one that hurt the margin have a mean of 0.8, which
	// alone would promote. So would five good ones with one margin nobody read.
	for name, reading := range map[string]*float64{"worse": &lower, "unknown": nil} {
		t.Run(name, func(t *testing.T) {
			f := openFactory(t)
			d := defineAutonomyParcelDomain(t, f, model.GovernanceAutonomous)
			pre, post := 10.0, 5.0
			for i := range 5 {
				in := engine.OutcomeInput{DomainID: d.ID, FindingType: "price", Actual: post, PreMetric: &pre, PostMetric: &post, ActionID: "", IdempotencyKey: fmt.Sprint("rail-", i), FindingID: ""}
				tgt := internaltarget.NewFake()
				tgt.State = map[string]any{"weight": 2, "metric": 10.0}
				f.RegisterTarget("fake", tgt)
				action, _ := authorizedAutonomyAction(t, f, d, "fake", fmt.Sprint("parcel-rail-", i))
				if _, err := f.Execute(action.ID, nil); err != nil {
					t.Fatal(err)
				}
				in.ActionID, in.CaseID = action.ID, action.CaseID
				if i == 2 {
					in.Guardrails = []model.GuardrailReading{{Name: "gross_margin", Pre: &margin, Post: reading, HigherIsBetter: &higher}}
				}
				if _, err := f.RecordOutcome(owner().ID, in); err != nil {
					t.Fatal(err)
				}
			}
			trust, err := f.ListFindingTypeTrust(d.ID)
			if err != nil || len(trust) != 1 || trust[0].MeanScore < 0.8 || trust[0].Level != model.TrustLevelCanary || trust[0].PendingLevel != "" {
				t.Fatalf("%+v err %v", trust, err)
			}
		})
	}
}

func TestTheLoopReadsItsControlGroupAndGuardrails(t *testing.T) {
	f := openFactory(t)
	d := defineAutonomyParcelDomain(t, f, model.GovernanceAutonomous)
	cfg, higher := autonomyParcelConfig(), true
	cfg.ControlField, cfg.Guardrails = "control", []model.GuardrailConfig{{Field: "margin", HigherIsBetter: &higher}}
	setAutonomy(t, f, d.ID, cfg)
	tgt := internaltarget.NewFake()
	tgt.State = map[string]any{"weight": 2, "metric": 10.0, "control": 100.0}
	f.RegisterTarget("fake", tgt)
	action, _ := authorizedAutonomyAction(t, f, d, "fake", "parcel-auto-control")
	if _, err := f.Execute(action.ID, nil); err == nil || !strings.Contains(err.Error(), "margin") {
		t.Fatalf("an action ran without a guardrail reading: %v", err)
	}
	tgt.State["margin"] = 0.4
	if _, err := f.Execute(action.ID, nil); err != nil {
		t.Fatal(err)
	}
	// The metric doubled for everyone, and the margin cannot be read yet.
	f.Clock.(*clock.Frozen).Advance(time.Hour)
	tgt.State["metric"], tgt.State["control"] = 20.0, 200.0
	delete(tgt.State, "margin")
	if report, err := f.CloseOutcomeLoop(d.ID); err != nil || len(report.Trust) > 0 && report.Trust[0].ScoredOutcomes != 0 {
		t.Fatalf("an unreadable guardrail was scored: %+v err %v", report, err)
	}
	tgt.State["margin"] = 0.4
	report, err := f.CloseOutcomeLoop(d.ID)
	if err != nil || len(report.Trust) != 1 || report.Trust[0].ScoredOutcomes != 1 || report.Trust[0].MeanScore != 0.6 || stateOf(t, f, action) != string(model.ActionConfirmed) {
		t.Fatalf("%+v err %v", report, err)
	}
}

func setAutonomy(t *testing.T, f *engine.Factory, domainID string, cfg model.OutcomeAutonomyConfig) {
	t.Helper()
	raw, err := f.Store.Get("domain", domainID)
	if err != nil {
		t.Fatal(err)
	}
	raw["outcome_autonomy"] = cfg
	if err := f.Store.Put("domain", domainID, raw); err != nil {
		t.Fatal(err)
	}
}

func TestAutonomousDomainsCloseTheLoopByDefault(t *testing.T) {
	for _, tt := range []struct {
		mode     string
		disabled bool
		on       bool
	}{{model.GovernanceAutonomous, false, true}, {model.GovernanceAutonomous, true, false}, {model.GovernanceHybrid, false, false}, {model.GovernanceHumanGoverned, false, false}} {
		f := openFactory(t)
		d := defineAutonomyDomain(t, f, tt.mode)
		setAutonomy(t, f, d.ID, model.OutcomeAutonomyConfig{Disabled: tt.disabled})
		scoreForecasts(t, f, d.ID, 1, 100, "default-")
		trust, err := f.ListFindingTypeTrust(d.ID)
		if err != nil || (len(trust) == 1) != tt.on {
			t.Fatalf("%s, disabled %v: %+v err %v", tt.mode, tt.disabled, trust, err)
		}
	}
}

func TestACanaryNeedsAnExplicitDirection(t *testing.T) {
	f := openFactory(t)
	d := defineAutonomyParcelDomain(t, f, model.GovernanceAutonomous)
	setAutonomy(t, f, d.ID, model.OutcomeAutonomyConfig{})
	tgt := internaltarget.NewFake()
	tgt.State = map[string]any{"weight": 2, "metric": 10.0}
	f.RegisterTarget("fake", tgt)
	// An agent sends this one, so it is a canary.
	action, _ := authorizedAutonomyAction(t, f, d, "fake", "parcel-agent")
	raw, err := f.Store.Get("action", action.ID)
	if err != nil {
		t.Fatal(err)
	}
	auth, err := f.Store.Get("authorization", fmt.Sprint(raw["authorization_id"]))
	if err != nil {
		t.Fatal(err)
	}
	auth["actor_id"] = "agent:worker"
	if err := f.Store.Put("authorization", fmt.Sprint(auth["id"]), auth); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Execute(action.ID, nil); err == nil || !strings.Contains(err.Error(), "higher_is_better") {
		t.Fatalf("a canary ran without a metric direction: %v", err)
	}
	// A person authorized this one, and the domain set nothing up, so it is theirs.
	own, _ := authorizedAutonomyAction(t, f, d, "fake", "parcel-person")
	if _, err := f.Execute(own.ID, nil); err != nil {
		t.Fatal(err)
	}
	lower := false
	setAutonomy(t, f, d.ID, model.OutcomeAutonomyConfig{HigherIsBetter: &lower})
	if _, err := f.Execute(action.ID, nil); err != nil {
		t.Fatalf("a canary with a direction was refused: %v", err)
	}
}
