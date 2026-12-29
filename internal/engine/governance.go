package engine

import (
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func domainGovernanceMode(d model.Domain) string {
	if mode := strings.TrimSpace(d.GovernanceMode); mode != "" {
		return mode
	}
	if mode := strings.TrimSpace(d.Memory.GovernanceMode); mode != "" {
		return mode
	}
	return model.GovernanceHybrid
}

func (f *Factory) offerAwaitApproval(d model.Domain) bool {
	return domainGovernanceMode(d) != model.GovernanceAutonomous
}

func (f *Factory) approvalTools(d model.Domain) []registeredTool {
	if !f.offerAwaitApproval(d) {
		return nil
	}
	return []registeredTool{f.builtinAwaitApproval()}
}

func deferredFallback(d model.Domain) string {
	switch strings.TrimSpace(d.DeferredPolicy.Fallback) {
	case model.DeferredFallbackEscalate, model.DeferredFallbackAutoArbitrate:
		return strings.TrimSpace(d.DeferredPolicy.Fallback)
	default:
		return model.DeferredFallbackDeny
	}
}

func deferredTimeout(d model.Domain) time.Duration {
	if d.DeferredPolicy.TimeoutSeconds > 0 {
		return time.Duration(d.DeferredPolicy.TimeoutSeconds) * time.Second
	}
	return 15 * time.Minute
}

func (f *Factory) pausedTurnError(c model.Case, pending model.DeferredToolRequest) error {
	return model.PausedTurnError{
		CaseID: c.ID, DeferredID: pending.ID, Kind: pending.Kind,
		Status:  first(string(c.Condition), "waiting_for_person"),
		Message: "case is paused for deferred tool " + pending.ID + "; resolve it with POST /api/deferred/" + pending.ID + "/resolve before sending another turn",
		Resolve: "POST /api/deferred/" + pending.ID + "/resolve",
	}
}

func (f *Factory) handleDeferredPause(c model.Case, d model.Domain, runID string, turn int, call providers.ToolCall, payload map[string]any) (model.DeferredToolRequest, map[string]any, bool, error) {
	kind := deferredKind(payload)
	mode := domainGovernanceMode(d)
	if kind == model.DeferredKindHumanApproval && mode == model.GovernanceAutonomous {
		approved := !strings.EqualFold(fmtSprint(payload["arbiter"]), "reject")
		if strings.EqualFold(d.Arbiter.OfflineVerdict, "reject") {
			approved = false
		}
		out := map[string]any{"approved": approved, "arbiter": true, "governance_mode": mode, "audited": true, "deferred": false}
		f.event("arbiter_deferred_decision", map[string]any{
			"case_id": c.ID, "tool_call_id": call.ID, "approved": approved, "governance_mode": mode, "actor_id": "arbiter", "run_id": runID, "turn": turn,
		})
		return model.DeferredToolRequest{}, out, true, nil
	}
	req, err := f.pauseForDeferred(c, runID, turn, call, payload)
	return req, nil, false, err
}

func fmtSprint(v any) string {
	if v == nil {
		return ""
	}
	s, _ := v.(string)
	return s
}

func (f *Factory) resolveDeferredInternal(id, actorID string, result model.DeferredToolResult) (TurnResult, error) {
	req, err := f.GetDeferred(id)
	if err != nil {
		return TurnResult{}, err
	}
	if req.Status != model.DeferredPending {
		return TurnResult{}, f.refuse("Deferred", "deferred request is already "+req.Status)
	}
	if result.Output == nil {
		result.Output = map[string]any{}
	}
	result.Output["approved"] = result.Approved
	req.Status = model.DeferredResolved
	req.Result = result.Output
	req.ResolvedAt = f.Clock.NowISO()
	req.ResolvedBy = actorID
	if err := f.Store.PutDeferred(req); err != nil {
		return TurnResult{}, err
	}
	f.event("deferred_resume", map[string]any{
		"case_id": req.CaseID, "run_id": req.RunID, "deferred_id": req.ID, "approved": result.Approved, "actor_id": actorID,
	})
	c, err := f.getCase(req.CaseID)
	if err != nil {
		return TurnResult{}, err
	}
	if c.Condition == model.CaseWaitingForPerson || c.Condition == model.CaseWaitingForOutside {
		if _, err := f.setCondition(c, model.CaseInProgress, "deferred tool resumed"); err != nil {
			return TurnResult{}, err
		}
	}
	return f.resumeDeferredTurn(req, result)
}

// ExpireDeferredPauses applies the hybrid timeout fallback.
func (f *Factory) ExpireDeferredPauses() (int, error) {
	pending, err := f.Store.ListDeferred(model.DeferredPending, "")
	if err != nil {
		return 0, err
	}
	n := 0
	now := f.Clock.Now()
	for _, req := range pending {
		if req.Kind != model.DeferredKindHumanApproval {
			continue
		}
		c, err := f.getCase(req.CaseID)
		if err != nil {
			continue
		}
		d, err := f.getDomain(c.DomainID)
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
			f.event("deferred_escalated", map[string]any{"deferred_id": req.ID, "case_id": req.CaseID})
			_, _ = f.setCondition(c, model.CaseWaitingForPerson, "deferred approval escalated after timeout")
			n++
			continue
		}
		_, _ = f.resolveDeferredInternal(req.ID, "timeout", model.DeferredToolResult{
			Approved: approved, Output: map[string]any{"approved": approved, "fallback": fallback, "timed_out": true},
		})
		f.event("deferred_timeout", map[string]any{"deferred_id": req.ID, "fallback": fallback, "approved": approved})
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
