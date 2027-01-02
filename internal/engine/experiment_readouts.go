package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/causal"
	"github.com/idristarwala/agent-factory/internal/model"
)

const kindExperimentReadout = "experiment_readout"

// ExperimentReadoutInput is a finished test with the rows that measure it.
type ExperimentReadoutInput struct {
	DomainID string             `json:"domain_id"`
	Rows     []map[string]any   `json:"rows"`
	Spec     causal.ReadoutSpec `json:"spec"`
	// EndedAt is the date the test ended, when the periods are not dates.
	EndedAt string `json:"ended_at,omitempty"`
	// ReservedFrom is the first period kept for final scoring. A test that reaches
	// into it teaches nothing.
	ReservedFrom string `json:"reserved_from,omitempty"`
	// Source says where the rows come from, such as the name of a data source.
	Source         string `json:"source,omitempty"`
	FindingID      string `json:"finding_id,omitempty"`
	FindingType    string `json:"finding_type,omitempty"`
	FindingClaim   string `json:"finding_claim,omitempty"`
	HigherIsBetter *bool  `json:"higher_is_better"`
	// ActionID is the change that was measured, when the factory made it.
	ActionID string `json:"-"`
}

// ExperimentReadout is a stored readout. OutcomeID is set when the lift was clear
// enough to count as a verified outcome, and Reason says why not otherwise.
type ExperimentReadout struct {
	ID             string             `json:"id"`
	DomainID       string             `json:"domain_id"`
	FindingID      string             `json:"finding_id,omitempty"`
	Spec           causal.ReadoutSpec `json:"spec"`
	Readout        causal.Readout     `json:"readout"`
	DataHash       string             `json:"data_hash"`
	Verified       bool               `json:"verified"`
	Reason         string             `json:"reason,omitempty"`
	HigherIsBetter bool               `json:"higher_is_better"`
	OutcomeID      string             `json:"outcome_id,omitempty"`
	ActorID        string             `json:"actor_id,omitempty"`
	CreatedAt      string             `json:"created_at"`
}

// RecordExperimentReadout measures a finished test from its rows, so that a claimed
// lift is never taken on trust, and records a clear one as an outcome. It changes
// nothing outside the factory.
func (f *Factory) RecordExperimentReadout(ctx context.Context, actorID string, in ExperimentReadoutInput) (ExperimentReadout, error) {
	refuse := func(why string) (ExperimentReadout, error) {
		return ExperimentReadout{}, f.refuse("Experiment", why)
	}
	if _, err := f.getDomain(in.DomainID); err != nil {
		return ExperimentReadout{}, err
	}
	if in.HigherIsBetter == nil {
		return refuse("higher_is_better must say whether a rise in the outcome is good")
	}
	ended, err := endOf(first(in.EndedAt, in.Spec.End))
	if err != nil {
		return refuse(err.Error())
	}
	now, err := time.Parse(time.RFC3339, f.Clock.NowISO())
	if err != nil {
		return ExperimentReadout{}, err
	}
	if ended.After(now) {
		return refuse("the test has not ended yet")
	}
	if in.ReservedFrom != "" && !causal.Earlier(in.Spec.End, in.ReservedFrom) {
		return refuse("the test reaches into the periods reserved for final scoring")
	}
	got, err := causal.ReadExperiment(ctx, in.Rows, in.Spec)
	if err != nil {
		return refuse(err.Error())
	}
	raw, err := json.Marshal(map[string]any{"domain": in.DomainID, "rows": in.Rows, "spec": in.Spec, "finding": in.FindingID})
	if err != nil {
		return ExperimentReadout{}, err
	}
	sum := sha256.Sum256(raw)
	hash := hex.EncodeToString(sum[:])
	existing, err := f.ListExperimentReadouts(in.DomainID)
	if err != nil {
		return ExperimentReadout{}, err
	}
	for _, old := range existing {
		if old.DataHash == hash {
			if old.HigherIsBetter != *in.HigherIsBetter {
				return refuse("this test is already recorded with the other value of higher_is_better")
			}
			return old, nil
		}
	}
	// The id follows from the data, so a run that stopped halfway ends in one record.
	rec := ExperimentReadout{ID: "exr_" + hash[:32], HigherIsBetter: *in.HigherIsBetter, DomainID: in.DomainID, FindingID: in.FindingID, Spec: in.Spec, Readout: got, DataHash: hash, ActorID: actorID, CreatedAt: f.Clock.NowISO()}
	switch {
	case got.Verdict == causal.Invalid:
		rec.Reason = got.Before.Detail
	case !got.Conclusive():
		rec.Reason = "the interval includes no effect, so the lift is unknown"
	case got.Before == nil && got.Kind != causal.Switchback:
		rec.Reason = "there is too little history to check that the groups moved alike before the test"
	default:
		rec.Verified = true
	}
	if rec.Verified {
		start := ""
		if day, err := endOf(in.Spec.Start); err == nil {
			start = day.Format(time.RFC3339)
			if !strings.Contains(in.Spec.Start, "T") {
				start = day.Add(-24 * time.Hour).Format(time.RFC3339)
			}
		}
		// The comparison is with what the treated units would have shown without the
		// treatment, and not with their own past, which also holds the season.
		without, with := got.Counterfactual, got.TreatedPost
		out, err := f.RecordOutcome(actorID, OutcomeInput{
			DomainID: in.DomainID, TargetField: in.Spec.Outcome, Actual: got.Lift.Estimate, ObservedAt: ended.Format(time.RFC3339),
			IdempotencyKey: "experiment:" + hash, FindingID: in.FindingID, ActionID: in.ActionID, FindingType: in.FindingType, FindingClaim: in.FindingClaim,
			PreMetric: &without, Counterfactual: &without, PostMetric: &with, HigherIsBetter: in.HigherIsBetter, VerificationIDs: []string{rec.ID},
			Source: first(in.Source, "rows given with the experiment"), Method: model.OutcomeExperiment, WindowStart: start, WindowEnd: ended.Format(time.RFC3339),
		})
		if err != nil {
			return ExperimentReadout{}, err
		}
		rec.OutcomeID = out.ID
	}
	if err := f.save(kindExperimentReadout, rec.ID, rec); err != nil {
		return ExperimentReadout{}, err
	}
	f.event("experiment_readout", map[string]any{"id": rec.ID, "domain_id": rec.DomainID, "finding_id": rec.FindingID, "verdict": got.Verdict, "verified": rec.Verified, "outcome_id": rec.OutcomeID})
	return rec, nil
}

// ListExperimentReadouts returns the stored readouts, oldest first.
func (f *Factory) ListExperimentReadouts(domainID string) ([]ExperimentReadout, error) {
	rows, err := f.findDomain(kindExperimentReadout, domainID)
	if err != nil {
		return nil, err
	}
	out := []ExperimentReadout{}
	for _, raw := range rows {
		rec, err := decode[ExperimentReadout](raw)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt < out[j].CreatedAt })
	return out, nil
}

// endOf reads the day a period ends. A day counts as over once the next one starts.
func endOf(period string) (time.Time, error) {
	period = strings.TrimSpace(period)
	if at, err := time.Parse(time.RFC3339, period); err == nil {
		return at, nil
	}
	if day, err := time.Parse("2006-01-02", period); err == nil {
		return day.Add(24 * time.Hour), nil
	}
	return time.Time{}, fmt.Errorf("ended_at must be the date the test ended, such as 2026-03-31")
}
