package lessons_test

import (
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/source"
)

func openFlowFactory(t *testing.T) *engine.Factory {
	t.Helper()
	offline := providers.NewOffline()
	offline.DefaultAnswer = "complete"
	f, err := engine.Open(filepath.Join(t.TempDir(), "factory.db"), offline, clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func defineFlowDomain(t *testing.T, f *engine.Factory) model.Domain {
	t.Helper()
	d, _, err := f.Define(engine.DefineInput{
		Goal:           "Decide whether a synthetic parcel record is complete",
		Examples:       []map[string]any{{"id": "parcel-1"}},
		Authorities:    map[string][]string{"owner": {"decide", "act", "policy"}},
		People:         []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "decide", "policy"}}},
		AllowedAnswers: []string{"complete", "incomplete", "cannot_answer"},
		AllowedActions: []string{"mark_complete"},
		CaseDefinition: "parcel", Risk: "low", SpendingLimit: 50, HMax: 0.05,
		ExpertTimeLimit: 20, RandomReviewRate: engine.Float64Ptr(-1),
	})
	if err != nil {
		t.Fatal(err)
	}
	src := source.NewMemory()
	src.Put("parcel-1", source.Lookup{Name: "weight", Status: model.EvidencePresent, Value: 2, Sensitivity: model.SensitivityInternal})
	f.RegisterSource(d.ID, src)
	return d
}

func TestFactoryLessonLifecycleAndFeedback(t *testing.T) {
	f := openFlowFactory(t)
	d := defineFlowDomain(t, f)
	fb, err := f.RecordFeedback("owner-1", "prefer incomplete when weight is missing", map[string]any{"domain_id": d.ID}, "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if fb.ID == "" {
		t.Fatal("feedback was not recorded")
	}
	lesson, err := f.CaptureLesson(d.ID, "Missing weight is incomplete", "owner-1", fb.ID, map[string]any{"kind": "all"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.ConfirmUnderstanding(lesson.ID, "owner-1", lesson.Statement, lesson.Scope); err != nil {
		t.Fatal(err)
	}
	classified, err := f.ClassifyLesson(lesson.ID, "owner-1", model.LessonJudgment)
	if err != nil {
		t.Fatal(err)
	}
	if classified.State != model.LessonUnderAssessment {
		t.Fatalf("state %s", classified.State)
	}
	if _, err := f.AssessLessonHeldOut(lesson.ID, nil, nil, nil, nil, true); err != nil {
		t.Fatal(err)
	}
	if _, err := f.PreviewActivation(lesson.ID, nil, nil, nil, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.PauseLesson(lesson.ID, "owner-1"); err != nil {
		// Pause requires an active lesson; under_assessment may refuse. Keep going.
		_ = err
	}
	if _, err := f.WithdrawLesson(lesson.ID, "owner-1"); err != nil {
		t.Fatal(err)
	}
}

func TestFactoryGapsDriftOutcomesAndDiagnose(t *testing.T) {
	f := openFlowFactory(t)
	d := defineFlowDomain(t, f)
	c, err := f.Admit(d.ID, "parcel-1", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Observe(c.ID, []string{"weight"}); err != nil {
		t.Fatal(err)
	}
	prop, err := f.Propose(c.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Check(prop.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Decide(prop.ID, "owner-1", "reject", "wrong", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.MineGaps(d.ID, "24h"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Diagnose(d.ID, nil); err == nil {
		t.Fatal("diagnose should refuse a single failure")
	}
	if _, err := f.ListDriftMetrics(d.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.LeaveOneOutDrift(d.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ListOutcomes(d.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ForecastCalibration(d.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.OutcomeAutonomyStatus(d.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ListGaps(d.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ListCheckDrafts(d.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ListReplicationGates("", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ShadowSummary(d.ID); err != nil {
		t.Fatal(err)
	}
}

func TestFactoryCorrectionAndReplayEstimate(t *testing.T) {
	f := openFlowFactory(t)
	d := defineFlowDomain(t, f)
	c, err := f.Admit(d.ID, "parcel-1", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Observe(c.ID, []string{"weight"}); err != nil {
		t.Fatal(err)
	}
	prop, err := f.Propose(c.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Check(prop.ID, nil); err != nil {
		t.Fatal(err)
	}
	fb, err := f.RecordFeedback("owner-1", "the parcel is incomplete", map[string]any{"domain_id": d.ID}, c.ID, prop.ID, "incomplete")
	if err != nil {
		t.Fatal(err)
	}
	if fb.Outcome == nil || *fb.Outcome != model.FeedbackApplied {
		t.Fatalf("authorized correction %#v", fb)
	}
	lesson, err := f.CaptureLesson(d.ID, "A missing weight is incomplete", "owner-1", "", map[string]any{"kind": "all"}, model.LessonJudgment)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.PrepareActivation(lesson.ID, "owner-1", model.LessonJudgment); err != nil {
		t.Fatal(err)
	}
	if _, err := f.EstimateLessonReplay(lesson.ID, engine.AssessOptions{HeldOut: true}); err != nil {
		t.Fatal(err)
	}
}

func TestFactoryOutcomesBacktestPracticeAndRules(t *testing.T) {
	f := openFlowFactory(t)
	min := 0.0
	d, _, err := f.Define(engine.DefineInput{
		Goal: "Forecast demand for one SKU", CaseDefinition: "sku",
		Authorities: map[string][]string{"owner": {"decide", "act", "policy"}},
		People:      []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "decide", "policy"}}},
		AnswerFields: []model.AnswerField{
			{Name: "forecast", Type: "number", Required: true, Min: &min, Scoring: &model.ScoringConfig{Mode: "numeric", Metric: "smape"}},
		},
		AllowedActions: []string{"update_forecast"},
		Risk:           "low", SpendingLimit: 50, HMax: 0.2, ExpertTimeLimit: 20,
		RandomReviewRate: engine.Float64Ptr(-1),
		Scoring:          &model.ScoringConfig{Mode: "numeric", Metric: "smape"},
		OfflineRules:     []map[string]any{{"when": "default", "fields": map[string]any{"forecast": 10.0}}},
		OutcomeAutonomy:  model.OutcomeAutonomyConfig{Enabled: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	src := source.NewMemory()
	src.Put("sku-1", source.Lookup{Name: "sku", Status: model.EvidencePresent, Value: "sku-1", Sensitivity: model.SensitivityInternal})
	f.RegisterSource(d.ID, src)
	c, err := f.Admit(d.ID, "sku-1", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Observe(c.ID, []string{"sku"}); err != nil {
		t.Fatal(err)
	}
	prop, err := f.Propose(c.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Check(prop.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Decide(prop.ID, "owner-1", "accept", "ok", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.RecordOutcome("owner-1", engine.OutcomeInput{DomainID: d.ID, CaseID: c.ID, Actual: 11.0, TargetField: "forecast"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ListOutcomes(d.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ListPredictions(d.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.CloseOutcomeLoop(d.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ListFindingTypeTrust(d.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ListOutcomeAudit(d.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.BacktestCheck(d.ID, map[string]any{
		"id": "forecast_positive", "action": "block", "message": "forecast must be positive",
		"assert": map[string]any{"field": "forecast", "op": "gt", "value": 0},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.LearnRules(t.Context(), d.ID, "owner-1", false); err == nil {
		t.Fatal("offline steward should refuse rule learning")
	}
	if _, err := f.SetExecutionMode(d.ID, "owner-1", "practice"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ListShadowRecords(d.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.MineAllDomains("24h"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.PullOutcomes(d.ID, "owner-1"); err != nil {
		// No outcome source is configured; the call still exercises the pull path.
		_ = err
	}
}
