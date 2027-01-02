package lessons

import (
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/model"
)

const (
	// maxRollbackAttempts is how often the loop tries before a person has to act.
	maxRollbackAttempts = 6
	firstRollbackWait   = time.Minute
	longestRollbackWait = time.Hour
	alertRollback       = "rollback_failed"
	alertDeadLetter     = "rollback_dead_letter"
)

// CloseOutcomeAfterRecord scores a new outcome and acts on the score. It returns
// what failed. The outcome itself is already stored, so a failure is recorded and
// reported and does not undo it.
func (s *Service) CloseOutcomeAfterRecord(d model.Domain, in OutcomeInput, out model.LiveOutcome, pred model.LivePrediction, matched bool) []string {
	if !OutcomeAutonomyOn(d) || out.Censored || out.Unmatched && in.FindingID == "" && in.ActionID == "" {
		return nil
	}
	score, err := s.ScoreOutcomeRecord(d, in, out, pred, matched)
	if err != nil {
		return []string{s.noteLoopError(d, "score", model.OutcomeScore{OutcomeID: out.ID, ActionID: in.ActionID, FindingID: in.FindingID}, err)}
	}
	if score.ID == "" || (score.Kind == model.OutcomeKindAction && score.ActionResult == "") {
		return nil
	}
	failed := s.closeScore(d, score, out)
	if err := s.FeedOutcomePolicy(d); err != nil {
		failed = append(failed, s.noteLoopError(d, "policy", score, err))
	}
	return failed
}

// closeScore applies one score to trust, the action, and the rules behind it. A
// step that fails does not stop the next one.
func (s *Service) closeScore(d model.Domain, score model.OutcomeScore, out model.LiveOutcome) []string {
	var failed []string
	if _, err := s.ApplyTrustFromScores(d, score.FindingType); err != nil {
		failed = append(failed, s.noteLoopError(d, "trust", score, err))
	}
	if score.Kind == model.OutcomeKindAction && score.ActionResult == model.ActionDegraded && score.ActionID != "" {
		if err := s.RollbackDegradedAction(d, score, out); err != nil {
			failed = append(failed, s.noteLoopError(d, "rollback", score, err))
		}
	}
	if err := s.PauseHarmfulOutcomeRules(d, score); err != nil {
		failed = append(failed, s.noteLoopError(d, "pause_rules", score, err))
	}
	return failed
}

// noteLoopError keeps a failed step in the audit trail and returns its text.
func (s *Service) noteLoopError(d model.Domain, step string, score model.OutcomeScore, err error) string {
	text := step + ": " + err.Error()
	s.Host.Event("outcome_loop_error", map[string]any{"domain_id": d.ID, "step": step, "action_id": score.ActionID, "error": err.Error()})
	if auditErr := s.AppendOutcomeAudit(model.OutcomeAuditEntry{
		DomainID: d.ID, Kind: "loop_error", FindingType: score.FindingType, FindingID: score.FindingID,
		ActionID: score.ActionID, OutcomeID: score.OutcomeID, ScoreID: score.ID,
		Detail: map[string]any{"step": step, "error": err.Error()},
	}); auditErr != nil {
		text += " (and it could not be audited: " + auditErr.Error() + ")"
	}
	return text
}

func decodeRollbacks(rows []map[string]any) ([]model.OutcomeRollback, error) {
	out := make([]model.OutcomeRollback, 0, len(rows))
	for _, raw := range rows {
		rb, err := decode[model.OutcomeRollback](raw)
		if err != nil {
			return nil, err
		}
		out = append(out, rb)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt < out[j].CreatedAt })
	return out, nil
}

func (s *Service) listRollbacks(domainID string) ([]model.OutcomeRollback, error) {
	rows, err := s.Host.FindDomain("outcome_rollback", domainID)
	if err != nil {
		return nil, err
	}
	return decodeRollbacks(rows)
}

func (s *Service) rollbackFor(domainID, actionID string) (model.OutcomeRollback, bool, error) {
	all, err := s.listRollbacks(domainID)
	if err != nil {
		return model.OutcomeRollback{}, false, err
	}
	for i := len(all) - 1; i >= 0; i-- {
		if all[i].ActionID == actionID {
			return all[i], true, nil
		}
	}
	return model.OutcomeRollback{}, false, nil
}

// refuseWhileRollbackIsOpen stops new actions of a finding type whose last harm
// is not known to be reversed.
func (s *Service) refuseWhileRollbackIsOpen(tx *sql.Tx, domainID, findingType string) error {
	var rows []map[string]any
	var err error
	if tx != nil {
		rows, err = s.Store().FindTx(tx, "outcome_rollback", "domain_id", domainID)
	} else {
		rows, err = s.Host.FindDomain("outcome_rollback", domainID)
	}
	if err != nil {
		return err
	}
	all, err := decodeRollbacks(rows)
	if err != nil {
		return err
	}
	for _, rb := range all {
		if rb.Status != model.RollbackSucceeded && rb.FindingType == findingType {
			return s.Host.Refuse("Execute", "new actions of finding type "+findingType+" are paused until the rollback of action "+rb.ActionID+" is done")
		}
	}
	return nil
}

// RollbackDegradedAction reverses an action that made things worse. The rollback
// is saved before the target is called, and one that does not work is tried again
// by RetryRollbacks.
func (s *Service) RollbackDegradedAction(d model.Domain, score model.OutcomeScore, out model.LiveOutcome) error {
	action, err := s.Host.GetAction(score.ActionID)
	if err != nil {
		return err
	}
	if action.DomainID != d.ID {
		return s.Host.Refuse("OutcomeAutonomy", "cannot reverse an action from another domain")
	}
	s.shared().rollbackMu.Lock()
	defer s.shared().rollbackMu.Unlock()
	if rb, ok, err := s.rollbackFor(d.ID, action.ID); err != nil {
		return err
	} else if ok {
		if rb.Status == model.RollbackSucceeded {
			return nil
		}
		return s.Host.Refuse("OutcomeAutonomy", "the rollback of action "+action.ID+" is still open: "+rb.Proof)
	}
	if action.State != model.ActionConfirmed {
		return nil
	}
	rb := model.OutcomeRollback{
		ID: "orb_" + action.ID, DomainID: d.ID, ActionID: action.ID, OutcomeID: out.ID, ScoreID: score.ID,
		FindingType: s.FindingTypeForAction(d, action), Status: model.RollbackPending,
		Reason: "post-action metric degraded beyond the configured threshold", CreatedAt: s.Clock().NowISO(),
	}
	if len(score.GuardrailsBreached) > 0 {
		rb.Reason = guardrailsAgainst([]model.OutcomeScore{score})
	}
	if err := s.Host.Save("outcome_rollback", rb.ID, rb); err != nil {
		return err
	}
	return s.tryRollback(d, rb)
}

// RetryRollbacks looks at every open rollback whose time has come. It also picks
// up a degraded action whose rollback was never started, such as after a crash.
func (s *Service) RetryRollbacks(d model.Domain) (done, failed int, problems []string) {
	note := func(actionID string, err error) {
		failed++
		problems = append(problems, s.noteLoopError(d, "rollback", model.OutcomeScore{ActionID: actionID}, err))
	}
	all, err := s.listRollbacks(d.ID)
	if err != nil {
		note("", err)
		return done, failed, problems
	}
	started := map[string]bool{}
	for _, rb := range all {
		started[rb.ActionID] = true
		if rb.Status == model.RollbackSucceeded || !s.rollbackDue(rb) {
			continue
		}
		s.shared().rollbackMu.Lock()
		err := s.tryRollback(d, rb)
		s.shared().rollbackMu.Unlock()
		switch {
		case errors.Is(err, errStillDeadLetter):
		case err != nil:
			note(rb.ActionID, err)
		default:
			done++
		}
	}
	scores, err := s.ListOutcomeScores(d.ID, "")
	if err != nil {
		note("", err)
		return done, failed, problems
	}
	for _, score := range scores {
		if score.ActionID == "" || score.ActionResult != model.ActionDegraded || started[score.ActionID] {
			continue
		}
		started[score.ActionID] = true
		if action, err := s.Host.GetAction(score.ActionID); err != nil || action.State != model.ActionConfirmed {
			continue
		}
		if err := s.RollbackDegradedAction(d, score, model.LiveOutcome{ID: score.OutcomeID}); err != nil {
			note(score.ActionID, err)
		} else {
			done++
		}
	}
	return done, failed, problems
}

func (s *Service) rollbackDue(rb model.OutcomeRollback) bool {
	at, err := time.Parse(clock.RFC3339FixedNano, rb.NextAttemptAt)
	return err != nil || !s.Clock().Now().Before(at)
}

// errStillDeadLetter means a person has not acted yet on a rollback that ran out
// of retries. It is no new failure.
var errStillDeadLetter = errors.New("the rollback waits for a person")

// tryRollback makes one attempt. The caller holds rollbackMu.
//
// An unknown rollback may have worked, so it is never simply sent again. The
// target's state decides: the earlier values mean it worked, the delivered values
// mean it did not, and anything else stays unknown.
func (s *Service) tryRollback(d model.Domain, rb model.OutcomeRollback) error {
	action, err := s.Host.GetAction(rb.ActionID)
	if err != nil {
		return err
	}
	if rb.FindingType == "" {
		rb.FindingType = s.FindingTypeForAction(d, action)
	}
	if action.State == model.ActionUnknown && !rb.DeadLetter {
		switch s.readRollback(action, rb) {
		case model.RollbackSucceeded:
			if action, err = s.markUndone(action, rb); err != nil {
				return err
			}
		case model.RollbackFailed:
			action.State = model.ActionConfirmed
			if err := s.Host.Save("action", action.ID, action); err != nil {
				return err
			}
		}
	}
	switch action.State {
	case model.ActionUndone:
		return s.finishRollback(d, rb, first(rb.Proof, "the change was reversed"))
	case model.ActionDidNotHappen:
		return s.finishRollback(d, rb, "the change is not in effect, so there is nothing to reverse")
	}
	if rb.DeadLetter {
		return errStillDeadLetter
	}
	if action.State == model.ActionUnknown {
		return s.postponeRollback(d, rb, model.RollbackUnknown, "the target does not show whether the change was reversed")
	}
	undone, undoErr := s.Host.ReverseDelivery(action.ID, model.OutcomeLoopActor, rb.Reason)
	switch {
	case undoErr == nil && undone.State == model.ActionUndone:
		return s.finishRollback(d, rb, "automatic rollback restored the prior state")
	case errs.IsConflict(undoErr) && strings.Contains(undoErr.Error(), "already undone"):
		// The target reversed it earlier and only the answer was lost.
		if _, err := s.markUndone(action, rb); err != nil {
			return err
		}
		return s.finishRollback(d, rb, undoErr.Error())
	case undone.State == model.ActionUnknown:
		return s.postponeRollback(d, rb, model.RollbackUnknown, first(errorText(undoErr), "rollback outcome is unknown"))
	default:
		return s.postponeRollback(d, rb, model.RollbackFailed, first(errorText(undoErr), "rollback did not apply"))
	}
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func (s *Service) markUndone(action model.Action, rb model.OutcomeRollback) (model.Action, error) {
	action.State, action.UndoneBy, action.UndoReason, action.UndoneAt = model.ActionUndone, model.OutcomeLoopActor, rb.Reason, s.Clock().NowISO()
	if err := s.Host.Save("action", action.ID, action); err != nil {
		return action, err
	}
	s.AttributeUndoDrift(action)
	return action, nil
}

// readRollback reads from the target whether an unknown rollback worked. Only the
// values the action changed count, and only when they are all there to see.
func (s *Service) readRollback(action model.Action, rb model.OutcomeRollback) string {
	tgt := s.Host.TargetFor(action.Target)
	if tgt == nil {
		return model.RollbackUnknown
	}
	state, err := tgt.ReadState()
	if err != nil {
		return model.RollbackUnknown
	}
	reversed, standing := 0, 0
	for name, sent := range action.Content {
		was, had := action.PriorState[name]
		now, visible := state[name]
		if had && fmt.Sprint(was) == fmt.Sprint(sent) {
			continue
		}
		switch {
		case visible && fmt.Sprint(now) == fmt.Sprint(sent):
			standing++
		case visible && had && fmt.Sprint(now) == fmt.Sprint(was):
			reversed++
		default:
			// A value that is gone may just not be reported by this target.
			return model.RollbackUnknown
		}
	}
	switch {
	case reversed > 0 && standing == 0:
		return model.RollbackSucceeded
	case standing > 0 && reversed == 0:
		tried, err := time.Parse(clock.RFC3339FixedNano, rb.UpdatedAt)
		if err != nil || s.Clock().Now().Sub(tried).Seconds() < tgt.Capabilities().LongestDelaySeconds {
			return model.RollbackUnknown
		}
		return model.RollbackFailed
	default:
		return model.RollbackUnknown
	}
}

func (s *Service) finishRollback(d model.Domain, rb model.OutcomeRollback, proof string) error {
	rb.Status, rb.Proof, rb.NextAttemptAt, rb.DeadLetter, rb.UpdatedAt = model.RollbackSucceeded, proof, "", false, s.Clock().NowISO()
	rb.Attempts++
	if err := s.Host.Save("outcome_rollback", rb.ID, rb); err != nil {
		return err
	}
	if raw, err := s.Store().Get("outcome_alert", alertID(rb)); err != nil {
		return err
	} else if raw != nil {
		alert, err := decode[model.OutcomeAlert](raw)
		if err != nil {
			return err
		}
		alert.ResolvedAt = s.Clock().NowISO()
		if err := s.Host.Save("outcome_alert", alert.ID, alert); err != nil {
			return err
		}
	}
	if err := s.showCanaryPause(d, rb.FindingType); err != nil {
		return err
	}
	return s.auditRollback(d, rb)
}

// postponeRollback keeps a rollback that did not work for the next pass, tells a
// person, and returns the failure.
func (s *Service) postponeRollback(d model.Domain, rb model.OutcomeRollback, status, proof string) error {
	now := s.Clock().Now()
	rb.Status, rb.Proof, rb.UpdatedAt = status, proof, s.Clock().NowISO()
	rb.Attempts++
	kind, message := alertRollback, fmt.Sprintf("The rollback of action %s is %s and will be tried again: %s", rb.ActionID, status, proof)
	if rb.Attempts >= maxRollbackAttempts {
		rb.DeadLetter, rb.NextAttemptAt = true, ""
		kind, message = alertDeadLetter, fmt.Sprintf("The rollback of action %s is %s after %d tries, so a person has to reverse or settle it: %s", rb.ActionID, status, rb.Attempts, proof)
	} else {
		wait := min(firstRollbackWait<<(rb.Attempts-1), longestRollbackWait)
		rb.NextAttemptAt = now.Add(wait).UTC().Format(clock.RFC3339FixedNano)
	}
	if err := s.Host.Save("outcome_rollback", rb.ID, rb); err != nil {
		return err
	}
	alert := model.OutcomeAlert{
		ID: alertID(rb), DomainID: d.ID, FindingType: rb.FindingType, ActionID: rb.ActionID, RollbackID: rb.ID,
		Kind: kind, Message: message, CreatedAt: s.Clock().NowISO(),
	}
	failure := s.Host.Refuse("OutcomeAutonomy", "automatic rollback "+status+": "+proof)
	s.Host.Event("outcome_alert", map[string]any{"domain_id": d.ID, "finding_type": rb.FindingType, "action_id": rb.ActionID, "kind": kind, "message": message})
	return errors.Join(failure, s.Host.Save("outcome_alert", alert.ID, alert), s.showCanaryPause(d, rb.FindingType), s.auditRollback(d, rb))
}

func alertID(rb model.OutcomeRollback) string { return "oal_" + rb.ID }

func (s *Service) auditRollback(d model.Domain, rb model.OutcomeRollback) error {
	return s.AppendOutcomeAudit(model.OutcomeAuditEntry{
		DomainID: d.ID, Kind: "rollback", FindingType: rb.FindingType,
		ActionID: rb.ActionID, OutcomeID: rb.OutcomeID, ScoreID: rb.ScoreID, RollbackID: rb.ID,
		Detail: map[string]any{"status": rb.Status, "proof": rb.Proof, "reason": rb.Reason, "attempts": rb.Attempts, "dead_letter": rb.DeadLetter},
	})
}

// showCanaryPause keeps the pause visible on the trust record. The open rollback
// itself is what stops new actions.
func (s *Service) showCanaryPause(d model.Domain, findingType string) error {
	all, err := s.listRollbacks(d.ID)
	if err != nil {
		return err
	}
	why := ""
	for _, rb := range all {
		if rb.FindingType == findingType && rb.Status != model.RollbackSucceeded {
			why = "the rollback of action " + rb.ActionID + " is " + rb.Status
		}
	}
	trust := s.LoadTrust(d.ID, findingType)
	if trust.CanaryPaused == why {
		return nil
	}
	trust.CanaryPaused = why
	return s.SaveTrust(trust)
}

// OpenOutcomeAlerts lists what a person should look at, newest first.
func (s *Service) OpenOutcomeAlerts(domainID string) ([]model.OutcomeAlert, error) {
	rows, err := s.Host.FindDomain("outcome_alert", domainID)
	if err != nil {
		return nil, err
	}
	var out []model.OutcomeAlert
	for _, raw := range rows {
		alert, err := decode[model.OutcomeAlert](raw)
		if err != nil {
			return nil, err
		}
		if alert.ResolvedAt == "" {
			out = append(out, alert)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt > out[j].CreatedAt })
	return out, nil
}
