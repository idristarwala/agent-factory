package runtime

import (
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/governance"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
)

const maxWorkAttempts = 8

func (r *Runner) ClaimWork(workerID string, leaseSeconds float64) (*model.WorkItem, error) {
	if leaseSeconds == 0 {
		leaseSeconds = 30
	}
	token := ids.New("fence")
	leaseUntil := clock.Format(r.host.Now().Add(time.Duration(leaseSeconds * float64(time.Second))).UTC())
	return r.host.ClaimWork(workerID, token, r.host.NowISO(), leaseUntil)
}

func (r *Runner) CompleteWork(workID, token string, result map[string]any) (bool, error) {
	ok, err := r.host.CompleteWork(workID, token, result)
	if err != nil {
		return false, err
	}
	if !ok {
		r.host.Event("late_worker_rejected", map[string]any{"work_id": workID, "reason": "fencing token does not match"})
	}
	return ok, nil
}

func (r *Runner) FailWork(workID, token string) error {
	raw, _ := r.host.Get("work", workID)
	attempts := 1
	if raw != nil {
		attempts = int(asFloat(raw["attempts"]))
	}
	if attempts >= maxWorkAttempts {
		return r.host.DeadLetterWork(workID, token)
	}
	shift := attempts
	if shift > 6 {
		shift = 6
	}
	delay := 1 << shift
	if delay > 60 {
		delay = 60
	}
	next := clock.Format(r.host.Now().Add(time.Duration(delay) * time.Second).UTC())
	return r.host.FailWork(workID, token, next)
}

func (r *Runner) RenewLease(workID, token string, leaseSeconds float64) (bool, error) {
	if leaseSeconds == 0 {
		leaseSeconds = 30
	}
	leaseUntil := clock.Format(r.host.Now().Add(time.Duration(leaseSeconds * float64(time.Second))).UTC())
	return r.host.RenewLease(workID, token, leaseUntil)
}

func (r *Runner) Recover() error {
	actions, err := r.host.SentActions()
	if err != nil {
		return err
	}
	live, err := r.host.LiveLeasedCases(r.host.NowISO())
	if err != nil {
		return err
	}
	for _, action := range actions {
		if action.State != model.ActionSent {
			continue
		}
		if live[action.CaseID] {
			continue
		}
		receipt := model.Receipt{ID: ids.New("rcp"), ActionID: action.ID, Outcome: model.ReceiptUnknown, Proof: "restart: left as being sent", RecordedAt: r.host.NowISO()}
		if err := r.host.InterruptAction(action.ID, receipt); err != nil {
			return err
		}
	}
	return r.host.RecoverLeases(r.host.NowISO())
}

func (r *Runner) AdvanceCase(caseID string) (model.Case, error) {
	return r.AdvanceCaseFenced(caseID, "", "")
}

func (r *Runner) AdvanceCaseFenced(caseID, workID, fencingToken string) (model.Case, error) {
	c, err := r.host.GetCase(caseID)
	if err != nil {
		return c, err
	}
	if workID != "" && fencingToken != "" {
		if ok, err := r.host.WorkFenceMatches(workID, fencingToken); err != nil {
			return c, err
		} else if !ok {
			return c, r.host.Refuse("Advance", "fencing token does not match")
		}
	}
	d, err := r.host.GetDomain(c.DomainID)
	if err != nil {
		return c, err
	}
	if !c.Condition.Open() {
		return c, nil
	}
	if r.host.PendingDeferred(c.ID) {
		return c, nil
	}
	if err := r.host.IntakeBlocksWork("case", c.ID); err != nil {
		return c, nil
	}
	if c.Attempts >= d.MaxAttempts && c.ProposalID == "" {
		return r.host.SetCondition(c, governance.NoAnswerCondition(d), "attempt limit reached without a proposal")
	}
	if c.SnapshotID == "" {
		if err := r.host.Observe(c.ID); err != nil {
			return c, err
		}
		c, _ = r.host.GetCase(caseID)
	}
	if c.ProposalID == "" {
		prop, err := r.host.Propose(c.ID)
		if err != nil {
			updated, _ := r.host.GetCase(caseID)
			if updated.Condition == model.CaseWaitingForPerson || updated.Condition == model.CaseFailed || !updated.Condition.Open() {
				return updated, nil
			}
			return updated, err
		}
		if err := r.host.Check(prop.ID); err != nil {
			return r.host.GetCase(caseID)
		}
		if workID != "" && fencingToken != "" {
			if ok, err := r.host.WorkFenceMatches(workID, fencingToken); err != nil {
				return c, err
			} else if !ok {
				return c, r.host.Refuse("Advance", "fencing token does not match")
			}
		}
	}
	// In an autonomous domain an agent settles the answer. Elsewhere it waits.
	return r.host.SettleAnswer(caseID)
}
