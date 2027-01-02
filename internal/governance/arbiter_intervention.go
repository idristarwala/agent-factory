package governance

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/redact"
)

// InterventionContext carries non-case context (finding, materiality, causal,
// and counterfactual simulation evidence) for finding-driven arbitration.
type InterventionContext struct {
	FindingID   string           `json:"finding_id"`
	FindingType string           `json:"finding_type,omitempty"`
	Summary     string           `json:"summary,omitempty"`
	Scope       map[string]any   `json:"scope,omitempty"`
	Materiality map[string]any   `json:"materiality,omitempty"`
	Causal      map[string]any   `json:"causal,omitempty"`
	Simulation  map[string]any   `json:"simulation,omitempty"`
	Evidence    []map[string]any `json:"evidence,omitempty"`
}

// ArbitrateIntervention judges a finding-driven intervention without requiring
// a fabricated Case or Decision. It fails closed whenever no arbiter verdict
// can be obtained or the verdict is not explicitly "approve".
func (s *Service) ArbitrateIntervention(ctx context.Context, d model.Domain, iv InterventionContext, targetName string, params map[string]any, action *model.Action) error {
	if ctx == nil {
		ctx = s.callContext("")
	}
	ctx, span := obs.StartStep(ctx, "review.arbiter", obs.WithAttrs("agent_factory.review.role", "arbiter", "agent_factory.review.subject", first(targetName, iv.FindingID)))
	defer span.End()
	traced := *s
	traced.arbiterSpan = span
	_, err := traced.arbitrateIntervention(ctx, d, iv, targetName, params, action)
	return err
}

func (s *Service) arbitrateIntervention(ctx context.Context, d model.Domain, iv InterventionContext, targetName string, params map[string]any, action *model.Action) (model.ArbiterReceipt, error) {
	subject := first(targetName, iv.FindingID)
	if action != nil && subject == "" {
		subject = action.ID
	}
	receipt := model.ArbiterReceipt{
		ID:        ids.New("arb"),
		CaseID:    "",
		DomainID:  d.ID,
		Subject:   subject,
		Policy:    model.DestructivePolicyArbitrate,
		Verdict:   model.ArbiterVerdictReject,
		CreatedAt: s.clock().NowISO(),
	}
	if len(iv.Evidence) == 0 && len(iv.Materiality) == 0 {
		receipt.Reason = "intervention arbiter requires supporting evidence or materiality"
		receipt.Source = "fail_closed"
		return s.finishArbiterReceipt(d, receipt, fmt.Errorf("arbiter rejected intervention %s: %s", subject, receipt.Reason))
	}
	provider, selectErr := s.destructiveArbiterProvider(d)
	if provider != nil {
		receipt.Provider = provider.Name()
		receipt.Model = providers.ModelOf(provider)
	}
	if selectErr != "" {
		receipt.Reason = selectErr
		receipt.Source = "fail_closed"
		return s.finishArbiterReceipt(d, receipt, fmt.Errorf("arbiter rejected intervention %s: %s", subject, receipt.Reason))
	}
	if !arbiterConfigured(s, d, provider) {
		if provider != nil && provider.Name() == "offline" && !s.factoryHasLiveProvider() {
			return s.offlineDestructiveVerdict(model.Case{}, d, destructiveProposal{Subject: subject, Kind: "intervention", Target: targetName, Params: params, Action: action}, receipt)
		}
		receipt.Reason = "arbiter model is not configured"
		receipt.Source = "fail_closed"
		return s.finishArbiterReceipt(d, receipt, fmt.Errorf("arbiter rejected intervention %s: %s", subject, receipt.Reason))
	}
	if provider.Name() == "offline" {
		if s.factoryHasLiveProvider() {
			receipt.Reason = "offline arbiter is not allowed on a live factory"
			receipt.Source = "fail_closed"
			return s.finishArbiterReceipt(d, receipt, fmt.Errorf("arbiter rejected intervention %s: %s", subject, receipt.Reason))
		}
		return s.offlineDestructiveVerdict(model.Case{}, d, destructiveProposal{Subject: subject, Kind: "intervention", Target: targetName, Params: params, Action: action}, receipt)
	}

	reserve := d.UnitCosts["arbiter"]
	if reserve == 0 {
		reserve = d.UnitCosts["propose"]
	}
	if reserve == 0 {
		reserve = 0.01
	}
	reservation, err := s.ReserveBudget(d.ID, reserve)
	if err != nil {
		receipt.Reason = "budget exhausted"
		receipt.Source = "fail_closed"
		return s.finishArbiterReceipt(d, receipt, fmt.Errorf("arbiter rejected intervention %s: %s", subject, receipt.Reason))
	}

	callCtx, cancel := context.WithTimeout(ctx, s.arbiterTimeout())
	defer cancel()

	req := s.interventionArbiterRequest(d, iv, targetName, params, action)
	resp, callErr := s.completeArbiter(callCtx, iv.FindingID, provider, req)
	s.recordModelCall(d.ID, "arbiter", provider, resp)
	_ = s.settleArbiterCall(d, provider, reservation, reserve, resp.Usage, callErr != nil || resp.Failed)
	receipt.CostUSD = usageCostModel(d, resp.Usage, 0, providers.ModelOf(provider))
	receipt.Usage = usageFields(resp.Usage)
	receipt.Source = "model"

	if callErr != nil {
		receipt.Reason = arbiterCallReason(callCtx, callErr)
		return s.finishArbiterReceipt(d, receipt, fmt.Errorf("arbiter rejected intervention %s: %s", subject, receipt.Reason))
	}
	if resp.Failed {
		receipt.Reason = first(resp.FailureReason, "arbiter model failed")
		return s.finishArbiterReceipt(d, receipt, fmt.Errorf("arbiter rejected intervention %s: %s", subject, receipt.Reason))
	}
	if resp.Truncated {
		receipt.Reason = "arbiter verdict was truncated"
		return s.finishArbiterReceipt(d, receipt, fmt.Errorf("arbiter rejected intervention %s: %s", subject, receipt.Reason))
	}

	parsed := strictArbiterJSON(resp)
	verdict, reason, confidence, ok := parseArbiterVerdict(parsed)
	if !ok {
		receipt.Reason = "arbiter verdict was unparseable"
		return s.finishArbiterReceipt(d, receipt, fmt.Errorf("arbiter rejected intervention %s: %s", subject, receipt.Reason))
	}
	receipt.Verdict = verdict
	receipt.Reason = reason
	receipt.Confidence = confidence
	receipt.Approved = verdict == model.ArbiterVerdictApprove
	if !receipt.Approved {
		return s.finishArbiterReceipt(d, receipt, fmt.Errorf("arbiter rejected intervention %s", subject))
	}
	return s.finishArbiterReceipt(d, receipt, nil)
}

func (s *Service) interventionArbiterRequest(d model.Domain, iv InterventionContext, targetName string, params map[string]any, action *model.Action) providers.Request {
	proposed := map[string]any{
		"kind":       "intervention",
		"target":     targetName,
		"parameters": params,
	}
	if action != nil {
		proposed["id"] = action.ID
		proposed["reversibility"] = action.Reversibility
		proposed["authorization_id"] = action.AuthorizationID
	}
	snapshot := map[string]any{
		"finding": map[string]any{
			"id":      iv.FindingID,
			"type":    iv.FindingType,
			"summary": iv.Summary,
			"scope":   iv.Scope,
		},
		"materiality":     iv.Materiality,
		"causal":          iv.Causal,
		"simulation":      iv.Simulation,
		"evidence":        iv.Evidence,
		"proposed_action": proposed,
		"rules": map[string]any{
			"goal":               d.Goal,
			"skill":              d.Skill,
			"allowed_actions":    d.AllowedActions,
			"checks":             d.Checks,
			"destructive_policy": model.DestructivePolicyArbitrate,
		},
	}
	var normalized any = snapshot
	if raw, err := json.Marshal(snapshot); err == nil {
		var decoded any
		if err := json.Unmarshal(raw, &decoded); err == nil {
			normalized = decoded
		}
	}
	return providers.Request{
		Purpose: "arbiter_intervention",
		Instructions: s.withRolePrompt(d.ID, "arbiter",
			"You are the arbiter for a finding-driven intervention. You receive the finding, materiality, causal estimate, simulation context, evidence, proposed action parameters, and domain rules. Approve only when the intervention is justified by the evidence and domain rules. Return JSON with keys verdict (approve or reject), reason, and confidence (0 to 1). Any other answer is treated as reject."),
		Snapshot:       asMap(redact.Value(normalized)),
		JSONSchema:     arbiterVerdictSchema(),
		JSONSchemaName: "agent_factory_arbiter_verdict",
	}
}

// GateIntervention applies the domain's governance mode (autonomous, hybrid, or
// human_governed) to a finding-driven intervention without requiring a Case.
func (s *Service) GateIntervention(ctx context.Context, d model.Domain, iv InterventionContext, targetName string, params map[string]any, action *model.Action, hasHumanApproval bool) error {
	mode := DomainGovernanceMode(d)
	switch mode {
	case model.GovernanceHumanGoverned:
		if !hasHumanApproval {
			return s.refuse("Execute", "human_governed mode requires human approval for finding-driven interventions")
		}
		return nil
	case model.GovernanceHybrid:
		if hasHumanApproval {
			return nil
		}
		var act model.Action
		if action != nil {
			act = *action
		} else {
			act.Target = targetName
		}
		if actionLooksDestructive(d, act, params) {
			return s.refuse("Execute", "hybrid mode requires human approval for destructive finding-driven interventions")
		}
		return s.ArbitrateIntervention(ctx, d, iv, targetName, params, action)
	case model.GovernanceAutonomous:
		policy := strings.ToLower(strings.TrimSpace(normalizeTrustLadder(d.TrustLadder).DestructivePolicy))
		switch policy {
		case model.DestructivePolicyDeny:
			s.event("destructive_denied", map[string]any{"finding_id": iv.FindingID, "subject": first(targetName, iv.FindingID), "governance_mode": mode, "actor_id": "arbiter"})
			return s.refuse("Execute", fmt.Sprintf("intervention %s is denied by autonomous policy", first(targetName, iv.FindingID)))
		case model.DestructivePolicyAllow, model.DestructivePolicyApprove:
			s.event("arbiter_deferred_decision", map[string]any{
				"finding_id": iv.FindingID, "subject": first(targetName, iv.FindingID),
				"approved": true, "governance_mode": mode, "actor_id": "policy", "policy": policy,
			})
			return nil
		case model.DestructivePolicyArbitrate:
			if err := s.ArbitrateIntervention(ctx, d, iv, targetName, params, action); err != nil {
				return s.refuse("Execute", err.Error())
			}
			return nil
		default:
			return s.refuse("Execute", fmt.Sprintf("intervention %s is denied by autonomous policy", first(targetName, iv.FindingID)))
		}
	default:
		return s.refuse("Execute", "unknown governance mode "+string(mode))
	}
}
