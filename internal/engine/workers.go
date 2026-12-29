package engine

import (
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

func (f *Factory) ClaimWork(workerID string, leaseSeconds float64) (*model.WorkItem, error) {
	if leaseSeconds == 0 {
		leaseSeconds = 30
	}
	token := ids.New("fence")
	leaseUntil := clock.Format(f.Clock.Now().Add(time.Duration(leaseSeconds * float64(time.Second))).UTC())
	return f.Store.ClaimWork(workerID, token, f.Clock.NowISO(), leaseUntil)
}

func (f *Factory) CompleteWork(workID, token string, result map[string]any) (bool, error) {
	ok, err := f.Store.CompleteWork(workID, token, result)
	if err != nil {
		return false, err
	}
	if !ok {
		f.event("late_worker_rejected", map[string]any{"work_id": workID, "reason": "fencing token does not match"})
	}
	return ok, nil
}

const maxWorkAttempts = 8

func (f *Factory) FailWork(workID, token string) error {
	raw, _ := f.Store.Get("work", workID)
	attempts := 1
	if raw != nil {
		attempts = int(asFloat(raw["attempts"]))
	}
	if attempts >= maxWorkAttempts {
		return f.Store.DeadLetterWork(workID, token)
	}
	shift := attempts
	if shift > 6 {
		shift = 6
	}
	delay := 1 << shift
	if delay > 60 {
		delay = 60
	}
	next := clock.Format(f.Clock.Now().Add(time.Duration(delay) * time.Second).UTC())
	return f.Store.FailWork(workID, token, next)
}

func (f *Factory) RenewLease(workID, token string, leaseSeconds float64) (bool, error) {
	if leaseSeconds == 0 {
		leaseSeconds = 30
	}
	leaseUntil := clock.Format(f.Clock.Now().Add(time.Duration(leaseSeconds * float64(time.Second))).UTC())
	return f.Store.RenewLease(workID, token, leaseUntil)
}

func (f *Factory) Recover() error {
	actions, err := store.FindTyped[model.Action](f.Store, "action", "state", string(model.ActionSent))
	if err != nil {
		return err
	}
	live, err := f.Store.LiveLeasedCases(f.Clock.NowISO())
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
		action.State = model.ActionUnknown
		if err := f.save("action", action.ID, action); err != nil {
			return err
		}
		receipt := model.Receipt{ID: ids.New("rcp"), ActionID: action.ID, Outcome: model.ReceiptUnknown, Proof: "restart: left as being sent", RecordedAt: f.Clock.NowISO()}
		if err := f.save("receipt", receipt.ID, receipt); err != nil {
			return err
		}
	}
	return f.Store.RecoverLeases(f.Clock.NowISO())
}

func (f *Factory) AdvanceCase(caseID string) (model.Case, error) {
	return f.AdvanceCaseFenced(caseID, "", "")
}

func (f *Factory) AdvanceCaseFenced(caseID, workID, fencingToken string) (model.Case, error) {
	c, err := f.getCase(caseID)
	if err != nil {
		return c, err
	}
	if workID != "" && fencingToken != "" {
		if ok, err := f.Store.WorkFenceMatches(workID, fencingToken); err != nil {
			return c, err
		} else if !ok {
			return c, f.refuse("Advance", "fencing token does not match")
		}
	}
	d, err := f.getDomain(c.DomainID)
	if err != nil {
		return c, err
	}
	if !c.Condition.Open() {
		return c, nil
	}
	if pending, _ := f.Store.PendingDeferredForCase(c.ID); pending != nil {
		return c, nil
	}
	if err := f.intakeBlocksWork("case", c.ID); err != nil {
		return c, nil
	}
	if c.Attempts >= d.MaxAttempts && c.ProposalID == "" {
		return f.setCondition(c, model.CaseWaitingForPerson, "attempt limit reached without a proposal")
	}
	if c.SnapshotID == "" {
		if _, err := f.Observe(c.ID, nil); err != nil {
			return c, err
		}
		c, _ = f.getCase(caseID)
	}
	if c.ProposalID == "" {
		prop, err := f.Propose(c.ID, "")
		if err != nil {
			updated, _ := f.getCase(caseID)
			if updated.Condition == model.CaseWaitingForPerson || updated.Condition == model.CaseFailed || !updated.Condition.Open() {
				return updated, nil
			}
			return updated, err
		}
		if _, err := f.Check(prop.ID, nil); err != nil {
			return f.getCase(caseID)
		}
		if workID != "" && fencingToken != "" {
			if ok, err := f.Store.WorkFenceMatches(workID, fencingToken); err != nil {
				return c, err
			} else if !ok {
				return c, f.refuse("Advance", "fencing token does not match")
			}
		}
		return f.getCase(caseID)
	}
	return c, nil
}
