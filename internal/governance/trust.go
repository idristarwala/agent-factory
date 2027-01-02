package governance

import (
	"context"
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/redact"
)

const defaultTrustAgent = "worker"

// normalizeToolTier trims a declared tier and accepts "not-yet" for "not_yet".
func normalizeToolTier(tier string) string {
	tier = strings.TrimSpace(tier)
	if tier == "not-yet" {
		return model.ToolTierNotYet
	}
	return tier
}

func normalizeTrustLadder(cfg model.TrustLadderConfig) model.TrustLadderConfig {
	if cfg.PromoteAfterSuccesses <= 0 {
		cfg.PromoteAfterSuccesses = 3
	}
	if cfg.MaxFailures <= 0 {
		cfg.MaxFailures = 2
	}
	switch tier := normalizeToolTier(cfg.DefaultTier); tier {
	case model.ToolTierAllowed, model.ToolTierNotYet, model.ToolTierNever:
		cfg.DefaultTier = tier
	default:
		if cfg.Enabled {
			cfg.DefaultTier = model.ToolTierAllowed
		}
	}
	switch strings.TrimSpace(cfg.SecretPolicy) {
	case model.SecretPolicyFlag, model.SecretPolicyBlock:
	default:
		if cfg.Enabled {
			cfg.SecretPolicy = model.SecretPolicyBlock
		}
	}
	switch strings.TrimSpace(cfg.DestructivePolicy) {
	case model.DestructivePolicyAllow, model.DestructivePolicyDeny, model.DestructivePolicyArbitrate, model.DestructivePolicyApprove:
		cfg.DestructivePolicy = strings.TrimSpace(cfg.DestructivePolicy)
	default:
		// Unset or unknown policy is deny. Autonomous mode must not inherit
		// permission to send, pay, or delete.
		cfg.DestructivePolicy = model.DestructivePolicyDeny
	}
	switch strings.TrimSpace(cfg.NotYetDispatch) {
	case model.NotYetDispatchDeny:
		cfg.NotYetDispatch = model.NotYetDispatchDeny
	default:
		cfg.NotYetDispatch = model.NotYetDispatchAllow
	}
	if cfg.Tools == nil {
		cfg.Tools = map[string]string{}
	}
	return cfg
}

func trustLadderActive(d model.Domain) bool {
	cfg := d.TrustLadder
	tier := normalizeToolTier(cfg.DefaultTier)
	return cfg.Enabled || len(cfg.Tools) > 0 || len(cfg.Never) > 0 || tier == model.ToolTierNotYet || tier == model.ToolTierNever
}

func declaredToolTier(d model.Domain, toolName string) string {
	cfg := normalizeTrustLadder(d.TrustLadder)
	name := strings.TrimSpace(toolName)
	for _, never := range cfg.Never {
		if strings.EqualFold(strings.TrimSpace(never), name) {
			return model.ToolTierNever
		}
	}
	if tier, ok := cfg.Tools[name]; ok {
		switch tier = normalizeToolTier(tier); tier {
		case model.ToolTierAllowed, model.ToolTierNotYet, model.ToolTierNever:
			return tier
		}
	}
	if !trustLadderActive(d) {
		return model.ToolTierAllowed
	}
	return cfg.DefaultTier
}

func (s *Service) CurrentToolTier(d model.Domain, agentID, toolName string) string {
	declared := declaredToolTier(d, toolName)
	if declared == model.ToolTierNever {
		return model.ToolTierNever
	}
	if s == nil || s.store() == nil || d.ID == "" {
		return declared
	}
	if agentID == "" {
		agentID = defaultTrustAgent
	}
	rec, err := s.store().GetToolTrust(d.ID, agentID, toolName)
	if err != nil || rec == nil || strings.TrimSpace(rec.Tier) == "" {
		return declared
	}
	if rec.Tier == model.ToolTierNever {
		return model.ToolTierNever
	}
	return rec.Tier
}

func (s *Service) ensureToolTrust(d model.Domain, agentID, toolName string) (model.ToolTrustRecord, error) {
	if agentID == "" {
		agentID = defaultTrustAgent
	}
	if rec, err := s.store().GetToolTrust(d.ID, agentID, toolName); err != nil {
		return model.ToolTrustRecord{}, err
	} else if rec != nil {
		return *rec, nil
	}
	rec := model.ToolTrustRecord{
		ID: d.ID + ":" + agentID + ":" + toolName, DomainID: d.ID, AgentID: agentID, ToolName: toolName,
		Tier: declaredToolTier(d, toolName), UpdatedAt: s.clock().NowISO(),
	}
	return rec, s.store().PutToolTrust(rec)
}

func (s *Service) recordTierChange(d model.Domain, agentID, toolName, from, to, reason string) error {
	change := model.ToolTierChange{
		ID: ids.New("tier"), DomainID: d.ID, AgentID: agentID, ToolName: toolName,
		FromTier: from, ToTier: to, Reason: reason, CreatedAt: s.clock().NowISO(),
	}
	if err := s.store().PutTierChange(change); err != nil {
		return err
	}
	s.event("tool_tier_change", map[string]any{
		"domain_id": d.ID, "agent_id": agentID, "tool_name": toolName,
		"from_tier": from, "to_tier": to, "reason": reason,
	})
	return nil
}

// ToolTier returns the current tier for a tool in a domain.
func (s *Service) ToolTier(domainID, agentID, toolName string) (string, error) {
	d, err := s.getDomain(domainID)
	if err != nil {
		return "", err
	}
	return s.CurrentToolTier(d, agentID, toolName), nil
}

// ListToolTrust lists persisted track records for a domain.
func (s *Service) ListToolTrust(domainID string) ([]model.ToolTrustRecord, error) {
	return s.store().ListToolTrust(domainID)
}

// ListTierChanges lists recorded promotions and demotions.
func (s *Service) ListTierChanges(domainID string) ([]model.ToolTierChange, error) {
	return s.store().ListTierChanges(domainID)
}

// RecordToolOutcome updates the track record and may promote or demote the tool.
func (s *Service) RecordToolOutcome(domainID, agentID, toolName, outcome string) (model.ToolTrustRecord, error) {
	d, err := s.getDomain(domainID)
	if err != nil {
		return model.ToolTrustRecord{}, err
	}
	return s.ApplyToolOutcome(d, agentID, toolName, outcome)
}

func (s *Service) ApplyToolOutcome(d model.Domain, agentID, toolName, outcome string) (model.ToolTrustRecord, error) {
	if d.ID == "" || s.store() == nil {
		return model.ToolTrustRecord{}, nil
	}
	if !trustLadderActive(d) && declaredToolTier(d, toolName) != model.ToolTierNever {
		return model.ToolTrustRecord{DomainID: d.ID, AgentID: agentID, ToolName: toolName, Tier: model.ToolTierAllowed}, nil
	}
	if agentID == "" {
		agentID = defaultTrustAgent
	}
	rec, err := s.ensureToolTrust(d, agentID, toolName)
	if err != nil {
		return rec, err
	}
	if rec.Tier == model.ToolTierNever {
		return rec, nil
	}
	switch outcome {
	case "success":
		rec.Successes++
	case "failure":
		rec.Failures++
	case "violation":
		rec.Violations++
	case "secret":
		rec.SecretFindings++
	}
	cfg := normalizeTrustLadder(d.TrustLadder)
	from := rec.Tier
	clean := rec.Successes >= cfg.PromoteAfterSuccesses && rec.Failures == 0 && rec.Violations == 0 && rec.SecretFindings == 0
	if rec.Tier == model.ToolTierNotYet && clean {
		rec.Tier = model.ToolTierAllowed
	}
	if rec.Violations > 0 || rec.SecretFindings > 0 || rec.Failures >= cfg.MaxFailures {
		if rec.Tier == model.ToolTierAllowed {
			rec.Tier = model.ToolTierNotYet
		}
	}
	rec.UpdatedAt = s.clock().NowISO()
	if err := s.store().PutToolTrust(rec); err != nil {
		return rec, err
	}
	if rec.Tier != from {
		reason := "clean track record"
		if rec.Tier == model.ToolTierNotYet {
			reason = "policy violation, secret finding, or repeated failure"
		}
		_ = s.recordTierChange(d, agentID, toolName, from, rec.Tier, reason)
	}
	return rec, nil
}

func (s *Service) EnforceNeverAndNotYet(d model.Domain, agentID, toolName string) error {
	tier := s.CurrentToolTier(d, agentID, toolName)
	if tier == model.ToolTierNever {
		_, _ = s.ApplyToolOutcome(d, agentID, toolName, "violation")
		s.event("tool_refused", map[string]any{"domain_id": d.ID, "tool_name": toolName, "tier": tier, "reason": "never"})
		return fmt.Errorf("tool %s is on the never tier and cannot be dispatched", toolName)
	}
	cfg := normalizeTrustLadder(d.TrustLadder)
	if tier == model.ToolTierNotYet && cfg.NotYetDispatch == model.NotYetDispatchDeny {
		s.event("tool_refused", map[string]any{"domain_id": d.ID, "tool_name": toolName, "tier": tier, "reason": "not_yet"})
		return fmt.Errorf("tool %s is not-yet trusted and cannot be dispatched", toolName)
	}
	return nil
}

func (s *Service) ScanToolSecrets(d model.Domain, toolName string, payload any) ([]model.SecretFinding, any, error) {
	findings := redact.Scan(payload)
	redacted := redact.Value(payload)
	if len(findings) == 0 {
		return nil, redacted, nil
	}
	out := make([]model.SecretFinding, 0, len(findings))
	for _, item := range findings {
		out = append(out, model.SecretFinding{Kind: item.Kind, Path: item.Path, Excerpt: item.Excerpt})
	}
	s.event("tool_secret_finding", map[string]any{
		"domain_id": d.ID, "tool_name": toolName, "count": len(out), "findings": out,
	})
	policy := strings.TrimSpace(d.TrustLadder.SecretPolicy)
	if policy == "" && trustLadderActive(d) {
		policy = model.SecretPolicyBlock
	}
	if policy == model.SecretPolicyBlock {
		return out, redacted, fmt.Errorf("tool %s blocked: secret detected in input or output", toolName)
	}
	return out, redacted, nil
}

func destructiveVerbs(d model.Domain) []string {
	verbs := []string{"send", "pay", "delete", "publish", "overwrite"}
	verbs = append(verbs, d.TrustLadder.DestructiveActions...)
	verbs = append(verbs, d.Critic.IrreversibleVerbs...)
	return verbs
}

func matchesDestructive(name string, verbs []string) bool {
	lowered := strings.ToLower(strings.TrimSpace(name))
	if lowered == "" {
		return false
	}
	for _, verb := range verbs {
		verb = strings.ToLower(strings.TrimSpace(verb))
		if verb == "" {
			continue
		}
		if lowered == verb || strings.HasPrefix(lowered, verb+"_") || strings.HasSuffix(lowered, "_"+verb) || strings.Contains(lowered, "_"+verb+"_") {
			return true
		}
	}
	return false
}

func actionLooksDestructive(d model.Domain, action model.Action, content map[string]any) bool {
	verbs := destructiveVerbs(d)
	if action.Reversibility == model.Irreversible {
		return true
	}
	if matchesDestructive(action.Target, verbs) {
		return true
	}
	for key := range content {
		if matchesDestructive(key, verbs) {
			return true
		}
	}
	if kind, _ := content["action"].(string); matchesDestructive(kind, verbs) {
		return true
	}
	if kind, _ := content["kind"].(string); matchesDestructive(kind, verbs) {
		return true
	}
	return false
}

func toolLooksDestructive(d model.Domain, toolName string, args map[string]any) bool {
	verbs := destructiveVerbs(d)
	if matchesDestructive(toolName, verbs) {
		return true
	}
	for key := range args {
		if matchesDestructive(key, verbs) {
			return true
		}
	}
	return false
}

func actionCostUSD(action model.Action, content map[string]any) float64 {
	for _, key := range []string{"cost", "cost_usd", "amount", "price", "usd"} {
		if v, ok := content[key]; ok {
			switch n := v.(type) {
			case float64:
				return n
			case int:
				return float64(n)
			case int64:
				return float64(n)
			}
		}
	}
	_ = action
	return 0
}

func (s *Service) RequireDestructiveApproval(ctx context.Context, c model.Case, d model.Domain, proposal destructiveProposal) error {
	mode := DomainGovernanceMode(d)
	if mode == model.GovernanceAutonomous {
		policy := normalizeTrustLadder(d.TrustLadder).DestructivePolicy
		switch policy {
		case model.DestructivePolicyDeny:
			s.event("destructive_denied", map[string]any{"case_id": c.ID, "subject": proposal.Subject, "governance_mode": mode, "actor_id": "arbiter"})
			return fmt.Errorf("destructive action %s is denied by autonomous policy", proposal.Subject)
		case model.DestructivePolicyAllow, model.DestructivePolicyApprove:
			// allow and approve are explicit operator grants. They do not call a
			// model. approve means the owner already approved this class of action
			// for autonomous running; it is not a per-action arbiter verdict.
			s.event("arbiter_deferred_decision", map[string]any{
				"case_id": c.ID, "subject": proposal.Subject, "approved": true, "governance_mode": mode,
				"actor_id": "policy", "destructive": true, "policy": policy,
			})
			return nil
		case model.DestructivePolicyArbitrate:
			return s.ArbitrateDestructive(ctx, c, d, proposal)
		default:
			s.event("destructive_denied", map[string]any{"case_id": c.ID, "subject": proposal.Subject, "governance_mode": mode, "actor_id": "arbiter"})
			return fmt.Errorf("destructive action %s is denied by autonomous policy", proposal.Subject)
		}
	}
	return errNeedsApproval
}

var errNeedsApproval = fmt.Errorf("destructive action requires human approval")

func (s *Service) DestructiveToolGate(ctx context.Context, c model.Case, d model.Domain, toolName string, args map[string]any) (map[string]any, error) {
	if !toolLooksDestructive(d, toolName, args) {
		return nil, nil
	}
	if err := s.RequireDestructiveApproval(ctx, c, d, destructiveProposal{
		Subject: toolName, Kind: "tool", Target: toolName, Params: args,
	}); err != nil {
		if err == errNeedsApproval {
			return map[string]any{
				"deferred": true, "kind": model.DeferredKindHumanApproval,
				"reason": "destructive action " + toolName + " requires approval",
				"prompt": "Approve destructive tool " + toolName + "?",
			}, nil
		}
		return nil, err
	}
	return nil, nil
}

func (s *Service) DestructiveExecuteGate(c model.Case, d model.Domain, action model.Action, content map[string]any) error {
	if !actionLooksDestructive(d, action, content) {
		return nil
	}
	if err := s.RequireDestructiveApproval(s.callContext(c.ID), c, d, destructiveProposal{
		Subject: first(action.Target, action.ID), Kind: "action", Target: action.Target, Params: content, Action: &action,
	}); err != nil {
		if err == errNeedsApproval {
			if action.StandingPermissionID != "" {
				return s.refuse("Execute", "destructive send, pay, or delete requires a person; standing permission is not enough")
			}
			if action.AuthorizationID == "" {
				return s.refuse("Execute", "destructive action requires human approval")
			}
			return nil
		}
		return s.refuse("Execute", err.Error())
	}
	return nil
}
