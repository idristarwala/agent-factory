package engine

import (
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/source"
)

// OutcomeInput is one realized actual submitted by an operator or pulled from a source.
type OutcomeInput struct {
	DomainID        string   `json:"domain_id"`
	CaseID          string   `json:"case_id"`
	PredictionID    string   `json:"prediction_id"`
	TargetField     string   `json:"target_field"`
	Actual          any      `json:"actual"`
	Observed        any      `json:"observed"`
	Censored        bool     `json:"censored"`
	CensorReason    string   `json:"censor_reason"`
	ObservedAt      string   `json:"observed_at"`
	AvailableAt     string   `json:"available_at"`
	IdempotencyKey  string   `json:"idempotency_key"`
	Correction      bool     `json:"correction"`
	Reason          string   `json:"reason"`
	FindingID       string   `json:"finding_id"`
	FindingType     string   `json:"finding_type"`
	FindingClaim    string   `json:"finding_claim"`
	ActionID        string   `json:"action_id"`
	PreMetric       *float64 `json:"pre_metric"`
	PostMetric      *float64 `json:"post_metric"`
	HigherIsBetter  *bool    `json:"higher_is_better"`
	ModelName       string   `json:"model_name"`
	VerificationIDs []string `json:"verification_ids"`
}

func (f *Factory) recordLivePrediction(d model.Domain, c model.Case, prop model.Proposal, raw any) {
	pred := model.LivePrediction{
		ID: ids.New("prd"), DomainID: d.ID, CaseID: c.ID, ProposalID: prop.ID,
		Predicted: prop.Answer, RawPredicted: raw, LessonIDs: append([]string{}, prop.LessonIDs...),
		ConfigurationID: prop.ConfigurationID, CreatedAt: f.Clock.NowISO(),
	}
	if domainHasFields(d) {
		for _, field := range d.AnswerFields {
			if strings.EqualFold(field.Type, "number") {
				pred.TargetField = field.Name
				break
			}
		}
	}
	if modelName := f.forecastModelForCase(c.ID); modelName != "" {
		pred.ModelName = modelName
		pred.Metrics = map[string]any{"model": modelName}
	} else if !f.liveWorker() {
		pred.ModelName = "go-fallback"
		pred.Metrics = map[string]any{"model": "go-fallback"}
	}
	_ = f.save("live_prediction", pred.ID, pred)
}

// RecordOutcome ingests one realized actual and joins it to a live prediction.
func (f *Factory) RecordOutcome(actorID string, in OutcomeInput) (model.LiveOutcome, error) {
	if actorID != "" {
		if _, err := f.person(actorID); err != nil {
			return model.LiveOutcome{}, f.refuse("Outcome", "unknown actor")
		}
	}
	actual := in.Actual
	if actual == nil {
		actual = in.Observed
	}
	if actual == nil && !in.Censored {
		return model.LiveOutcome{}, f.refuse("Outcome", "an actual value is required")
	}
	if in.DomainID == "" && in.CaseID != "" {
		if c, err := f.getCase(in.CaseID); err == nil {
			in.DomainID = c.DomainID
		}
	}
	if in.DomainID == "" {
		return model.LiveOutcome{}, f.refuse("Outcome", "domain_id is required")
	}
	if _, err := f.getDomain(in.DomainID); err != nil {
		return model.LiveOutcome{}, err
	}
	if err := f.refuseForeignOutcomeLinks(in); err != nil {
		return model.LiveOutcome{}, err
	}
	if in.IdempotencyKey != "" {
		if existing, ok := f.findOutcomeByKey(in.DomainID, in.IdempotencyKey); ok && !in.Correction {
			return existing, nil
		}
	}
	pred, matched := f.matchPrediction(in)
	now := f.Clock.NowISO()
	observedAt := first(in.ObservedAt, now)
	out := model.LiveOutcome{
		ID: ids.New("out"), DomainID: in.DomainID, CaseID: first(in.CaseID, pred.CaseID),
		PredictionID: first(in.PredictionID, pred.ID), TargetField: first(in.TargetField, pred.TargetField),
		Actual: actual, Censored: in.Censored, CensorReason: in.CensorReason,
		ObservedAt: observedAt, AvailableAt: first(in.AvailableAt, observedAt),
		IdempotencyKey: in.IdempotencyKey, Revision: 1, ActorID: actorID, CreatedAt: now,
		Unmatched: !matched, FindingID: in.FindingID, FindingType: in.FindingType, FindingClaim: in.FindingClaim,
		ActionID: in.ActionID, PreMetric: in.PreMetric, PostMetric: in.PostMetric, HigherIsBetter: in.HigherIsBetter,
		ModelName: in.ModelName, VerificationIDs: append([]string{}, in.VerificationIDs...),
	}
	if pred.ExpectedObserveAt != "" && stampAfter(observedAt, pred.ExpectedObserveAt) {
		out.Late = true
	}
	if matched && in.Correction && pred.MatchedOutcomeID != "" {
		if prev, err := f.getOutcome(pred.MatchedOutcomeID); err == nil {
			out.Revision = prev.Revision + 1
			out.PreviousID = prev.ID
			rev := model.OutcomeRevision{
				ID: ids.New("orv"), OutcomeID: prev.ID, Previous: prev.Actual, Corrected: actual,
				ActorID: actorID, Reason: first(in.Reason, "corrected actual"), CreatedAt: now,
			}
			_ = f.save("outcome_revision", rev.ID, rev)
		}
	}
	if matched && !in.Censored {
		d, _ := f.getDomain(in.DomainID)
		score, metrics := f.scorePrediction(d, pred, actual, in.TargetField)
		out.Score = &score
		out.Metrics = metrics
		pred.MatchedOutcomeID = out.ID
		pred.Score = &score
		pred.Metrics = metrics
		_ = f.save("live_prediction", pred.ID, pred)
	}
	if err := f.save("live_outcome", out.ID, out); err != nil {
		return model.LiveOutcome{}, err
	}
	f.event("live_outcome", map[string]any{
		"id": out.ID, "domain_id": out.DomainID, "prediction_id": out.PredictionID,
		"censored": out.Censored, "unmatched": out.Unmatched, "revision": out.Revision,
	})
	if matched && !in.Censored {
		_, _ = f.maybeCaptureOutcomeLesson(in.DomainID)
	}
	if d, err := f.getDomain(in.DomainID); err == nil {
		f.closeOutcomeAfterRecord(d, in, out, pred, matched)
	}
	return out, nil
}

// RecordOutcomeBatch ingests many actuals. Duplicates stay idempotent.
func (f *Factory) RecordOutcomeBatch(actorID string, items []OutcomeInput) ([]model.LiveOutcome, error) {
	out := make([]model.LiveOutcome, 0, len(items))
	for _, item := range items {
		rec, err := f.RecordOutcome(actorID, item)
		if err != nil {
			return out, err
		}
		out = append(out, rec)
	}
	return out, nil
}

func (f *Factory) ListOutcomes(domainID string) ([]model.LiveOutcome, error) {
	rows, err := f.listKind("live_outcome")
	if err != nil {
		return nil, err
	}
	out := make([]model.LiveOutcome, 0, len(rows))
	for _, raw := range rows {
		item, err := decode[model.LiveOutcome](raw)
		if err != nil {
			continue
		}
		if domainID != "" && item.DomainID != domainID {
			continue
		}
		out = append(out, item)
	}
	return out, nil
}

func (f *Factory) ListPredictions(domainID string) ([]model.LivePrediction, error) {
	rows, err := f.listKind("live_prediction")
	if err != nil {
		return nil, err
	}
	out := make([]model.LivePrediction, 0, len(rows))
	for _, raw := range rows {
		item, err := decode[model.LivePrediction](raw)
		if err != nil {
			continue
		}
		if domainID != "" && item.DomainID != domainID {
			continue
		}
		out = append(out, item)
	}
	return out, nil
}

func (f *Factory) ForecastCalibration(domainID string) (model.LiveCalibrationReport, error) {
	report := model.LiveCalibrationReport{DomainID: domainID, Metrics: map[string]float64{}}
	outcomes, err := f.ListOutcomes(domainID)
	if err != nil {
		return report, err
	}
	var forecasts, actuals []float64
	var scoreSum float64
	scored := 0
	for _, item := range outcomes {
		if item.Unmatched {
			report.Unmatched++
			continue
		}
		if item.Censored {
			report.Censored++
			continue
		}
		report.Matched++
		if item.Score != nil {
			scoreSum += *item.Score
			scored++
		}
		if fcast, ok := learning.ParseScoreNumber(f.predictionValue(item)); ok {
			if actual, aok := learning.ParseScoreNumber(item.Actual); aok {
				forecasts = append(forecasts, fcast)
				actuals = append(actuals, actual)
			}
		}
	}
	if scored > 0 {
		report.MeanScore = scoreSum / float64(scored)
	}
	d, _ := f.getDomain(domainID)
	report.Metrics = learning.AggregateNumeric(forecasts, actuals, learning.ResolveScoreSpec(d, ""))
	lessons, _ := f.Store.Find("lesson", "domain_id", domainID)
	for _, raw := range lessons {
		lesson, err := decode[model.Lesson](raw)
		if err != nil {
			continue
		}
		if lesson.Provenance == "live_outcome" && lesson.State == model.LessonCaptured {
			report.CandidateIDs = append(report.CandidateIDs, lesson.ID)
		}
	}
	return report, nil
}

func (f *Factory) predictionForOutcome(out model.LiveOutcome) (model.LivePrediction, bool) {
	if out.PredictionID == "" {
		return model.LivePrediction{}, false
	}
	raw, _ := f.Store.Get("live_prediction", out.PredictionID)
	if raw == nil {
		return model.LivePrediction{}, false
	}
	pred, err := decode[model.LivePrediction](raw)
	if err != nil {
		return model.LivePrediction{}, false
	}
	return pred, true
}

func (f *Factory) predictionValue(out model.LiveOutcome) any {
	if out.PredictionID == "" {
		return nil
	}
	raw, _ := f.Store.Get("live_prediction", out.PredictionID)
	if raw == nil {
		return nil
	}
	pred, err := decode[model.LivePrediction](raw)
	if err != nil {
		return nil
	}
	if out.TargetField != "" {
		if m, ok := pred.Predicted.(map[string]any); ok {
			return m[out.TargetField]
		}
	}
	return pred.Predicted
}

func (f *Factory) rawPredictionValue(out model.LiveOutcome, pred model.LivePrediction) any {
	raw := pred.RawPredicted
	if raw == nil {
		raw = pred.Predicted
	}
	target := out.TargetField
	if target == "" {
		target = pred.TargetField
	}
	if target != "" {
		if m, ok := raw.(map[string]any); ok {
			return m[target]
		}
	}
	return raw
}

func (f *Factory) scorePrediction(d model.Domain, pred model.LivePrediction, actual any, field string) (float64, map[string]any) {
	target := field
	if target == "" {
		target = pred.TargetField
	}
	predicted := pred.Predicted
	actualValue := actual
	if target != "" {
		if m, ok := pred.Predicted.(map[string]any); ok {
			predicted = m[target]
		}
		if m, ok := actual.(map[string]any); ok {
			actualValue = m[target]
		}
	}
	spec := learning.ResolveScoreSpec(d, target)
	if spec.Mode != learning.ScoreModeNumeric {
		spec.Mode = learning.ScoreModeNumeric
		spec.Metric = learning.MetricSMAPE
	}
	got := learning.ScoreNumeric(predicted, actualValue, spec)
	return got.Score, map[string]any{"metric": got.Metric, "error": got.Error, "abs_error": got.AbsError, "metrics": got.Metrics}
}

func (f *Factory) refuseForeignOutcomeLinks(in OutcomeInput) error {
	if in.ActionID != "" {
		action, err := f.getAction(in.ActionID)
		if err != nil {
			return f.refuse("Outcome", "unknown action_id")
		}
		if action.DomainID != in.DomainID {
			return f.refuse("Outcome", "action_id belongs to another domain")
		}
	}
	if in.FindingID != "" {
		raw, err := f.Store.Get("finding", in.FindingID)
		if err != nil {
			return err
		}
		if raw == nil {
			return f.refuse("Outcome", "unknown finding_id")
		}
		finding, err := decode[model.FindingSubmission](raw)
		if err != nil {
			return err
		}
		if finding.DomainID != in.DomainID {
			return f.refuse("Outcome", "finding_id belongs to another domain")
		}
	}
	if in.PredictionID != "" {
		raw, _ := f.Store.Get("live_prediction", in.PredictionID)
		if raw != nil {
			pred, err := decode[model.LivePrediction](raw)
			if err == nil && pred.ID != "" && pred.DomainID != in.DomainID {
				return f.refuse("Outcome", "prediction_id belongs to another domain")
			}
		}
	}
	return nil
}

func (f *Factory) matchPrediction(in OutcomeInput) (model.LivePrediction, bool) {
	if in.PredictionID != "" {
		raw, _ := f.Store.Get("live_prediction", in.PredictionID)
		if raw != nil {
			pred, err := decode[model.LivePrediction](raw)
			if err == nil && pred.ID != "" && pred.DomainID == in.DomainID {
				return pred, true
			}
		}
	}
	preds, _ := f.ListPredictions(in.DomainID)
	var best model.LivePrediction
	found := false
	for _, pred := range preds {
		if in.CaseID != "" && pred.CaseID != in.CaseID {
			continue
		}
		if in.TargetField != "" && pred.TargetField != "" && pred.TargetField != in.TargetField {
			continue
		}
		if in.CaseID == "" && in.PredictionID == "" {
			continue
		}
		best = pred
		found = true
	}
	return best, found
}

func (f *Factory) findOutcomeByKey(domainID, key string) (model.LiveOutcome, bool) {
	items, _ := f.ListOutcomes(domainID)
	for _, item := range items {
		if item.IdempotencyKey == key {
			return item, true
		}
	}
	return model.LiveOutcome{}, false
}

func (f *Factory) getOutcome(id string) (model.LiveOutcome, error) {
	raw, err := f.Store.Get("live_outcome", id)
	if err != nil {
		return model.LiveOutcome{}, err
	}
	if raw == nil {
		return model.LiveOutcome{}, f.refuse("Outcome", "unknown outcome")
	}
	return decode[model.LiveOutcome](raw)
}

func (f *Factory) maybeCaptureOutcomeLesson(domainID string) (model.Lesson, error) {
	outcomes, err := f.ListOutcomes(domainID)
	if err != nil {
		return model.Lesson{}, err
	}
	var sumActual, sumForecast float64
	n := 0
	targetField := ""
	for _, item := range outcomes {
		if item.Censored || item.Unmatched || item.Score == nil {
			continue
		}
		if targetField == "" {
			targetField = item.TargetField
			if targetField == "" {
				if pred, ok := f.predictionForOutcome(item); ok {
					targetField = pred.TargetField
				}
			}
		}
		if targetField != "" && item.TargetField != "" && item.TargetField != targetField {
			continue
		}
		pred := f.predictionValue(item)
		fcast, fok := learning.ParseScoreNumber(pred)
		actual, aok := learning.ParseScoreNumber(item.Actual)
		if !fok || !aok {
			continue
		}
		sumActual += actual
		sumForecast += fcast
		n++
	}
	if n < 3 || sumForecast == 0 {
		return model.Lesson{}, nil
	}
	meanBias := (sumActual - sumForecast) / sumForecast
	if absFloat(meanBias) < 0.05 {
		return model.Lesson{}, nil
	}
	existing, _ := f.Store.Find("lesson", "domain_id", domainID)
	for _, raw := range existing {
		lesson, err := decode[model.Lesson](raw)
		if err == nil && lesson.Provenance == "live_outcome" && lesson.State != model.LessonClosed {
			return lesson, nil
		}
	}
	pct := meanBias * 100
	statement := fmt.Sprintf("Live outcomes show forecasts are systematically off by %.1f%%; adjust the forecast by %+.1f%%", meanBias*100, pct)
	lesson, err := f.CaptureLesson(domainID, statement, "policy", "", map[string]any{"kind": "all"}, model.LessonJudgment)
	if err != nil {
		return model.Lesson{}, err
	}
	lesson.Provenance = "live_outcome"
	adj := map[string]any{"percent": pct}
	if targetField != "" {
		adj["field"] = targetField
	}
	lesson.Effect = map[string]any{"adjustments": []any{adj}}
	if d, err := f.getDomain(domainID); err == nil && d.CurrentConfigurationID != "" {
		lesson.ConfigurationID = d.CurrentConfigurationID
	}
	if err := f.save("lesson", lesson.ID, lesson); err != nil {
		return model.Lesson{}, err
	}
	f.event("outcome_candidate_lesson", map[string]any{"lesson_id": lesson.ID, "domain_id": domainID, "bias": meanBias, "samples": n, "target_field": targetField})
	return lesson, nil
}

func absFloat(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

// PullOutcomes reads configured sources and ingests any realized actuals.
func (f *Factory) PullOutcomes(domainID, actorID string) ([]model.LiveOutcome, error) {
	d, err := f.getDomain(domainID)
	if err != nil {
		return nil, err
	}
	if d.OutcomePull == nil || !d.OutcomePull.Enabled {
		return []model.LiveOutcome{}, nil
	}
	preds, err := f.ListPredictions(domainID)
	if err != nil {
		return nil, err
	}
	src := f.sourceFor(domainID)
	var out []model.LiveOutcome
	for _, pred := range preds {
		if pred.MatchedOutcomeID != "" {
			continue
		}
		c, err := f.getCase(pred.CaseID)
		if err != nil {
			continue
		}
		for _, name := range d.OutcomePull.Sources {
			lookup := f.lookupSourceAsOf(liveContext(), src, source.Request{CaseID: c.ID, Members: c.Members, Fact: name, Input: c.Input, Metadata: c.Metadata})
			if lookup.Status != model.EvidencePresent {
				continue
			}
			key := pred.ID + ":" + name
			rec, recErr := f.RecordOutcome(actorID, OutcomeInput{
				DomainID: domainID, CaseID: pred.CaseID, PredictionID: pred.ID,
				TargetField: pred.TargetField, Actual: lookup.Value, IdempotencyKey: key,
			})
			if recErr != nil {
				return out, recErr
			}
			out = append(out, rec)
		}
	}
	return out, nil
}

func (f *Factory) PullAllOutcomes() ([]model.LiveOutcome, error) {
	domains, err := f.ListDomains()
	if err != nil {
		return nil, err
	}
	var all []model.LiveOutcome
	for _, d := range domains {
		rows, pullErr := f.PullOutcomes(d.ID, "")
		if pullErr != nil {
			return all, pullErr
		}
		all = append(all, rows...)
	}
	return all, nil
}
