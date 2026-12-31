package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/redact"
)

const defaultArbiterTimeout = 90 * time.Second

// destructiveProposal is the action the arbiter must judge.
type destructiveProposal struct {
	Subject string
	Kind    string
	Target  string
	Params  map[string]any
	Action  *model.Action
}

func (f *Factory) arbiterTimeout() time.Duration {
	if f != nil && f.ArbiterTimeout > 0 {
		return f.ArbiterTimeout
	}
	return defaultArbiterTimeout
}

func (f *Factory) destructiveArbiterProvider(d model.Domain) providers.Provider {
	if f != nil && f.ArbiterProvider != nil {
		return f.ArbiterProvider
	}
	cfg := d.Arbiter
	if cfg.Provider != "" || cfg.Model != "" {
		if p := providers.SelectNamed(cfg.Provider, cfg.Model, "", "", "arbiter"); p != nil {
			return p
		}
	}
	if f == nil {
		return nil
	}
	return f.ProviderFor("arbiter")
}

func arbiterConfigured(f *Factory, d model.Domain, provider providers.Provider) bool {
	if provider == nil {
		return false
	}
	if f != nil && f.ArbiterProvider != nil {
		return true
	}
	if strings.TrimSpace(d.Arbiter.Provider) != "" || strings.TrimSpace(d.Arbiter.Model) != "" {
		return true
	}
	if f == nil {
		return false
	}
	if f.Roles.Judge != nil && f.Roles.Judge != f.Roles.Default {
		return true
	}
	// A live default provider is enough: the arbiter role falls back to it.
	return provider.Name() != "" && provider.Name() != "offline"
}

func (f *Factory) arbitrateDestructive(ctx context.Context, c model.Case, d model.Domain, proposal destructiveProposal) error {
	receipt := model.ArbiterReceipt{
		ID: ids.New("arb"), CaseID: c.ID, DomainID: d.ID, Subject: proposal.Subject,
		Policy: model.DestructivePolicyArbitrate, Verdict: model.ArbiterVerdictReject,
		CreatedAt: f.Clock.NowISO(),
	}
	provider := f.destructiveArbiterProvider(d)
	if provider != nil {
		receipt.Provider = provider.Name()
		receipt.Model = providers.ModelOf(provider)
	}

	if !arbiterConfigured(f, d, provider) {
		if provider != nil && provider.Name() == "offline" {
			return f.offlineDestructiveVerdict(c, d, proposal, receipt)
		}
		receipt.Reason = "arbiter model is not configured"
		receipt.Source = "fail_closed"
		return f.finishArbiterReceipt(receipt, fmt.Errorf("arbiter rejected destructive action %s: %s", proposal.Subject, receipt.Reason))
	}

	if provider.Name() == "offline" {
		return f.offlineDestructiveVerdict(c, d, proposal, receipt)
	}

	reserve := d.UnitCosts["arbiter"]
	if reserve == 0 {
		reserve = d.UnitCosts["propose"]
	}
	if reserve == 0 {
		reserve = 0.01
	}
	reservation, err := f.ReserveBudget(d.ID, reserve)
	if err != nil {
		receipt.Reason = "budget exhausted"
		receipt.Source = "fail_closed"
		return f.finishArbiterReceipt(receipt, fmt.Errorf("arbiter rejected destructive action %s: %s", proposal.Subject, receipt.Reason))
	}

	if ctx == nil {
		ctx = f.callContext(c.ID)
	}
	callCtx, cancel := context.WithTimeout(ctx, f.arbiterTimeout())
	defer cancel()

	req := f.arbiterRequest(c, d, proposal)
	resp, callErr := f.completeProvider(callCtx, d, c.ID, provider, req)
	f.recordModelCall(d.ID, "arbiter", provider, resp)
	_ = f.settleModelCall(d, "arbiter", reservation, reserve, resp.Usage, callErr != nil || resp.Failed)
	receipt.CostUSD = usageCostModel(d, resp.Usage, 0, providers.ModelOf(provider))
	receipt.Usage = usageFields(resp.Usage)
	receipt.Source = "model"

	if callErr != nil {
		receipt.Reason = arbiterCallReason(callCtx, callErr)
		return f.finishArbiterReceipt(receipt, fmt.Errorf("arbiter rejected destructive action %s: %s", proposal.Subject, receipt.Reason))
	}
	if resp.Failed {
		receipt.Reason = first(resp.FailureReason, "arbiter model failed")
		return f.finishArbiterReceipt(receipt, fmt.Errorf("arbiter rejected destructive action %s: %s", proposal.Subject, receipt.Reason))
	}
	if resp.Truncated {
		receipt.Reason = "arbiter verdict was truncated"
		return f.finishArbiterReceipt(receipt, fmt.Errorf("arbiter rejected destructive action %s: %s", proposal.Subject, receipt.Reason))
	}

	parsed := resp.Parsed
	if parsed == nil {
		parsed = providers.ExtractJSONObject(resp.Text)
	}
	verdict, reason, confidence, ok := parseArbiterVerdict(parsed)
	if !ok {
		receipt.Reason = "arbiter verdict was unparseable"
		return f.finishArbiterReceipt(receipt, fmt.Errorf("arbiter rejected destructive action %s: %s", proposal.Subject, receipt.Reason))
	}
	receipt.Verdict = verdict
	receipt.Reason = reason
	receipt.Confidence = confidence
	receipt.Approved = verdict == model.ArbiterVerdictApprove
	if !receipt.Approved {
		return f.finishArbiterReceipt(receipt, fmt.Errorf("arbiter rejected destructive action %s", proposal.Subject))
	}
	return f.finishArbiterReceipt(receipt, nil)
}

func (f *Factory) offlineDestructiveVerdict(_ model.Case, d model.Domain, proposal destructiveProposal, receipt model.ArbiterReceipt) error {
	receipt.Source = "offline_fixture"
	receipt.Provider = "offline"
	receipt.Model = "offline"
	verdict := strings.ToLower(strings.TrimSpace(d.Arbiter.OfflineVerdict))
	switch verdict {
	case model.ArbiterVerdictApprove, "allow":
		receipt.Verdict = model.ArbiterVerdictApprove
		receipt.Approved = true
		receipt.Reason = "offline fixture approved the destructive action"
		receipt.Confidence = 1
		return f.finishArbiterReceipt(receipt, nil)
	case model.ArbiterVerdictReject, "deny":
		receipt.Verdict = model.ArbiterVerdictReject
		receipt.Reason = "offline fixture rejected the destructive action"
		receipt.Confidence = 1
		return f.finishArbiterReceipt(receipt, fmt.Errorf("arbiter rejected destructive action %s", proposal.Subject))
	default:
		receipt.Reason = "offline arbiter has no fixture verdict"
		receipt.Source = "fail_closed"
		return f.finishArbiterReceipt(receipt, fmt.Errorf("arbiter rejected destructive action %s: %s", proposal.Subject, receipt.Reason))
	}
}

func (f *Factory) arbiterRequest(c model.Case, d model.Domain, proposal destructiveProposal) providers.Request {
	facts, _ := f.caseFacts(c)
	action := map[string]any{
		"kind": proposal.Kind, "subject": proposal.Subject, "target": proposal.Target, "parameters": proposal.Params,
	}
	if proposal.Action != nil {
		action["id"] = proposal.Action.ID
		action["reversibility"] = proposal.Action.Reversibility
		action["authorization_id"] = proposal.Action.AuthorizationID
	}
	snapshot := map[string]any{
		"case": map[string]any{
			"id": c.ID, "domain_id": c.DomainID, "kind": c.Kind, "members": c.Members,
			"input": c.Input, "condition": c.Condition, "plan_goal": c.PlanGoal,
		},
		"proposed_action": action,
		"rules": map[string]any{
			"goal": d.Goal, "skill": d.Skill, "allowed_actions": d.AllowedActions,
			"checks": d.Checks, "destructive_policy": model.DestructivePolicyArbitrate,
		},
		"evidence": factDocs(facts),
	}
	req := providers.Request{
		Purpose: "arbiter_destructive",
		Instructions: f.withRolePrompt(d.ID, "arbiter",
			"You are the arbiter for a destructive action. You receive the case, the proposed action and its parameters, the domain rules, and the evidence. Approve only when the action is justified by the evidence and the rules. Return JSON with keys verdict (approve or reject), reason, and confidence (0 to 1). Any other answer is treated as reject."),
		Snapshot:   asMap(redact.Value(snapshot)),
		JSONSchema: arbiterVerdictSchema(), JSONSchemaName: "agent_factory_arbiter_verdict",
	}
	return req
}

func arbiterVerdictSchema() map[string]any {
	return map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []any{"verdict", "reason", "confidence"},
		"properties": map[string]any{
			"verdict":    map[string]any{"type": "string", "enum": []any{model.ArbiterVerdictApprove, model.ArbiterVerdictReject}},
			"reason":     map[string]any{"type": "string"},
			"confidence": map[string]any{"type": "number"},
		},
	}
}

func parseArbiterVerdict(parsed map[string]any) (string, string, float64, bool) {
	if parsed == nil {
		return "", "", 0, false
	}
	verdict := strings.ToLower(strings.TrimSpace(fmt.Sprint(parsed["verdict"])))
	if verdict != model.ArbiterVerdictApprove && verdict != model.ArbiterVerdictReject {
		return "", "", 0, false
	}
	reason := strings.TrimSpace(fmt.Sprint(parsed["reason"]))
	if reason == "" || reason == "<nil>" {
		return "", "", 0, false
	}
	if _, ok := parsed["confidence"]; !ok {
		return "", "", 0, false
	}
	confidence, ok := numericConfidence(parsed["confidence"])
	if !ok {
		return "", "", 0, false
	}
	return verdict, reason, confidence, true
}

func numericConfidence(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	default:
		return 0, false
	}
}

func arbiterCallReason(ctx context.Context, err error) string {
	if err == nil {
		return "arbiter model error"
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return "arbiter model timed out"
	}
	var perr *providers.ProviderError
	if errors.As(err, &perr) && perr.Kind == providers.ErrTimeout {
		return "arbiter model timed out"
	}
	return "arbiter model error: " + err.Error()
}

func (f *Factory) finishArbiterReceipt(receipt model.ArbiterReceipt, result error) error {
	if receipt.CreatedAt == "" {
		receipt.CreatedAt = f.Clock.NowISO()
	}
	if err := f.save("arbiter_receipt", receipt.ID, receipt); err != nil {
		f.event("arbiter_destructive_verdict", arbiterEventBody(receipt, false, "receipt save failed"))
		return fmt.Errorf("arbiter rejected destructive action %s: receipt save failed", receipt.Subject)
	}
	f.event("arbiter_destructive_verdict", arbiterEventBody(receipt, receipt.Approved, receipt.Reason))
	f.event("arbiter_deferred_decision", map[string]any{
		"case_id": receipt.CaseID, "subject": receipt.Subject, "approved": receipt.Approved,
		"governance_mode": model.GovernanceAutonomous, "actor_id": "arbiter", "destructive": true,
		"receipt_id": receipt.ID, "model": receipt.Model, "reason": receipt.Reason, "cost_usd": receipt.CostUSD,
	})
	return result
}

func arbiterEventBody(receipt model.ArbiterReceipt, approved bool, reason string) map[string]any {
	return map[string]any{
		"receipt_id": receipt.ID, "case_id": receipt.CaseID, "domain_id": receipt.DomainID,
		"subject": receipt.Subject, "policy": receipt.Policy, "verdict": receipt.Verdict,
		"reason": reason, "confidence": receipt.Confidence, "approved": approved,
		"provider": receipt.Provider, "model": receipt.Model, "cost_usd": receipt.CostUSD,
		"usage": receipt.Usage, "source": receipt.Source, "actor_id": "arbiter",
		"governance_mode": model.GovernanceAutonomous, "destructive": true,
	}
}
