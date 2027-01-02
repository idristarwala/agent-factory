package runtime

import (
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func normalizeEscalation(cfg model.EscalationConfig) model.EscalationConfig {
	return NormalizeEscalation(cfg)
}

func triggerEnabled(cfg model.EscalationConfig, trigger string) bool {
	return TriggerEnabled(cfg, trigger)
}

func (r *Runner) EscalationProvider(d model.Domain) providers.Provider {
	if r.host.EscalationProvider() != nil {
		return r.host.EscalationProvider()
	}
	cfg := normalizeEscalation(d.Escalation)
	if cfg.TargetProvider != "" || cfg.TargetModel != "" {
		if p := providers.SelectNamed(cfg.TargetProvider, cfg.TargetModel, "", "", "worker"); p != nil {
			return r.host.ChargeTeam(p)
		}
	}
	return r.host.ProviderFor("worker")
}

func (r *Runner) DetectEscalationTrigger(c model.Case, d model.Domain, facts []model.Evidence, prop model.Proposal, runs []model.SpecialistRun) string {
	cfg := normalizeEscalation(d.Escalation)
	if !cfg.Enabled {
		return ""
	}
	if cfg.OfflineTrigger != "" && contains(cfg.Triggers, cfg.OfflineTrigger) {
		return cfg.OfflineTrigger
	}
	if contains(cfg.Triggers, "low_confidence") && prop.Doubt >= cfg.ConfidenceThreshold {
		return "low_confidence"
	}
	if contains(cfg.Triggers, "repeated_tool_errors") && ToolErrorCount(c.ToolTraces) >= cfg.ToolErrorThreshold {
		return "repeated_tool_errors"
	}
	if contains(cfg.Triggers, "conflicting_evidence") && (ConflictingEvidence(facts) || ConflictingSpecialists(runs)) {
		return "conflicting_evidence"
	}
	if contains(cfg.Triggers, "verifier_rejection") && (prop.VerifierVerdict == model.VerifierReject || prop.VerifierVerdict == "escalated") {
		return "verifier_rejection"
	}
	return ""
}

func (r *Runner) MaybeEscalate(c model.Case, d model.Domain, req providers.Request, facts []model.Evidence, lessons []string, prop model.Proposal, forced string) (model.Proposal, error) {
	cfg := normalizeEscalation(d.Escalation)
	if !cfg.Enabled {
		return prop, nil
	}
	fresh, err := r.host.GetCase(c.ID)
	if err == nil {
		c = fresh
	}
	if c.EscalationCount >= cfg.MaxEscalations {
		return prop, nil
	}
	policy := NormalizeSwarmPolicy(d.SwarmPolicy, d.SpecialistPolicy)
	state, _ := r.LoadSwarmState(c)
	if policy.MaxCaseTokens > 0 && state.Tokens >= policy.MaxCaseTokens {
		r.host.Event("model_escalation_capped", map[string]any{"case_id": c.ID, "reason": "max_case_tokens"})
		return prop, nil
	}
	if !d.UnlimitedSpending && d.SpecialistPolicy.MaxCostUSD > 0 && state.Telemetry.ModelCost != nil {
		spent := 0.0
		for _, cost := range state.Telemetry.ModelCost {
			spent += cost
		}
		if spent >= d.SpecialistPolicy.MaxCostUSD {
			r.host.Event("model_escalation_capped", map[string]any{"case_id": c.ID, "reason": "max_cost_usd"})
			return prop, nil
		}
	}
	trigger := forced
	if trigger == "" {
		var runs []model.SpecialistRun
		if c.SpecialistTraceID != "" {
			if traces, listErr := r.ListSpecialistTraces(c.ID, d.ID); listErr == nil && len(traces) > 0 {
				runs = traces[len(traces)-1].Runs
			}
		}
		trigger = r.DetectEscalationTrigger(c, d, facts, prop, runs)
	}
	if trigger == "" {
		return prop, nil
	}
	from := first(c.CurrentModel, providers.ModelOf(r.host.ProviderFor("worker")))
	target := r.EscalationProvider(d)
	to := first(cfg.TargetModel, providers.ModelOf(target))
	preserved := append([]model.ToolTrace{}, c.ToolTraces...)
	if c.Metadata == nil {
		c.Metadata = map[string]any{}
	}
	c.Metadata["preserved_tool_traces"] = preserved
	c.Metadata["escalated_model"] = to
	_ = r.host.Save("case", c.ID, c)

	reviseReq := req
	reviseReq.Purpose = "escalate"
	reviseReq.Instructions = strings.TrimSpace(req.Instructions + "\nThis case escalated after " + trigger + ". Reuse completed read-only tool traces; do not re-run them. Completed traces: " + fmt.Sprint(TraceSummaries(preserved)))
	var resp providers.Response
	if target.Name() == "offline" {
		resp, err = r.host.Complete(d, reviseReq, facts, lessons)
	} else {
		resp, err = target.Complete(providers.WithCallReason(r.live(c.ID), "escalation:"+trigger), reviseReq)
		r.host.RecordModelCall(d.ID, "escalation", target, resp)
	}
	if err != nil {
		return prop, err
	}
	usage := tokenUsageFrom(resp.Usage)
	cost := r.host.UsageCostFor(d, resp.Usage, 0, target)
	state, _ = r.LoadSwarmState(c)
	if state.Telemetry.ModelUsage == nil {
		state.Telemetry.ModelUsage = map[string]model.TokenUsage{}
	}
	if state.Telemetry.ModelCost == nil {
		state.Telemetry.ModelCost = map[string]float64{}
	}
	state.Telemetry.Trigger = trigger
	state.Telemetry.FromModel = from
	state.Telemetry.ToModel = to
	state.Telemetry.Escalations = c.EscalationCount + 1
	state.Telemetry.PreservedTraces = len(preserved)
	state.Telemetry.ModelUsage[to] = addUsage(state.Telemetry.ModelUsage[to], usage)
	state.Telemetry.ModelCost[to] += cost
	_ = r.SaveSwarmState(c, state, false)

	if resp.Parsed == nil {
		resp.Parsed = providers.ExtractJSONObject(resp.Text)
	}
	if resp.Parsed != nil && resp.Parsed["answer"] != nil {
		prop.Answer = resp.Parsed["answer"]
		if reasons := stringSlice(resp.Parsed["reasons"]); len(reasons) > 0 {
			prop.Reasons = reasons
		}
		prop.Doubt = asFloat(resp.Parsed["doubt"])
	}
	prop.Escalated = true
	if prop.ID != "" {
		_ = r.host.Save("proposal", prop.ID, prop)
	}

	c.EscalationCount++
	c.CurrentModel = to
	c.UpdatedAt = r.host.Clock().NowISO()
	_ = r.host.Save("case", c.ID, c)
	_, _ = r.AppendBoard(c, d, "worker", "escalation", model.BoardKindHandoff,
		fmt.Sprintf("escalated %s -> %s trigger=%s preserved_traces=%d", from, to, trigger, len(preserved)),
		nil, nil, usage, false)
	r.host.Event("model_escalation", map[string]any{
		"case_id": c.ID, "trigger": trigger, "from_model": from, "to_model": to,
		"tokens": usage.TotalTokens, "cost": cost, "preserved_traces": len(preserved),
		"escalations": c.EscalationCount,
	})
	return prop, nil
}

func preservedTrace(c model.Case, name string, args map[string]any) (model.ToolTrace, bool) {
	return PreservedTrace(c, name, args)
}
