package domains

import (
	"fmt"
	"strings"
)

// ModeInvestigation is the mode of a pack whose agents explore datasets.
const ModeInvestigation = "investigation"

// FillInvestigationDefaults lets a discovery pack omit case_definition, h_max,
// and expert_time_limit. Other domains still need those fields. A pack says it is
// one with mode: investigation or with a pattern_vocab task of that name.
func FillInvestigationDefaults(d *Domain) {
	if d == nil {
		return
	}
	if investigationTask([]string{d.Mode}) {
		d.Mode = ModeInvestigation
		if !investigationTask(d.PatternVocab.Tasks) {
			d.PatternVocab.Tasks = append(d.PatternVocab.Tasks, ModeInvestigation)
		}
	}
	if !investigationTask(d.PatternVocab.Tasks) {
		return
	}
	if strings.TrimSpace(d.CaseDefinition) == "" {
		d.CaseDefinition = "dataset"
	}
	if d.HMax <= 0 {
		d.HMax = 0.05
	}
	if d.ExpertTimeLimit <= 0 {
		d.ExpertTimeLimit = 40
	}
}

func validateMode(d *Domain) error {
	if d.Mode != "" && !investigationTask([]string{d.Mode}) {
		return fmt.Errorf("mode %q is unknown; use investigation, or leave it out for a pack that answers cases", d.Mode)
	}
	return nil
}

func investigationTask(tasks []string) bool {
	for _, task := range tasks {
		switch strings.ToLower(strings.TrimSpace(task)) {
		case "investigation", "discovery":
			return true
		}
	}
	return false
}

func investigationTool(name string) bool {
	switch name {
	case "query_sql", "run_script", "compare_records", "score_anomalies",
		"detect_changepoints", "discover_causal_graph", "estimate_causal_effect",
		"localize_multidim_rca", "list_tables":
		return true
	}
	return false
}
