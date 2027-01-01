package engine

import (
	"context"
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func normalizeEscalation(cfg model.EscalationConfig) model.EscalationConfig {
	if cfg.MaxEscalations <= 0 {
		cfg.MaxEscalations = 1
	}
	if cfg.ConfidenceThreshold <= 0 {
		cfg.ConfidenceThreshold = 0.6
	}
	if cfg.ToolErrorThreshold <= 0 {
		cfg.ToolErrorThreshold = 2
	}
	if len(cfg.Triggers) == 0 {
		cfg.Triggers = []string{"conflicting_evidence", "repeated_tool_errors", "low_confidence", "verifier_rejection"}
	}
	if cfg.TargetModel != "" || cfg.TargetProvider != "" || cfg.OfflineTrigger != "" {
		cfg.Enabled = true
	}
	return cfg
}

func triggerEnabled(cfg model.EscalationConfig, trigger string) bool {
	cfg = normalizeEscalation(cfg)
	if !cfg.Enabled {
		return false
	}
	return contains(cfg.Triggers, trigger)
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
	if contains(cfg.Triggers, "repeated_tool_errors") && toolErrorCount(c.ToolTraces) >= cfg.ToolErrorThreshold {
		return "repeated_tool_errors"
	}
	if contains(cfg.Triggers, "conflicting_evidence") && (conflictingEvidence(facts) || conflictingSpecialists(runs)) {
		return "conflicting_evidence"
	}
	if contains(cfg.Triggers, "verifier_rejection") && (prop.VerifierVerdict == model.VerifierReject || prop.VerifierVerdict == "escalated") {
		return "verifier_rejection"
	}
	return ""
}

func toolErrorCount(traces []model.ToolTrace) int {
	n := 0
	for _, trace := range traces {
		if trace.IsError {
			n++
		}
	}
	return n
}

func conflictingEvidence(facts []model.Evidence) bool {
	seen := map[string]string{}
	for _, fact := range facts {
		if fact.Status != model.EvidencePresent {
			continue
		}
		key := fact.Name
		val := fmt.Sprint(fact.Value)
		if prev, ok := seen[key]; ok && prev != val {
			return true
		}
		seen[key] = val
	}
	return false
}

func conflictingSpecialists(runs []model.SpecialistRun) bool {
	seen := map[string]bool{}
	var firstAnswer string
	for _, run := range runs {
		if run.Answer == nil || run.Status != "completed" {
			continue
		}
		key := fmt.Sprint(run.Answer)
		if firstAnswer == "" {
			firstAnswer = key
		}
		seen[key] = true
	}
	return len(seen) > 1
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
	reviseReq.Instructions = strings.TrimSpace(req.Instructions + "\nThis case escalated after " + trigger + ". Reuse completed read-only tool traces; do not re-run them. Completed traces: " + fmt.Sprint(traceSummaries(preserved)))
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

func traceSummaries(traces []model.ToolTrace) []map[string]any {
	out := make([]map[string]any, 0, len(traces))
	for _, trace := range traces {
		if trace.IsError {
			continue
		}
		out = append(out, map[string]any{"tool": trace.ToolName, "arguments": trace.Arguments, "result": trace.Result})
	}
	return out
}

func preservedTrace(c model.Case, name string, args map[string]any) (model.ToolTrace, bool) {
	if c.Metadata == nil {
		return model.ToolTrace{}, false
	}
	raw, ok := c.Metadata["preserved_tool_traces"]
	if !ok {
		return model.ToolTrace{}, false
	}
	switch traces := raw.(type) {
	case []model.ToolTrace:
		for _, trace := range traces {
			if !trace.IsError && trace.ToolName == name && fmt.Sprint(trace.Arguments) == fmt.Sprint(args) {
				return trace, true
			}
		}
	case []any:
		for _, item := range traces {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if fmt.Sprint(m["tool_name"]) == name && fmt.Sprint(m["arguments"]) == fmt.Sprint(args) && m["is_error"] != true {
				return model.ToolTrace{ToolName: name, Arguments: args, Result: m["result"]}, true
			}
		}
	}
	return model.ToolTrace{}, false
}
