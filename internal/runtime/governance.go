package runtime

import (
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func (r *Runner) OfferAwaitApproval(d model.Domain) bool {
	return domainGovernanceMode(d) != model.GovernanceAutonomous
}

func (r *Runner) ApprovalTools(d model.Domain) []RegisteredTool {
	if !r.OfferAwaitApproval(d) {
		return nil
	}
	return []RegisteredTool{r.BuiltinAwaitApproval()}
}

func (r *Runner) PausedTurnError(c model.Case, pending model.DeferredToolRequest) error {
	return model.PausedTurnError{
		CaseID: c.ID, DeferredID: pending.ID, Kind: pending.Kind,
		Status:  first(string(c.Condition), "waiting_for_person"),
		Message: "case is paused for deferred tool " + pending.ID + "; resolve it with POST /api/deferred/" + pending.ID + "/resolve before sending another turn",
		Resolve: "POST /api/deferred/" + pending.ID + "/resolve",
	}
}

func (r *Runner) HandleDeferredPause(c model.Case, d model.Domain, runID string, turn int, call providers.ToolCall, payload map[string]any) (model.DeferredToolRequest, map[string]any, bool, error) {
	kind := deferredKind(payload)
	mode := domainGovernanceMode(d)
	if kind == model.DeferredKindHumanApproval && mode == model.GovernanceAutonomous {
		approved := !strings.EqualFold(fmtSprint(payload["arbiter"]), "reject")
		if strings.EqualFold(d.Arbiter.OfflineVerdict, "reject") {
			approved = false
		}
		out := map[string]any{"approved": approved, "arbiter": true, "governance_mode": mode, "audited": true, "deferred": false}
		r.host.Event("arbiter_deferred_decision", map[string]any{
			"case_id": c.ID, "tool_call_id": call.ID, "approved": approved, "governance_mode": mode, "actor_id": "arbiter", "run_id": runID, "turn": turn,
		})
		return model.DeferredToolRequest{}, out, true, nil
	}
	req, err := r.PauseForDeferred(c, runID, turn, call, payload)
	return req, nil, false, err
}

func fmtSprint(v any) string {
	if v == nil {
		return ""
	}
	s, _ := v.(string)
	return s
}

func (r *Runner) ResolveDeferredInternal(id, actorID string, result model.DeferredToolResult) (TurnResult, error) {
	req, err := r.GetDeferred(id)
	if err != nil {
		return TurnResult{}, err
	}
	if req.Status != model.DeferredPending {
		return TurnResult{}, r.host.Refuse("Deferred", "deferred request is already "+req.Status)
	}
	if result.Output == nil {
		result.Output = map[string]any{}
	}
	result.Output["approved"] = result.Approved
	req.Status = model.DeferredResolved
	req.Result = result.Output
	req.ResolvedAt = r.host.Clock().NowISO()
	req.ResolvedBy = actorID
	if err := r.host.Store().PutDeferred(req); err != nil {
		return TurnResult{}, err
	}
	r.host.Event("deferred_resume", map[string]any{
		"case_id": req.CaseID, "run_id": req.RunID, "deferred_id": req.ID, "approved": result.Approved, "actor_id": actorID,
	})
	c, err := r.host.GetCase(req.CaseID)
	if err != nil {
		return TurnResult{}, err
	}
	if c.Condition == model.CaseWaitingForPerson || c.Condition == model.CaseWaitingForOutside {
		if _, err := r.host.SetCondition(c, model.CaseInProgress, "deferred tool resumed"); err != nil {
			return TurnResult{}, err
		}
	}
	return r.ResumeDeferredTurn(req, result)
}

// ExpireDeferredPauses applies the hybrid timeout fallback.
func (r *Runner) ExpireDeferredPauses() (int, error) {
	pending, err := r.host.Store().ListDeferred(model.DeferredPending, "")
	if err != nil {
		return 0, err
	}
	n := 0
	now := r.host.Clock().Now()
	for _, req := range pending {
		if req.Kind != model.DeferredKindHumanApproval {
			continue
		}
		c, err := r.host.GetCase(req.CaseID)
		if err != nil {
			continue
		}
		d, err := r.host.GetDomain(c.DomainID)
		if err != nil {
			continue
		}
		if domainGovernanceMode(d) != model.GovernanceHybrid {
			continue
		}
		created, parseErr := time.Parse(time.RFC3339Nano, req.CreatedAt)
		if parseErr != nil {
			created, parseErr = time.Parse(time.RFC3339, req.CreatedAt)
		}
		if parseErr != nil || now.Sub(created) < deferredTimeout(d) {
			continue
		}
		fallback := deferredFallback(d)
		approved := fallback == model.DeferredFallbackAutoArbitrate
		if fallback == model.DeferredFallbackEscalate {
			r.host.Event("deferred_escalated", map[string]any{"deferred_id": req.ID, "case_id": req.CaseID})
			_, _ = r.host.SetCondition(c, model.CaseWaitingForPerson, "deferred approval escalated after timeout")
			n++
			continue
		}
		_, _ = r.ResolveDeferredInternal(req.ID, "timeout", model.DeferredToolResult{
			Approved: approved, Output: map[string]any{"approved": approved, "fallback": fallback, "timed_out": true},
		})
		r.host.Event("deferred_timeout", map[string]any{"deferred_id": req.ID, "fallback": fallback, "approved": approved})
		n++
	}
	return n, nil
}

func IsPausedTurn(err error) (model.PausedTurnError, bool) {
	if err == nil {
		return model.PausedTurnError{}, false
	}
	paused, ok := err.(model.PausedTurnError)
	return paused, ok
}

var _ = errs.Refuse
