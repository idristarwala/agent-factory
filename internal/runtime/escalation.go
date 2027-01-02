package runtime

import (
	"fmt"

	"github.com/idristarwala/agent-factory/internal/model"
)

// NormalizeEscalation fills default escalation triggers and caps.
func NormalizeEscalation(cfg model.EscalationConfig) model.EscalationConfig {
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

// TriggerEnabled reports whether an escalation trigger is configured.
func TriggerEnabled(cfg model.EscalationConfig, trigger string) bool {
	cfg = NormalizeEscalation(cfg)
	if !cfg.Enabled {
		return false
	}
	return contains(cfg.Triggers, trigger)
}

func contains(list []string, item string) bool {
	for _, s := range list {
		if s == item {
			return true
		}
	}
	return false
}

// ToolErrorCount counts failed tool traces.
func ToolErrorCount(traces []model.ToolTrace) int {
	n := 0
	for _, trace := range traces {
		if trace.IsError {
			n++
		}
	}
	return n
}

// ConflictingEvidence reports two present facts with the same name and different values.
func ConflictingEvidence(facts []model.Evidence) bool {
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

// ConflictingSpecialists reports completed specialist answers that disagree.
func ConflictingSpecialists(runs []model.SpecialistRun) bool {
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

// TraceSummaries returns completed tool traces for an escalation prompt.
func TraceSummaries(traces []model.ToolTrace) []map[string]any {
	out := make([]map[string]any, 0, len(traces))
	for _, trace := range traces {
		if trace.IsError {
			continue
		}
		out = append(out, map[string]any{"tool": trace.ToolName, "arguments": trace.Arguments, "result": promptResult(trace)})
	}
	return out
}

// PreservedTrace finds a completed tool trace saved on the case.
func PreservedTrace(c model.Case, name string, args map[string]any) (model.ToolTrace, bool) {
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
				return model.ToolTrace{ToolName: name, Arguments: args, Result: m["result"], Untrusted: m["untrusted"] == true}, true
			}
		}
	}
	return model.ToolTrace{}, false
}
