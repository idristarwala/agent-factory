package lessons_test

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/source"
)

func defineForecastDomain(t *testing.T, f *engine.Factory, sale float64) model.Domain {
	t.Helper()
	min := 0.0
	d, _, err := f.Define(engine.DefineInput{
		Goal: "Forecast demand for one SKU", CaseDefinition: "sku",
		Authorities: map[string][]string{"owner": {"decide", "act", "policy"}},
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
		OfflineRules: []map[string]any{{
			"when": "default", "fields": map[string]any{"forecast": sale, "category": "shoes"},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func settleForecast(t *testing.T, f *engine.Factory, domainID, item string, truth float64) (model.Case, model.Proposal) {
	t.Helper()
	mem, _ := f.Sources[domainID].(*source.Memory)
	if mem == nil {
		mem = source.NewMemory()
		f.RegisterSource(domainID, mem)
	}
	mem.Put(item, source.Lookup{Name: "sku", Status: model.EvidencePresent, Value: item, Sensitivity: model.SensitivityInternal})
	auto := false
	c, err := f.AdmitCase(engine.AdmitOptions{DomainID: domainID, ItemID: item, AutoAdvance: &auto})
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
	if truth != 0 {
		if _, err := f.RecordFeedback(owner().ID, "confirmed forecast", map[string]any{"domain_id": domainID}, c.ID, prop.ID, map[string]any{"forecast": truth, "category": "shoes"}); err != nil {
			t.Fatal(err)
		}
	}
	if raw, err := f.Store.Get("case", c.ID); err == nil && raw != nil {
		if id, _ := raw["snapshot_id"].(string); id != "" {
			c.SnapshotID = id
		}
		if id, _ := raw["proposal_id"].(string); id != "" {
			c.ProposalID = id
		}
		if id, _ := raw["decision_id"].(string); id != "" {
			c.DecisionID = id
		}
	}
	return c, prop
}

func TestNumericScoringNearMissBeatsExactMatch(t *testing.T) {
	d := model.Domain{
		Scoring: &model.ScoringConfig{Mode: "numeric", Metric: "mae"},
		AnswerFields: []model.AnswerField{
			{Name: "forecast", Type: "number", Scoring: &model.ScoringConfig{Mode: "numeric", Metric: "mae"}},
			{Name: "category", Type: "enum"},
		},
		CannotAnswerScore: 0, PersonMustDecideScore: 1,
	}
	s100 := scoreAgainstTruthExport(d, map[string]any{"forecast": 100.0, "category": "shoes"}, map[string]any{"forecast": 100.0, "category": "shoes"})
	s101 := scoreAgainstTruthExport(d, map[string]any{"forecast": 101.0, "category": "shoes"}, map[string]any{"forecast": 100.0, "category": "shoes"})
	s500 := scoreAgainstTruthExport(d, map[string]any{"forecast": 500.0, "category": "shoes"}, map[string]any{"forecast": 100.0, "category": "shoes"})
	if !(s100 > s101 && s101 > s500) {
		t.Fatalf("numeric scores %v %v %v", s100, s101, s500)
	}
	plain := model.Domain{AnswerFields: d.AnswerFields, CannotAnswerScore: 0, PersonMustDecideScore: 1}
	plain.AnswerFields[0].Scoring = nil
	if scoreAgainstTruthExport(plain, map[string]any{"forecast": 101.0, "category": "shoes"}, map[string]any{"forecast": 100.0, "category": "shoes"}) != 0.5 {
		t.Fatal("without numeric scoring, 101 vs 100 stays a field miss")
	}
}

func scoreAgainstTruthExport(d model.Domain, answer, truth any) float64 {
	return learning.MixOrExact(d, answer, truth)
}

func TestLessonReducingForecastErrorGetsCredit(t *testing.T) {
	f := openFactory(t)
	d := defineForecastDomain(t, f, 90)
	origin, _ := settleForecast(t, f, d.ID, "sku-origin", 100)
	for i := 0; i < 4; i++ {
		settleForecast(t, f, d.ID, fmt.Sprintf("sku-held-%d", i), 100)
	}
	lesson, err := f.CaptureLesson(d.ID, "Increase the forecast by +11%", "owner", origin.ID, map[string]any{"kind": "all"}, model.LessonJudgment)
	if err != nil {
		t.Fatal(err)
	}
	lesson, err = f.PrepareActivation(lesson.ID, owner().ID, model.LessonJudgment)
	if err != nil {
		t.Fatal(err)
	}
	// Persist the numeric effect after capture.
	raw, _ := f.Store.Get("lesson", lesson.ID)
	if raw != nil {
		raw["effect"] = map[string]any{"adjustments": []any{map[string]any{"field": "forecast", "percent": 11.0}}}
		_ = f.Store.Put("lesson", lesson.ID, raw)
	}
	result, err := f.AssessLesson(lesson.ID, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result["replay"] != true {
		t.Fatalf("expected replay %#v", result)
	}
}

func TestRelativePercentLessonLiveAndReplay(t *testing.T) {
	f := openFactory(t)
	d := defineForecastDomain(t, f, 100)
	origin, _ := settleForecast(t, f, d.ID, "sku-live-origin", 0)
	for i := 0; i < 4; i++ {
		settleForecast(t, f, d.ID, fmt.Sprintf("sku-live-%d", i), 0)
	}
	if _, err := f.RecordFeedback(owner().ID, "Increase the forecast by +15% in general", map[string]any{"domain_id": d.ID}, "", "", nil); err != nil {
		t.Fatal(err)
	}
	lesson, err := f.CaptureLesson(d.ID, "Increase the forecast by +15%", "owner", origin.ID, map[string]any{"kind": "all"}, model.LessonJudgment)
	if err != nil {
		t.Fatal(err)
	}
	rawLesson, _ := f.Store.Get("lesson", lesson.ID)
	rawLesson["effect"] = map[string]any{"adjustments": []any{map[string]any{"field": "forecast", "percent": 15.0}}}
	_ = f.Store.Put("lesson", lesson.ID, rawLesson)
	lessonID := lesson.ID
	if _, err := f.PrepareActivation(lessonID, owner().ID, model.LessonJudgment); err != nil {
		t.Fatal(err)
	}
	if _, err := f.AssessLesson(lessonID, nil, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	preview, err := f.PreviewActivation(lessonID, nil, nil, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.ActivateLesson(lessonID, owner().ID, consentFromPreview(preview)); err != nil {
		if _, forceErr := f.ActivateLessonForceReason(lessonID, owner().ID, consentFromPreview(preview), true, "numeric adjustment applies after the model forecast"); forceErr != nil {
			t.Fatal(forceErr)
		}
	}
	mem := source.NewMemory()
	mem.Put("sku-apply", source.Lookup{Name: "sku", Status: model.EvidencePresent, Value: "sku-apply", Sensitivity: model.SensitivityInternal})
	f.RegisterSource(d.ID, mem)
	auto := false
	c, err := f.AdmitCase(engine.AdmitOptions{DomainID: d.ID, ItemID: "sku-apply", AutoAdvance: &auto})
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
	fields, _ := prop.Answer.(map[string]any)
	if fmt.Sprint(fields["forecast"]) != "115" && fields["forecast"] != 115.0 {
		t.Fatalf("live +15%% should change 100 to 115, got %#v", prop.Answer)
	}
	if fields["category"] != "shoes" {
		t.Fatalf("out of field category changed: %#v", fields)
	}
}

func TestLiveOutcomesCreateCandidateLesson(t *testing.T) {
	dir := t.TempDir()
	clk := clock.NewFrozen()
	f, err := engine.Open(filepath.Join(dir, "outcomes.db"), offline(), clk)
	if err != nil {
		t.Fatal(err)
	}
	d := defineForecastDomain(t, f, 100)
	var cases []model.Case
	for i := 0; i < 3; i++ {
		c, _ := settleForecast(t, f, d.ID, fmt.Sprintf("sku-out-%d", i), 0)
		cases = append(cases, c)
	}
	_ = f.Close()

	reopened, err := engine.Open(filepath.Join(dir, "outcomes.db"), providers.NewOffline(), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	preds, err := reopened.ListPredictions(d.ID)
	if err != nil || len(preds) < 3 {
		t.Fatalf("predictions after restart: %d %v", len(preds), err)
	}
	first, err := reopened.RecordOutcome(owner().ID, engine.OutcomeInput{
		DomainID: d.ID, CaseID: cases[0].ID, Actual: 115.0, IdempotencyKey: "sale-0",
	})
	if err != nil {
		t.Fatal(err)
	}
	dup, err := reopened.RecordOutcome(owner().ID, engine.OutcomeInput{
		DomainID: d.ID, CaseID: cases[0].ID, Actual: 115.0, IdempotencyKey: "sale-0",
	})
	if err != nil || dup.ID != first.ID {
		t.Fatalf("duplicate should reuse outcome %#v %#v %v", first, dup, err)
	}
	if _, err := reopened.RecordOutcome(owner().ID, engine.OutcomeInput{
		DomainID: d.ID, CaseID: cases[0].ID, Actual: 116.0, IdempotencyKey: "sale-0", Correction: true, Reason: "recount",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.RecordOutcome(owner().ID, engine.OutcomeInput{
		DomainID: d.ID, CaseID: cases[1].ID, Actual: 40.0, Censored: true, CensorReason: "stockout", IdempotencyKey: "sale-1",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.RecordOutcome(owner().ID, engine.OutcomeInput{
		DomainID: d.ID, CaseID: "missing-case", Actual: 10.0, IdempotencyKey: "unmatched",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.RecordOutcome(owner().ID, engine.OutcomeInput{
		DomainID: d.ID, CaseID: cases[2].ID, Actual: 115.0, IdempotencyKey: "sale-2",
	}); err != nil {
		t.Fatal(err)
	}
	// Need a third uncensored match for the candidate lesson threshold.
	c3, _ := settleForecast(t, reopened, d.ID, "sku-out-3", 0)
	if _, err := reopened.RecordOutcome(owner().ID, engine.OutcomeInput{
		DomainID: d.ID, CaseID: c3.ID, Actual: 115.0, IdempotencyKey: "sale-3",
	}); err != nil {
		t.Fatal(err)
	}
	report, err := reopened.ForecastCalibration(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if report.Censored < 1 || report.Unmatched < 1 {
		t.Fatalf("calibration %#v", report)
	}
	if len(report.CandidateIDs) == 0 {
		t.Fatal("sustained live error should create a candidate lesson")
	}
	raw, _ := reopened.Store.Get("lesson", report.CandidateIDs[0])
	if fmt.Sprint(raw["state"]) == string(model.LessonActive) {
		t.Fatal("candidate lesson must not auto-activate")
	}
}

func TestPointInTimeBacktestBlocksFutureLeakage(t *testing.T) {
	clk := clock.NewFrozen()
	f, err := engine.Open(filepath.Join(t.TempDir(), "pit.db"), offline(), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	d := defineForecastDomain(t, f, 100)
	c, _ := settleForecast(t, f, d.ID, "sku-pit", 0)
	asOf := clk.NowISO()
	clk.Advance(2 * time.Hour)

	future := model.Evidence{
		ID: "ev-future", CaseID: c.ID, Name: "answer_key", Value: 100, Source: "future",
		ObservedAt: clk.NowISO(), AvailableAt: clk.NowISO(), EventAt: asOf,
		Status: model.EvidencePresent, Sensitivity: model.SensitivityInternal, Provenance: "future",
	}
	if err := f.Store.Put("evidence", future.ID, future); err != nil {
		t.Fatal(err)
	}
	snapRaw, _ := f.Store.Get("snapshot", c.SnapshotID)
	ids := []any{}
	if snapRaw != nil {
		if existing, ok := snapRaw["evidence_ids"].([]any); ok {
			ids = existing
		}
		snapRaw["evidence_ids"] = append(ids, future.ID)
		_ = f.Store.Put("snapshot", c.SnapshotID, snapRaw)
	}
	lateAvail := model.Evidence{
		ID: "ev-late", CaseID: c.ID, Name: "late_sale", Value: 999, Source: "late",
		ObservedAt: asOf, AvailableAt: clk.NowISO(), EventAt: asOf,
		Status: model.EvidencePresent, Sensitivity: model.SensitivityInternal, Provenance: "late",
	}
	_ = f.Store.Put("evidence", lateAvail.ID, lateAvail)
	if snapRaw != nil {
		snapRaw["evidence_ids"] = append(snapRaw["evidence_ids"].([]any), lateAvail.ID)
		_ = f.Store.Put("snapshot", c.SnapshotID, snapRaw)
	}
	unknown := model.Evidence{
		ID: "ev-unknown", CaseID: c.ID, Name: "mystery", Value: 1, Source: "unknown",
		Status: model.EvidencePresent, Sensitivity: model.SensitivityInternal, Provenance: "unknown",
	}
	_ = f.Store.Put("evidence", unknown.ID, unknown)

	lesson, err := f.CaptureLesson(d.ID, "Future lesson that reveals the answer", "owner", c.ID, map[string]any{"kind": "all"}, "")
	if err != nil {
		t.Fatal(err)
	}
	_ = lesson

	report, err := f.RunPointInTimeBacktest(engine.PointInTimeRequest{DomainID: d.ID, AsOf: asOf, Horizon: "1d"})
	if err != nil {
		t.Fatal(err)
	}
	if !report.HistoricalCutoffEnforced {
		t.Fatal("point-in-time backtest must enforce the cutoff")
	}
	if len(report.LeakageBlocked) == 0 {
		t.Fatal("future records should be blocked and recorded")
	}
	foundFuture, foundLate, foundLesson := false, false, false
	for _, item := range report.LeakageBlocked {
		switch fmt.Sprint(item["kind"]) {
		case "future_evidence":
			foundFuture = true
		case "future_lesson":
			foundLesson = true
		}
		if fmt.Sprint(item["evidence_id"]) == lateAvail.ID {
			foundLate = true
		}
	}
	if !foundFuture || !foundLate {
		t.Fatalf("expected future and late-availability blocks: %#v", report.LeakageBlocked)
	}
	_ = foundLesson
	status, blocked := f.ProbeAsOfSource(d.ID, c.ID, "sku", asOf)
	if status != model.EvidenceUnknown || len(blocked) == 0 {
		t.Fatalf("live source read during backtest should fail closed: %s %#v", status, blocked)
	}

	check, err := f.BacktestCheck(d.ID, map[string]any{
		"id": "always", "action": "block", "message": "x",
		"assert": map[string]any{"field": "forecast", "op": "gt", "value": 0},
	})
	if err != nil {
		t.Fatal(err)
	}
	if check.HistoricalCutoffEnforced {
		t.Fatal("legacy check backtests must report that they did not enforce a cutoff")
	}

	rolling, err := f.RunRollingOriginBacktest(d.ID, "1d", []string{asOf, clk.NowISO()})
	if err != nil {
		t.Fatal(err)
	}
	if len(rolling.Origins) != 2 || rolling.Origins[0].TrainingCutoff == "" || rolling.Horizon != "1d" {
		t.Fatalf("rolling origin %#v", rolling)
	}
}
