package engine

import (
	"time"

	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
)

func (f *Factory) ClaimWork(workerID string, leaseSeconds float64) (*model.WorkItem, error) {
	if leaseSeconds == 0 {
		leaseSeconds = 30
	}
	token := ids.New("fence")
	leaseUntil := f.Clock.Now().Add(time.Duration(leaseSeconds * float64(time.Second))).UTC().Format(time.RFC3339Nano)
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

func (f *Factory) FailWork(workID, token string) error {
	raw, _ := f.Store.Get("work", workID)
	attempts := 1
	if raw != nil {
		attempts = int(asFloat(raw["attempts"]))
	}
	delay := 1 << attempts
	if delay > 60 {
		delay = 60
	}
	next := f.Clock.Now().Add(time.Duration(delay) * time.Second).UTC().Format(time.RFC3339Nano)
	return f.Store.FailWork(workID, token, next)
}

func (f *Factory) RenewLease(workID, token string, leaseSeconds float64) (bool, error) {
	if leaseSeconds == 0 {
		leaseSeconds = 30
	}
	leaseUntil := f.Clock.Now().Add(time.Duration(leaseSeconds * float64(time.Second))).UTC().Format(time.RFC3339Nano)
	return f.Store.RenewLease(workID, token, leaseUntil)
}

func (f *Factory) Recover() error {
	actions, err := f.Store.All("action")
	if err != nil {
		return err
	}
	for _, raw := range actions {
		action, err := decode[model.Action](raw)
		if err != nil {
			continue
		}
		if action.State == model.ActionSent {
			action.State = model.ActionUnknown
			if err := f.save("action", action.ID, action); err != nil {
				return err
			}
			receipt := model.Receipt{ID: ids.New("rcp"), ActionID: action.ID, Outcome: model.ReceiptUnknown, Proof: "restart: left as being sent", RecordedAt: f.Clock.NowISO()}
			if err := f.save("receipt", receipt.ID, receipt); err != nil {
				return err
			}
		}
	}
	return f.Store.RecoverLeases(f.Clock.NowISO())
}

func (f *Factory) AdvanceCase(caseID string) (model.Case, error) {
	c, err := f.getCase(caseID)
	if err != nil {
		return c, err
	}
	d, err := f.getDomain(c.DomainID)
	if err != nil {
		return c, err
	}
	if !c.Condition.Open() {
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
		return f.getCase(caseID)
	}
	return c, nil
}
