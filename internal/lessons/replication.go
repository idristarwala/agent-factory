package lessons

import (
	"fmt"
	"slices"
	"strings"

	"github.com/idristarwala/agent-factory/internal/discovery"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/replication"
)

type ReplicationEvidence struct {
	Slice     map[string]any
	Mechanism string
	Holdout   []map[string]any
	Vocab     model.PatternVocab
	SliceKeys []string
	Query     string
	QueryKind string
	Measure   string
	SQLSchema discovery.SQLSchema
	// Effect and LevelShift let a finding without a query repeat its own test.
	Effect      float64
	LevelShift  bool
	EventOver   bool
	BeforeLevel float64
	AfterLevel  float64
	// Finding is set when the readings are computed, so a repeat measures the same
	// thing.
	Finding *discovery.Pattern
}

// PatternValidation is the stored holdout result a replication re-scores.
type PatternValidation struct {
	ID        string         `json:"id"`
	DomainID  string         `json:"domain_id"`
	Statement string         `json:"statement"`
	Holdout   map[string]any `json:"holdout"`
}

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

func (s *Service) ReplicationPolicy(d model.Domain) (int, float64, float64) {
	n := replication.NormalizeN(d.Replication.N)
	threshold := replication.NormalizeThreshold(d.Replication.Threshold)
	cost := d.Replication.CostUSD
	if cost <= 0 {
		cost = replication.DefaultCostUSD
	}
	return n, threshold, cost
}

// replicateSubject re-runs the candidate in a fresh session. A failed re-run is a failed replication.
func (s *Service) ReplicateSubject(req ReplicationRequest) model.ReplicationRun {
	run := model.ReplicationRun{Index: req.Index, Seed: req.Seed, SessionID: req.SessionID, DoneOK: true}
	switch req.SubjectKind {
	case "lesson":
		evidence, err := s.AssessLessonWithOptions(req.SubjectID, nil, nil, nil, nil, AssessOptions{HeldOut: true, ReuseBaseline: true, DisableEarlyStop: true})
		if err != nil {
			run.Error = err.Error()
			return run
		}
		score, passed := ReplicationScoreFromVerdict(fmt.Sprint(evidence["verdict"]))
		run.Score, run.Passed = score, passed
		return run
	case "pattern", "finding":
		passed, score, err := s.RescorePromotedSubject(req)
		if err != nil {
			run.Error = err.Error()
			return run
		}
		run.Score, run.Passed = score, passed
		return run
	default:
		run.Error = "replication has no fresh scorer for " + req.SubjectKind
		return run
	}
}

func (s *Service) RescorePromotedSubject(req ReplicationRequest) (bool, float64, error) {
	patternID := req.SubjectID
	if req.SubjectKind == "finding" {
		finding, err := s.Host.GetFinding(req.SubjectID)
		if err != nil {
			return false, 0, err
		}
		patternID = finding.PatternID
	}
	raw, err := s.Store().Get("pattern", patternID)
	if err != nil {
		return false, 0, err
	}
	if raw == nil {
		return s.RescoreDetectedPattern(req.DomainID, req.SubjectID)
	}
	pattern, err := decode[PatternValidation](raw)
	if err != nil {
		return false, 0, err
	}
	// The scores stored with the pattern are what is being checked, so every run
	// answers the held-out cases again.
	d, err := s.Host.GetDomain(pattern.DomainID)
	if err != nil {
		return false, 0, err
	}
	ids := stringSlice(pattern.Holdout["confirm_ids"])
	if len(ids) == 0 {
		return false, 0, fmt.Errorf("replication holdout is unavailable")
	}
	base, cand := s.Host.ReplayPatternScores(d, ids, pattern.Statement)
	return s.PatternReplicationPassed(base, cand)
}

// maxReplicationHoldouts bounds the held-out datasets kept in memory for
// replications that were prepared but never run.
const maxReplicationHoldouts = 32

// heldReplication is the evidence of a subject and how many gates still need it.
type heldReplication struct {
	evidence ReplicationEvidence
	waiting  int
}

// RememberReplicationHoldout keeps the evidence until the subject's next
// replication gate has finished.
func (s *Service) RememberReplicationHoldout(domainID, subjectID string, evidence ReplicationEvidence) {
	key := stateKey{s.tenant(), domainID, subjectID}
	st := s.shared()
	st.replicationMu.Lock()
	defer st.replicationMu.Unlock()
	held, ok := st.replicationHoldout[key]
	if !ok {
		st.replicationOrder = append(st.replicationOrder, key)
	}
	st.replicationHoldout[key] = heldReplication{evidence: evidence, waiting: held.waiting + 1}
	for len(st.replicationOrder) > maxReplicationHoldouts {
		st.dropReplication(st.replicationOrder[0])
	}
}

// releaseReplicationHoldout is called when a gate for the subject has finished.
func (s *Service) releaseReplicationHoldout(domainID, subjectID string) {
	key := stateKey{s.tenant(), domainID, subjectID}
	st := s.shared()
	st.replicationMu.Lock()
	defer st.replicationMu.Unlock()
	held, ok := st.replicationHoldout[key]
	if !ok {
		return
	}
	if held.waiting--; held.waiting > 0 {
		st.replicationHoldout[key] = held
		return
	}
	st.dropReplication(key)
}

// dropReplication needs replicationMu.
func (st *State) dropReplication(key stateKey) {
	delete(st.replicationHoldout, key)
	st.replicationOrder = slices.DeleteFunc(st.replicationOrder, func(item stateKey) bool { return item == key })
}

func (s *Service) RescoreDetectedPattern(domainID, subjectID string) (bool, float64, error) {
	st := s.shared()
	st.replicationMu.Lock()
	evidence := st.replicationHoldout[stateKey{s.tenant(), domainID, subjectID}].evidence
	st.replicationMu.Unlock()
	if len(evidence.Holdout) == 0 {
		return false, 0, fmt.Errorf("replication holdout is unavailable")
	}
	d := model.Domain{PatternVocab: evidence.Vocab}
	keys := append([]string{}, evidence.SliceKeys...)
	if len(keys) == 0 {
		keys = append(keys, evidence.Vocab.SliceKeys...)
	}
	if len(keys) == 0 {
		for key := range evidence.Slice {
			keys = append(keys, key)
		}
	}
	cand := detectedPattern{Slice: evidence.Slice, Mechanism: evidence.Mechanism, QueryKind: evidence.QueryKind, Query: evidence.Query, Measure: evidence.Measure, SliceKeys: keys, LevelShift: evidence.LevelShift, EventOver: evidence.EventOver, SQLSchema: evidence.SQLSchema, Effect: evidence.Effect, BeforeLevel: evidence.BeforeLevel, AfterLevel: evidence.AfterLevel}
	if evidence.Finding != nil {
		cand = *evidence.Finding
	}
	plan := candidateQueryPlan(cand, keys)
	ok, _, err := s.Host.ReplicateDiscoveryHoldout(plan, cand, evidence.Holdout, d, InvestigationRequest{GroupBy: keys, Measures: []string{evidence.Measure}})
	if err != nil || !ok {
		return false, 0, err
	}
	return true, 1, nil
}

func (s *Service) PatternReplicationPassed(base, cand map[string][]float64) (bool, float64, error) {
	if len(base) == 0 || len(cand) == 0 {
		return false, 0, fmt.Errorf("replication produced no holdout scores")
	}
	pairs, err := learning.AssessPairs(base, cand, learning.AssessRepeats)
	if err != nil {
		return false, 0, err
	}
	rawP := asFloat(pairs["p_value"])
	fixed := asFloat(pairs["fixed"])
	broken := asFloat(pairs["broken"])
	passed := learning.ValidPValue(rawP) && rawP <= 0.05 && fixed > broken
	score := 0.0
	if passed {
		score = 1
	}
	return passed, score, nil
}

// RunReplicationGate re-runs a candidate N times and judges the worst run.
func (s *Service) RunReplicationGate(domainID, subjectKind, subjectID string, baseline float64, passed bool) (model.ReplicationGate, error) {
	defer s.releaseReplicationHoldout(domainID, subjectID)
	d, err := s.Host.GetDomain(domainID)
	// Discovery also runs on data without a saved domain. Then there is no limit to
	// keep. A saved domain with a limit of zero may spend nothing.
	saved := err == nil
	if !saved {
		d = model.Domain{ID: domainID}
	}
	n, threshold, cost := s.ReplicationPolicy(d)
	gate := model.ReplicationGate{
		ID: ids.New("rep"), DomainID: domainID, SubjectKind: subjectKind, SubjectID: subjectID,
		N: n, Threshold: threshold, Runs: []model.ReplicationRun{}, CreatedAt: s.Clock().NowISO(),
		TenantID: s.Store().CurrentTenant(),
	}
	guard := s.Host.NewBudgetGuard(d.LimitUSD())
	if snap, snapErr := s.Store().BudgetSnapshot(domainID, d.LimitUSD()); snapErr == nil {
		if used := snap["used"]; used > 0 {
			_ = guard.Reserve(used)
			guard.Commit(used, used)
		}
	}
	scorer := s.Host.ReplicationScorer()
	if scorer == nil {
		scorer = s.ReplicateSubject
	}
	runs := make([]replication.Run, 0, n)
	for i := 0; i < n; i++ {
		if saved && (d.LimitUSD() <= 0 || !guard.Reserve(cost)) {
			gate.BudgetExhausted = true
			gate.Passed = false
			gate.Reason = "replication stopped at the run budget; candidate stays unpromoted"
			gate.Worst = 0
			_ = s.Store().PutReplicationGate(gate)
			s.Host.Event("replication_budget_exhausted", map[string]any{"id": gate.ID, "subject_kind": subjectKind, "subject_id": subjectID, "completed": len(gate.Runs), "n": n})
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
			result.DoneOK = s.ReplicationDoneOK(d, subjectKind, subjectID)
		} else if d.DoneCriteria == nil {
			result.DoneOK = true
		}
		gate.Runs = append(gate.Runs, result)
		runs = append(runs, replication.Run{
			Index: result.Index, Seed: result.Seed, SessionID: result.SessionID,
			Score: result.Score, Passed: result.Passed, Error: result.Error, DoneOK: result.DoneOK,
		})
		if saved {
			guard.Commit(cost, cost)
			if reservation, reserveErr := s.Store().ReserveBudget(domainID, cost, d.LimitUSD()); reserveErr == nil {
				_ = s.Store().SettleBudget(reservation, &cost)
			} else {
				gate.BudgetExhausted = true
				gate.Passed = false
				gate.Reason = "replication stopped at the run budget; candidate stays unpromoted"
				gate.Worst = 0
				_ = s.Store().PutReplicationGate(gate)
				s.Host.Event("replication_budget_exhausted", map[string]any{"id": gate.ID, "subject_kind": subjectKind, "subject_id": subjectID, "completed": len(gate.Runs), "n": n})
				return gate, nil
			}
		}
	}
	summary := replication.WorstOfN(runs, n, threshold)
	gate.Worst = summary.Worst
	gate.Mean = summary.Mean
	gate.Passed = summary.Passed
	gate.Reason = summary.Reason
	if err := s.Store().PutReplicationGate(gate); err != nil {
		return gate, err
	}
	s.Host.Event("replication_gate", map[string]any{
		"id": gate.ID, "domain_id": domainID, "subject_kind": subjectKind, "subject_id": subjectID,
		"n": gate.N, "worst": gate.Worst, "mean": gate.Mean, "passed": gate.Passed, "reason": gate.Reason,
	})
	s.RecordReplicationOnHypothesis(domainID, subjectID, gate)
	return gate, nil
}

func (s *Service) ReplicationDoneOK(d model.Domain, subjectKind, subjectID string) bool {
	if d.DoneCriteria == nil {
		return true
	}
	if subjectKind == "case" {
		eval, err := s.Host.EvaluateCaseDone(subjectID)
		return err == nil && eval.Passed
	}
	return true
}

func (s *Service) RecordReplicationOnHypothesis(domainID, subjectID string, gate model.ReplicationGate) {
	rows, err := s.Store().ListHypotheses(domainID, "")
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
		_ = s.Host.MarkHypothesis(rec, rec.Status, rec.RawP, rec.AdjustedP, rec.EvidenceRefs)
		return
	}
}

// RequireReplication refuses promotion unless the worst of N fresh runs passes.
func (s *Service) RequireReplication(domainID, subjectKind, subjectID string, baseline float64, passed bool) (model.ReplicationGate, error) {
	gate, err := s.RunReplicationGate(domainID, subjectKind, subjectID, baseline, passed)
	if err != nil {
		return gate, err
	}
	if !gate.Passed {
		reason := gate.Reason
		if reason == "" {
			reason = "replication gate failed"
		}
		return gate, s.Host.Refuse("Replication", reason)
	}
	return gate, nil
}

// GetReplicationGate loads one stored gate.
func (s *Service) GetReplicationGate(id string) (model.ReplicationGate, error) {
	got, err := s.Store().GetReplicationGate(id)
	if err != nil {
		return model.ReplicationGate{}, err
	}
	if got == nil {
		return model.ReplicationGate{}, s.Host.Refuse("Replication", "unknown replication gate")
	}
	return *got, nil
}

// ListReplicationGates lists stored gates.
func (s *Service) ListReplicationGates(subjectKind, subjectID string) ([]model.ReplicationGate, error) {
	return s.Store().ListReplicationGates(subjectKind, subjectID)
}

func passingVerdict(verdict string) bool {
	switch strings.ToLower(strings.TrimSpace(verdict)) {
	case "confirmed", "validated":
		return true
	default:
		return learning.PassingAssessment(verdict)
	}
}

func ReplicationScoreFromVerdict(verdict string) (float64, bool) {
	if passingVerdict(verdict) {
		return 1, true
	}
	return 0, false
}

func ReplicationRefuseReason(gate model.ReplicationGate) string {
	if gate.BudgetExhausted {
		return gate.Reason
	}
	if gate.Reason != "" {
		return gate.Reason
	}
	return fmt.Sprintf("worst of %d runs did not meet the promotion threshold", gate.N)
}
