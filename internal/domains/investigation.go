package domains

import "strings"

// FillInvestigationDefaults lets a discovery pack omit case_definition, h_max,
// and expert_time_limit. Other domains still need those fields.
func FillInvestigationDefaults(d *Domain) {
	if d == nil || !investigationTask(d.PatternVocab.Tasks) {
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
