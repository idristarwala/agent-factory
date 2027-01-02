package decide

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/idristarwala/agent-factory/internal/confine"
	"github.com/idristarwala/agent-factory/internal/done"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
)

func (s *Service) resolveCaseCriteria(c model.Case, d model.Domain) *model.DoneCriteria {
	if c.DoneCriteria != nil && len(c.DoneCriteria.Checks) > 0 {
		return c.DoneCriteria
	}
	if d.DoneCriteria != nil && len(d.DoneCriteria.Checks) > 0 {
		return d.DoneCriteria
	}
	return nil
}

func (s *Service) attachAdmitCriteria(c *model.Case, d model.Domain, requested *model.DoneCriteria) error {
	criteria := requested
	if criteria == nil {
		criteria = d.DoneCriteria
	}
	if criteria == nil || len(criteria.Checks) == 0 {
		c.DoneUnchecked = true
		s.Host.Event("done_criteria_unchecked", map[string]any{"case_id": c.ID, "domain_id": c.DomainID, "unchecked": true})
		return nil
	}
	normalized, err := done.Normalize(*criteria)
	if err != nil {
		return s.Host.Refuse("Admit", err.Error())
	}
	c.DoneCriteria = &normalized
	c.DoneUnchecked = false
	return nil
}

func (s *Service) caseMetrics(c model.Case) map[string]float64 {
	metrics := done.MetricMap(c.Input, c.Metadata)
	if c.Metadata != nil {
		if nested, ok := c.Metadata["metrics"].(map[string]any); ok {
			for key, value := range done.MetricMap(nested) {
				metrics[key] = value
			}
		}
	}
	if c.Input != nil {
		if nested, ok := c.Input["metrics"].(map[string]any); ok {
			for key, value := range done.MetricMap(nested) {
				metrics[key] = value
			}
		}
	}
	return metrics
}

// ArtifactRootEnv names the directory that holds files for artifact checks.
const ArtifactRootEnv = "AGENT_FACTORY_ARTIFACT_ROOT"

// ArtifactDir is the only directory an artifact check for one case or
// investigation may read: <root>/default/<kind>/<id>, or
// <root>/tenants/<tenant>/<kind>/<id> for a named tenant. It returns "" when a
// part is not a safe path segment, and the check then fails.
func ArtifactDir(tenantID, subjectKind, subjectID string) string {
	root := strings.TrimSpace(os.Getenv(ArtifactRootEnv))
	if root == "" {
		root = filepath.Join(".agent-factory", "artifacts")
	}
	for _, part := range []string{subjectKind, subjectID} {
		if confine.SafeSegment(part) != nil || part == "." {
			return ""
		}
	}
	scope := "default"
	if tenantID != "" {
		if confine.SafeSegment(tenantID) != nil || tenantID == "." {
			return ""
		}
		scope = filepath.Join("tenants", tenantID)
	}
	return filepath.Join(root, scope, subjectKind, subjectID)
}

// EvaluateCaseDone runs the declared checks for a case without changing completion by itself.
func (s *Service) EvaluateCaseDone(caseID string) (model.DoneEvaluation, error) {
	c, err := s.Host.GetCase(caseID)
	if err != nil {
		return model.DoneEvaluation{}, err
	}
	d, err := s.Host.GetDomain(c.DomainID)
	if err != nil {
		return model.DoneEvaluation{}, err
	}
	return s.evaluateCaseDone(c, d)
}

func (s *Service) evaluateCaseDone(c model.Case, d model.Domain) (model.DoneEvaluation, error) {
	now := s.Host.Clock().NowISO()
	eval := model.DoneEvaluation{
		ID: ids.New("done"), TenantID: s.Host.Store().CurrentTenant(), DomainID: c.DomainID,
		SubjectKind: "case", SubjectID: c.ID, Attempt: c.DoneAttempts + 1, CreatedAt: now,
	}
	criteria := s.resolveCaseCriteria(c, d)
	if criteria == nil {
		eval.Unchecked = true
		eval.Passed = true
		eval.Status = model.DoneStatusUnchecked
		if err := s.Host.Store().PutDoneEvaluation(eval); err != nil {
			return eval, err
		}
		s.Host.Event("done_criteria_evaluated", map[string]any{
			"evaluation_id": eval.ID, "case_id": c.ID, "unchecked": true, "passed": true, "status": eval.Status,
		})
		return eval, nil
	}
	normalized, err := done.Normalize(*criteria)
	if err != nil {
		return eval, s.Host.Refuse("DoneCriteria", err.Error())
	}
	eval.ContractHash = normalized.Hash
	eval.Results = done.Evaluate(normalized, done.Context{
		Metrics: s.caseMetrics(c), ArtifactRoot: ArtifactDir(eval.TenantID, eval.SubjectKind, eval.SubjectID), Now: now,
	})
	eval.Passed = done.AllPassed(eval.Results)
	if eval.Passed {
		eval.Status = model.DoneStatusPassed
	} else {
		eval.Status = model.DoneStatusFailed
	}
	if err := s.Host.Store().PutDoneEvaluation(eval); err != nil {
		return eval, err
	}
	for _, result := range eval.Results {
		s.Host.Event("done_check", map[string]any{
			"evaluation_id": eval.ID, "case_id": c.ID, "check_id": result.CheckID, "kind": result.Kind,
			"expected": result.Expected, "observed": result.Observed, "passed": result.Passed, "timestamp": result.Timestamp,
		})
	}
	s.Host.Event("done_criteria_evaluated", map[string]any{
		"evaluation_id": eval.ID, "case_id": c.ID, "contract_hash": eval.ContractHash,
		"passed": eval.Passed, "status": eval.Status, "attempt": eval.Attempt,
	})
	return eval, nil
}

// gateCaseCompletion evaluates declared checks before a case may be marked complete.
func (s *Service) gateCaseCompletion(c model.Case) (model.Case, bool, error) {
	d, err := s.Host.GetDomain(c.DomainID)
	if err != nil {
		return c, false, err
	}
	eval, err := s.evaluateCaseDone(c, d)
	if err != nil {
		return c, false, err
	}
	c.DoneEvaluationID = eval.ID
	c.DoneAttempts = eval.Attempt
	c.DoneUnchecked = eval.Unchecked
	if eval.Passed {
		if err := s.Host.Store().Put("case", c.ID, c); err != nil {
			return c, false, err
		}
		return c, true, nil
	}
	maxAttempts := d.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = 3
	}
	if c.Metadata == nil {
		c.Metadata = map[string]any{}
	}
	c.Metadata["done_failures"] = eval.Results
	if c.DoneAttempts < maxAttempts {
		c.Condition = model.CaseInProgress
		c.UpdatedAt = s.Host.Clock().NowISO()
		if err := s.reopenCaseWork(c); err != nil {
			return c, false, err
		}
		s.Host.Event("done_criteria_retry", map[string]any{"case_id": c.ID, "attempt": c.DoneAttempts, "max_attempts": maxAttempts, "evaluation_id": eval.ID})
		return c, false, nil
	}
	c.Condition = model.CaseIncomplete
	c.FailureReason = "done-criteria checks failed"
	c.UpdatedAt = s.Host.Clock().NowISO()
	if err := s.Host.Store().Tx(func(tx *sql.Tx) error {
		if err := s.Host.Store().CloseMembers(tx, c.ID); err != nil {
			return err
		}
		return s.Host.Store().PutTx(tx, "case", c.ID, c)
	}); err != nil {
		return c, false, err
	}
	eval.Status = model.DoneStatusIncomplete
	_ = s.Host.Store().PutDoneEvaluation(eval)
	s.Host.Event("done_criteria_incomplete", map[string]any{"case_id": c.ID, "evaluation_id": eval.ID, "attempt": c.DoneAttempts})
	s.Host.Event("case_condition", map[string]any{"case_id": c.ID, "condition": model.CaseIncomplete, "reason": c.FailureReason})
	return c, false, nil
}

func (s *Service) reopenCaseWork(c model.Case) error {
	now := s.Host.Clock().NowISO()
	return s.Host.Store().Tx(func(tx *sql.Tx) error {
		_ = s.Host.Store().InsertOpenMembers(tx, c.DomainID, c.Kind, c.ID, c.Members)
		if err := s.Host.Store().PutTx(tx, "case", c.ID, c); err != nil {
			return err
		}
		work := model.WorkItem{ID: ids.New("work"), CaseID: c.ID, Kind: "advance", Status: "ready", NextAttemptAt: now, CreatedAt: now, Trace: obs.Traceparent(obs.CaseContext(c.ID))}
		return s.Host.Store().EnqueueWork(tx, work)
	})
}

// applyDoneGateAfterDecision re-checks a case that a decision marked complete.
func (s *Service) applyDoneGateAfterDecision(caseID string) {
	c, err := s.Host.GetCase(caseID)
	if err != nil || c.Condition != model.CaseCompleted {
		return
	}
	_, _, _ = s.gateCaseCompletion(c)
}

func (s *Service) finishInvestigationDone(run model.InvestigationRun) (model.InvestigationRun, error) {
	d, err := s.Host.GetDomain(run.DomainID)
	if err != nil {
		return run, err
	}
	criteria := run.DoneCriteria
	if criteria == nil {
		criteria = d.DoneCriteria
	}
	now := s.Host.Clock().NowISO()
	eval := model.DoneEvaluation{
		ID: ids.New("done"), TenantID: s.Host.Store().CurrentTenant(), DomainID: run.DomainID,
		SubjectKind: "investigation", SubjectID: run.ID, Attempt: 1, CreatedAt: now,
	}
	if criteria == nil || len(criteria.Checks) == 0 {
		eval.Unchecked = true
		eval.Passed = true
		eval.Status = model.DoneStatusUnchecked
		run.DoneUnchecked = true
		_ = s.Host.Store().PutDoneEvaluation(eval)
		s.Host.Event("done_criteria_unchecked", map[string]any{"investigation_id": run.ID, "unchecked": true})
		run.DoneEvaluationID = eval.ID
		return run, nil
	}
	normalized, err := done.Normalize(*criteria)
	if err != nil {
		return run, err
	}
	metrics := map[string]float64{
		"pattern_count": float64(len(run.Patterns) + len(run.ConfirmedPatterns)),
		"holdout_count": float64(len(run.HoldoutIDs)),
	}
	if run.NoPattern {
		metrics["no_pattern"] = 1
	}
	eval.ContractHash = normalized.Hash
	eval.Results = done.Evaluate(normalized, done.Context{Metrics: metrics, ArtifactRoot: ArtifactDir(eval.TenantID, eval.SubjectKind, eval.SubjectID), Now: now})
	eval.Passed = done.AllPassed(eval.Results)
	if eval.Passed {
		eval.Status = model.DoneStatusPassed
	} else {
		eval.Status = model.DoneStatusIncomplete
		run.Status, run.State = model.InvestigationIncomplete, model.InvestigationIncomplete
		run.Error = "done-criteria checks failed"
	}
	_ = s.Host.Store().PutDoneEvaluation(eval)
	run.DoneEvaluationID = eval.ID
	run.DoneCriteria = &normalized
	for _, result := range eval.Results {
		s.Host.Event("done_check", map[string]any{
			"evaluation_id": eval.ID, "investigation_id": run.ID, "check_id": result.CheckID, "kind": result.Kind,
			"expected": result.Expected, "observed": result.Observed, "passed": result.Passed, "timestamp": result.Timestamp,
		})
	}
	return run, nil
}

// ListDoneEvaluations returns stored evaluations for a subject.
func (s *Service) ListDoneEvaluations(subjectKind, subjectID string) ([]model.DoneEvaluation, error) {
	return s.Host.Store().ListDoneEvaluations(subjectKind, subjectID)
}

// GetDoneEvaluation loads one evaluation.
func (s *Service) GetDoneEvaluation(id string) (model.DoneEvaluation, error) {
	got, err := s.Host.Store().GetDoneEvaluation(id)
	if err != nil {
		return model.DoneEvaluation{}, err
	}
	if got == nil {
		return model.DoneEvaluation{}, fmt.Errorf("unknown done evaluation %s", id)
	}
	return *got, nil
}

// ValidateDoneCriteria checks a submitted contract.
func ValidateDoneCriteria(criteria model.DoneCriteria) (model.DoneCriteria, error) {
	return done.Normalize(criteria)
}
