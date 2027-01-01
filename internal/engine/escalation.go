package engine

import (
	"context"
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/runtime"
)

func normalizeEscalation(cfg model.EscalationConfig) model.EscalationConfig {
	return runtime.NormalizeEscalation(cfg)
}

func triggerEnabled(cfg model.EscalationConfig, trigger string) bool {
	return runtime.TriggerEnabled(cfg, trigger)
}

func (f *Factory) escalationProvider(d model.Domain) providers.Provider {
	if f.EscalationProvider != nil {
		return f.EscalationProvider
	}
	cfg := normalizeEscalation(d.Escalation)
	if cfg.TargetProvider != "" || cfg.TargetModel != "" {
		if p := providers.SelectNamed(cfg.TargetProvider, cfg.TargetModel, "", "", "worker"); p != nil {
			return f.build.Charge(p, teamCalls)
		}
	}
	return f.ProviderFor("worker")
}

func (f *Factory) detectEscalationTrigger(c model.Case, d model.Domain, facts []model.Evidence, prop model.Proposal, runs []model.SpecialistRun) string {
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
	if contains(cfg.Triggers, "repeated_tool_errors") && runtime.ToolErrorCount(c.ToolTraces) >= cfg.ToolErrorThreshold {
		return "repeated_tool_errors"
	}
	if contains(cfg.Triggers, "conflicting_evidence") && (runtime.ConflictingEvidence(facts) || runtime.ConflictingSpecialists(runs)) {
		return "conflicting_evidence"
	}
	if contains(cfg.Triggers, "verifier_rejection") && (prop.VerifierVerdict == model.VerifierReject || prop.VerifierVerdict == "escalated") {
		return "verifier_rejection"
	}
	return ""
}

func (f *Factory) maybeEscalate(c model.Case, d model.Domain, req providers.Request, facts []model.Evidence, lessons []string, prop model.Proposal, forced string) (model.Proposal, error) {
	cfg := normalizeEscalation(d.Escalation)
	if !cfg.Enabled {
		return prop, nil
	}
	fresh, err := f.getCase(c.ID)
	if err == nil {
		c = fresh
	}
	if c.EscalationCount >= cfg.MaxEscalations {
		return prop, nil
	}
	policy := normalizeSwarmPolicy(d.SwarmPolicy, d.SpecialistPolicy)
	state, _ := f.loadSwarmState(c)
	if policy.MaxCaseTokens > 0 && state.Tokens >= policy.MaxCaseTokens {
		f.event("model_escalation_capped", map[string]any{"case_id": c.ID, "reason": "max_case_tokens"})
		return prop, nil
	}
	if !d.UnlimitedSpending && d.SpecialistPolicy.MaxCostUSD > 0 && state.Telemetry.ModelCost != nil {
		spent := 0.0
		for _, cost := range state.Telemetry.ModelCost {
			spent += cost
		}
		if spent >= d.SpecialistPolicy.MaxCostUSD {
			f.event("model_escalation_capped", map[string]any{"case_id": c.ID, "reason": "max_cost_usd"})
			return prop, nil
		}
	}
	trigger := forced
	if trigger == "" {
		var runs []model.SpecialistRun
		if c.SpecialistTraceID != "" {
			if traces, listErr := f.ListSpecialistTraces(c.ID, d.ID); listErr == nil && len(traces) > 0 {
				runs = traces[len(traces)-1].Runs
			}
		}
		trigger = f.detectEscalationTrigger(c, d, facts, prop, runs)
	}
	if trigger == "" {
		return prop, nil
	}
	from := first(c.CurrentModel, providers.ModelOf(f.ProviderFor("worker")))
	target := f.escalationProvider(d)
	to := first(cfg.TargetModel, providers.ModelOf(target))
	preserved := append([]model.ToolTrace{}, c.ToolTraces...)
	if c.Metadata == nil {
		c.Metadata = map[string]any{}
	}
	c.Metadata["preserved_tool_traces"] = preserved
	c.Metadata["escalated_model"] = to
	_ = f.save("case", c.ID, c)

	reviseReq := req
	reviseReq.Purpose = "escalate"
	reviseReq.Instructions = strings.TrimSpace(req.Instructions + "\nThis case escalated after " + trigger + ". Reuse completed read-only tool traces; do not re-run them. Completed traces: " + fmt.Sprint(runtime.TraceSummaries(preserved)))
	var resp providers.Response
	if target.Name() == "offline" {
		resp, err = f.complete(d, reviseReq, facts, lessons)
	} else {
		resp, err = target.Complete(context.Background(), reviseReq)
		f.recordModelCall(d.ID, "escalation", target, resp)
	}
	if err != nil {
		return prop, err
	}
	usage := tokenUsageFrom(resp.Usage)
	cost := f.usageCostFor(d, resp.Usage, 0, target)
	state, _ = f.loadSwarmState(c)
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
	_ = f.saveSwarmState(c, state, false)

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
		_ = f.save("proposal", prop.ID, prop)
	}

	c.EscalationCount++
	c.CurrentModel = to
	c.UpdatedAt = f.Clock.NowISO()
	_ = f.save("case", c.ID, c)
	_, _ = f.appendBoard(c, d, "worker", "escalation", model.BoardKindHandoff,
		fmt.Sprintf("escalated %s -> %s trigger=%s preserved_traces=%d", from, to, trigger, len(preserved)),
		nil, nil, usage, false)
	f.event("model_escalation", map[string]any{
		"case_id": c.ID, "trigger": trigger, "from_model": from, "to_model": to,
		"tokens": usage.TotalTokens, "cost": cost, "preserved_traces": len(preserved),
		"escalations": c.EscalationCount,
	})
	return prop, nil
}

func preservedTrace(c model.Case, name string, args map[string]any) (model.ToolTrace, bool) {
	return runtime.PreservedTrace(c, name, args)
}
