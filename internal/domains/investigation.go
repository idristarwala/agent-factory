package domains

import "strings"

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
