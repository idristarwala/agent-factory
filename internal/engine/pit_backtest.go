package engine

import (
	"strings"

	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/source"
)

// PointInTimeRequest is one historical evaluation with an as-of cutoff.
type PointInTimeRequest struct {
	DomainID            string   `json:"domain_id"`
	AsOf                string   `json:"as_of"`
	Horizon             string   `json:"horizon"`
	TrainingCutoff      string   `json:"training_cutoff"`
	UnknownAvailability string   `json:"unknown_availability"`
	CaseIDs             []string `json:"case_ids"`
}

// RunPointInTimeBacktest replays historical cases using only data available at AsOf.
func (f *Factory) RunPointInTimeBacktest(req PointInTimeRequest) (model.PointInTimeBacktest, error) {
	if strings.TrimSpace(req.DomainID) == "" {
		return model.PointInTimeBacktest{}, f.refuse("Backtest", "domain_id is required")
	}
	if strings.TrimSpace(req.AsOf) == "" {
		return model.PointInTimeBacktest{}, f.refuse("Backtest", "as_of cutoff is required")
	}
	d, err := f.getDomain(req.DomainID)
	if err != nil {
		return model.PointInTimeBacktest{}, err
	}
	policy := first(req.UnknownAvailability, first(d.UnknownAvailability, unknownAvailabilityExclude))
	ctx := WithAsOf(f.gradedContext(), req.AsOf, policy)

	cfg, err := f.getConfig(d.CurrentConfigurationID)
	if err != nil {
		return model.PointInTimeBacktest{}, err
	}
	wanted := map[string]bool{}
	for _, id := range req.CaseIDs {
		wanted[id] = true
	}
	if lessons, lesErr := f.findDomain("lesson", req.DomainID); lesErr == nil {
		for _, raw := range lessons {
			lesson, decErr := decode[model.Lesson](raw)
			if decErr != nil {
				continue
			}
			if lesson.CreatedAt != "" && stampAfter(lesson.CreatedAt, req.AsOf) {
				f.recordLeakage(ctx, "future_lesson", "lesson was derived after the as-of cutoff", map[string]any{"lesson_id": lesson.ID})
			}
		}
	}
	cases, _ := f.findDomain("case", d.ID)
	report := model.PointInTimeBacktest{
		ID: ids.New("pbt"), DomainID: d.ID, AsOf: req.AsOf, Horizon: req.Horizon,
		TrainingCutoff: first(req.TrainingCutoff, req.AsOf), UnknownAvailability: policy,
		HistoricalCutoffEnforced: true, CreatedAt: f.Clock.NowISO(),
	}
	var scoreSum float64
	for _, raw := range cases {
		c, err := decode[model.Case](raw)
		if err != nil || c.DomainID != d.ID || c.SnapshotID == "" {
			continue
		}
		if len(wanted) > 0 && !wanted[c.ID] {
			continue
		}
		if c.CreatedAt != "" && stampAfter(c.CreatedAt, req.AsOf) {
			f.recordLeakage(ctx, "future_case", "case was created after the as-of cutoff", map[string]any{"case_id": c.ID})
			continue
		}
		truth, ok := f.groundTruth(c, AssessOptions{})
		if !ok {
			continue
		}
		answer, replayErr := f.replayAnswer(ctx, c, d, cfg, nil)
		if replayErr != nil {
			continue
		}
		score := scoreAgainstTruth(d, answer, truth)
		scoreSum += score
		report.Cases++
		report.CaseScores = append(report.CaseScores, map[string]any{
			"case_id": c.ID, "answer": answer, "truth": truth, "score": score,
		})
	}
	state := currentAsOf(ctx)
	report.LeakageBlocked = state.Blocked
	report.Unverified = state.Unverified
	if report.Cases > 0 {
		report.MeanScore = scoreSum / float64(report.Cases)
	}
	if err := f.save("point_in_time_backtest", report.ID, report); err != nil {
		return model.PointInTimeBacktest{}, err
	}
	f.event("point_in_time_backtest", map[string]any{"id": report.ID, "domain_id": d.ID, "as_of": req.AsOf, "cases": report.Cases})
	return report, nil
}

// RunRollingOriginBacktest evaluates successive training cutoffs and a forecast horizon.
func (f *Factory) RunRollingOriginBacktest(domainID, horizon string, cutoffs []string) (model.RollingOriginReport, error) {
	if len(cutoffs) == 0 {
		return model.RollingOriginReport{}, f.refuse("Backtest", "at least one training cutoff is required")
	}
	report := model.RollingOriginReport{
		ID: ids.New("rbt"), DomainID: domainID, Horizon: horizon, CreatedAt: f.Clock.NowISO(),
	}
	for _, cutoff := range cutoffs {
		item, err := f.RunPointInTimeBacktest(PointInTimeRequest{
			DomainID: domainID, AsOf: cutoff, Horizon: horizon, TrainingCutoff: cutoff,
		})
		if err != nil {
			return model.RollingOriginReport{}, err
		}
		report.Origins = append(report.Origins, item)
	}
	if err := f.save("rolling_origin_backtest", report.ID, report); err != nil {
		return model.RollingOriginReport{}, err
	}
	return report, nil
}

func (f *Factory) ListPointInTimeBacktests(domainID string) ([]model.PointInTimeBacktest, error) {
	rows, err := f.listKind("point_in_time_backtest")
	if err != nil {
		return nil, err
	}
	out := make([]model.PointInTimeBacktest, 0, len(rows))
	for _, raw := range rows {
		item, err := decode[model.PointInTimeBacktest](raw)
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

func (f *Factory) GetPointInTimeBacktest(id string) (model.PointInTimeBacktest, error) {
	raw, err := f.Store.Get("point_in_time_backtest", id)
	if err != nil {
		return model.PointInTimeBacktest{}, err
	}
	if raw == nil {
		return model.PointInTimeBacktest{}, f.refuse("Backtest", "unknown backtest")
	}
	return decode[model.PointInTimeBacktest](raw)
}

// ProbeAsOfSource lets tests attempt a source read under an as-of cutoff.
func (f *Factory) ProbeAsOfSource(domainID, caseID, fact, asOf string) (model.EvidenceStatus, []map[string]any) {
	ctx := WithAsOf(f.gradedContext(), asOf, unknownAvailabilityExclude)
	c, err := f.getCase(caseID)
	if err != nil {
		return model.EvidenceUnknown, currentAsOf(ctx).Blocked
	}
	src := f.sourceFor(domainID)
	lookup := f.lookupSourceAsOf(ctx, src, source.Request{CaseID: c.ID, Members: c.Members, Fact: fact, Input: c.Input, Metadata: c.Metadata})
	return lookup.Status, currentAsOf(ctx).Blocked
}
