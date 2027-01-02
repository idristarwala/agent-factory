package runtime

import (
	"context"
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

// TurnTools lists every tool a turn may offer, including await_approval.
func (r *Runner) TurnTools(d model.Domain, rt *CapabilityRuntime) ([]RegisteredTool, error) {
	tools, err := r.LoopTools(d, rt)
	if err != nil {
		return nil, err
	}
	return append(tools, r.ApprovalTools(d)...), nil
}

// refreshTurnTools lists the tools again after a capability changed. It keeps the
// current list when a tool server cannot be read; withdrawn tools stay refused.
func (r *Runner) refreshTurnTools(d model.Domain, rt *CapabilityRuntime, current []RegisteredTool) []RegisteredTool {
	tools, err := r.TurnTools(d, rt)
	if err != nil {
		return current
	}
	return tools
}

func (r *Runner) PausedTurnError(c model.Case, pending model.DeferredToolRequest) error {
	return model.PausedTurnError{
		CaseID: c.ID, DeferredID: pending.ID, Kind: pending.Kind,
		Status:  first(string(c.Condition), "waiting_for_person"),
		Message: "case is paused for deferred tool " + pending.ID + "; resolve it with POST /api/deferred/" + pending.ID + "/resolve before sending another turn",
		Resolve: "POST /api/deferred/" + pending.ID + "/resolve",
	}
}

// HandleDeferredPause parks a tool call that asked to wait. In autonomous mode no
// person will answer, so the arbiter does. Nothing in the payload counts as its
// verdict, because the payload comes from the tool or the model.
func (r *Runner) HandleDeferredPause(ctx context.Context, c model.Case, d model.Domain, runID string, turn int, call providers.ToolCall, payload map[string]any) (model.DeferredToolRequest, map[string]any, bool, error) {
	kind := deferredKind(payload)
	mode := domainGovernanceMode(d)
	if kind == model.DeferredKindHumanApproval && mode == model.GovernanceAutonomous {
		receipt := r.host.ArbitrateDeferred(ctx, c, d, model.DeferredToolRequest{
			CaseID: c.ID, RunID: runID, Turn: turn, ToolName: call.Function.Name, ToolCallID: call.ID, Kind: kind, Request: payload,
		}, pausedCallArgs(call.Function.Arguments))
		out := map[string]any{
			"approved": receipt.Approved, "arbiter": true, "governance_mode": mode, "audited": true, "deferred": false,
			"reason": receipt.Reason, "receipt_id": receipt.ID,
		}
		return model.DeferredToolRequest{}, out, true, nil
	}
	req, err := r.PauseForDeferred(c, runID, turn, call, payload)
	return req, nil, false, err
}

// pausedCallArgs reads the arguments of a paused call. It never returns nil,
// because nil means that the call itself was not found.
func pausedCallArgs(raw string) map[string]any {
	if args := parseToolArgs(raw); args != nil {
		return args
	}
	return map[string]any{}
}

// pausedCallArgsFrom finds the paused call in the saved conversation. It returns
// nil when the call is not there.
func pausedCallArgsFrom(c model.Case, req model.DeferredToolRequest) map[string]any {
	for i := len(c.Messages) - 1; i >= 0; i-- {
		for _, call := range c.Messages[i].ToolCalls {
			if call.ID == req.ToolCallID && call.Function.Name == req.ToolName {
				return pausedCallArgs(call.Function.Arguments)
			}
		}
	}
	return nil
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
		if fallback == model.DeferredFallbackEscalate {
			r.host.Event("deferred_escalated", map[string]any{"deferred_id": req.ID, "case_id": req.CaseID})
			_, _ = r.host.SetCondition(c, model.CaseWaitingForPerson, "deferred approval escalated after timeout")
			n++
			continue
		}
		approved, actor := false, "timeout"
		output := map[string]any{"fallback": fallback, "timed_out": true}
		if fallback == model.DeferredFallbackAutoArbitrate {
			receipt := r.host.ArbitrateDeferred(r.host.CallContext(c.ID), c, d, req, pausedCallArgsFrom(c, req))
			approved, actor = receipt.Approved, "arbiter"
			output["arbiter"], output["reason"], output["receipt_id"] = true, receipt.Reason, receipt.ID
			// A person may have answered while the arbiter was thinking.
			if current, err := r.GetDeferred(req.ID); err != nil || current.Status != model.DeferredPending {
				continue
			}
		}
		output["approved"] = approved
		_, _ = r.ResolveDeferredInternal(req.ID, actor, model.DeferredToolResult{Approved: approved, Output: output})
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
