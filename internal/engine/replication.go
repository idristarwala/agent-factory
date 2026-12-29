package engine

import (
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/replication"
)

// ReplicationRequest is one fresh scoring session.
type ReplicationRequest struct {
	DomainID    string
	SubjectKind string
	SubjectID   string
	Index       int
	Seed        int64
	SessionID   string
	Baseline    float64
	Passed      bool
}

func (f *Factory) replicationPolicy(d model.Domain) (int, float64, float64) {
	n := replication.NormalizeN(d.Replication.N)
	threshold := replication.NormalizeThreshold(d.Replication.Threshold)
	cost := d.Replication.CostUSD
	if cost <= 0 {
		cost = replication.DefaultCostUSD
	}
	return n, threshold, cost
}

func (f *Factory) defaultReplicationScore(req ReplicationRequest) model.ReplicationRun {
	run := model.ReplicationRun{
		Index: req.Index, Seed: req.Seed, SessionID: req.SessionID,
		Score: req.Baseline, Passed: req.Passed, DoneOK: true,
	}
	if !req.Passed {
		run.Score = 0
	}
	return run
}

// RunReplicationGate re-runs a candidate N times and judges the worst run.
func (f *Factory) RunReplicationGate(domainID, subjectKind, subjectID string, baseline float64, passed bool) (model.ReplicationGate, error) {
	d, err := f.getDomain(domainID)
	if err != nil {
		d = model.Domain{ID: domainID}
	}
	n, threshold, cost := f.replicationPolicy(d)
	gate := model.ReplicationGate{
		ID: ids.New("rep"), DomainID: domainID, SubjectKind: subjectKind, SubjectID: subjectID,
		N: n, Threshold: threshold, Runs: []model.ReplicationRun{}, CreatedAt: f.Clock.NowISO(),
		TenantID: f.Store.CurrentTenant(),
	}
	guard := NewBudgetGuard(d.SpendingLimit)
	if snap, snapErr := f.Store.BudgetSnapshot(domainID, d.SpendingLimit); snapErr == nil {
		if used := snap["used"]; used > 0 {
			_ = guard.Reserve(used)
			guard.Commit(used, used)
		}
	}
	scorer := f.ReplicationScorer
	if scorer == nil {
		scorer = f.defaultReplicationScore
	}
	runs := make([]replication.Run, 0, n)
	for i := 0; i < n; i++ {
		if d.SpendingLimit > 0 && !guard.Reserve(cost) {
			gate.BudgetExhausted = true
			gate.Passed = false
			gate.Reason = "replication stopped at the run budget; candidate stays unpromoted"
			gate.Worst = 0
			_ = f.Store.PutReplicationGate(gate)
			f.event("replication_budget_exhausted", map[string]any{"id": gate.ID, "subject_kind": subjectKind, "subject_id": subjectID, "completed": len(gate.Runs), "n": n})
			return gate, nil
		}
		seed := int64(i+1)*1_000_003 + int64(len(subjectID)+len(subjectKind))
		session := ids.New("rsess")
		req := ReplicationRequest{
			DomainID: domainID, SubjectKind: subjectKind, SubjectID: subjectID,
			Index: i, Seed: seed, SessionID: session, Baseline: baseline, Passed: passed,
		}
		result := scorer(req)
		result.Index = i
		result.Seed = seed
		result.SessionID = session
		if result.Error == "" && !result.DoneOK && d.DoneCriteria != nil {
			result.DoneOK = f.replicationDoneOK(d, subjectKind, subjectID)
		} else if d.DoneCriteria == nil {
			result.DoneOK = true
		}
		gate.Runs = append(gate.Runs, result)
		runs = append(runs, replication.Run{
			Index: result.Index, Seed: result.Seed, SessionID: result.SessionID,
			Score: result.Score, Passed: result.Passed, Error: result.Error, DoneOK: result.DoneOK,
		})
		if d.SpendingLimit > 0 {
			guard.Commit(cost, cost)
			if reservation, reserveErr := f.Store.ReserveBudget(domainID, cost, d.SpendingLimit); reserveErr == nil {
				_ = f.Store.SettleBudget(reservation, &cost)
			} else {
				gate.BudgetExhausted = true
				gate.Passed = false
				gate.Reason = "replication stopped at the run budget; candidate stays unpromoted"
				gate.Worst = 0
				_ = f.Store.PutReplicationGate(gate)
				f.event("replication_budget_exhausted", map[string]any{"id": gate.ID, "subject_kind": subjectKind, "subject_id": subjectID, "completed": len(gate.Runs), "n": n})
				return gate, nil
			}
		}
	}
	summary := replication.WorstOfN(runs, n, threshold)
	gate.Worst = summary.Worst
	gate.Mean = summary.Mean
	gate.Passed = summary.Passed
	gate.Reason = summary.Reason
	if err := f.Store.PutReplicationGate(gate); err != nil {
		return gate, err
	}
	f.event("replication_gate", map[string]any{
		"id": gate.ID, "domain_id": domainID, "subject_kind": subjectKind, "subject_id": subjectID,
		"n": gate.N, "worst": gate.Worst, "mean": gate.Mean, "passed": gate.Passed, "reason": gate.Reason,
	})
	f.recordReplicationOnHypothesis(domainID, subjectID, gate)
	return gate, nil
}

func (f *Factory) replicationDoneOK(d model.Domain, subjectKind, subjectID string) bool {
	if d.DoneCriteria == nil {
		return true
	}
	if subjectKind == "case" {
		eval, err := f.EvaluateCaseDone(subjectID)
		return err == nil && eval.Passed
	}
	return true
}

func (f *Factory) recordReplicationOnHypothesis(domainID, subjectID string, gate model.ReplicationGate) {
	rows, err := f.Store.ListHypotheses(domainID, "")
	if err != nil {
		return
	}
	for _, rec := range rows {
		if rec.ID != subjectID && rec.Fingerprint != subjectID && rec.Statement != subjectID {
			continue
		}
		rec.EvidenceRefs = append(rec.EvidenceRefs, gate.ID)
		if !gate.Passed {
			rec.Status = model.HypothesisRejected
		}
		_ = f.markHypothesis(rec, rec.Status, rec.RawP, rec.AdjustedP, rec.EvidenceRefs)
		return
	}
}

// RequireReplication refuses promotion unless the worst of N fresh runs passes.
func (f *Factory) RequireReplication(domainID, subjectKind, subjectID string, baseline float64, passed bool) (model.ReplicationGate, error) {
	gate, err := f.RunReplicationGate(domainID, subjectKind, subjectID, baseline, passed)
	if err != nil {
		return gate, err
	}
	if !gate.Passed {
		reason := gate.Reason
		if reason == "" {
			reason = "replication gate failed"
		}
		return gate, f.refuse("Replication", reason)
	}
	return gate, nil
}

// GetReplicationGate loads one stored gate.
func (f *Factory) GetReplicationGate(id string) (model.ReplicationGate, error) {
	got, err := f.Store.GetReplicationGate(id)
	if err != nil {
		return model.ReplicationGate{}, err
	}
	if got == nil {
		return model.ReplicationGate{}, f.refuse("Replication", "unknown replication gate")
	}
	return *got, nil
}

// ListReplicationGates lists stored gates.
func (f *Factory) ListReplicationGates(subjectKind, subjectID string) ([]model.ReplicationGate, error) {
	return f.Store.ListReplicationGates(subjectKind, subjectID)
}

func passingVerdict(verdict string) bool {
	switch strings.ToLower(strings.TrimSpace(verdict)) {
	case "supports", "passed", "passed_no_regressions", "confirmed", "validated":
		return true
	default:
		return false
	}
}

func replicationScoreFromVerdict(verdict string) (float64, bool) {
	if passingVerdict(verdict) {
		return 1, true
	}
	return 0, false
}

func replicationRefuseReason(gate model.ReplicationGate) string {
	if gate.BudgetExhausted {
		return gate.Reason
	}
	if gate.Reason != "" {
		return gate.Reason
	}
	return fmt.Sprintf("worst of %d runs did not meet the promotion threshold", gate.N)
}
