package reports

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// ParseFinding accepts a FindingReport, a stored finding, or a pattern review.
func ParseFinding(raw []byte) (FindingReport, error) {
	var probe map[string]any
	if err := json.Unmarshal(raw, &probe); err != nil {
		return FindingReport{}, err
	}
	if nested, ok := probe["finding"].(map[string]any); ok {
		probe = nested
	}
	if nested, ok := probe["data"].(map[string]any); ok && !looksLikeFinding(probe) {
		probe = nested
	}
	report := FindingReport{
		ID:               stringField(probe, "id"),
		DomainID:         stringField(probe, "domain_id"),
		Statement:        stringField(probe, "statement"),
		Slice:            stringField(probe, "slice"),
		Mechanism:        stringField(probe, "mechanism"),
		Status:           stringField(probe, "status"),
		ValidationStatus: firstNonEmpty(stringField(probe, "validation_status"), stringField(probe, "verdict")),
		External:         boolField(probe, "external"),
		Untrusted:        boolField(probe, "untrusted") || boolField(probe, "untrusted_source"),
		Confidence:       floatPtr(probe, "confidence"),
		RawP:             firstFloat(probe, "raw_p"),
		AdjustedP:        firstFloat(probe, "adjusted_p"),
		Supporting:       evidenceList(probe["supporting"]),
		Contradicting:    evidenceList(probe["contradicting"]),
		Notes:            stringList(probe["notes"]),
		Epic:             parseEpic(probe),
	}
	if report.RawP == nil {
		report.RawP = nestedFloat(probe, "verified_statistics", "raw_p")
	}
	if report.AdjustedP == nil {
		report.AdjustedP = nestedFloat(probe, "verified_statistics", "adjusted_p")
	}
	report.Claimed = kvFromAny(firstPresent(probe, "claimed", "claimed_statistics"))
	report.Verified = kvFromAny(firstPresent(probe, "verified", "verified_statistics"))
	report.Holdout = kvFromAny(firstPresent(probe, "holdout"))
	if len(report.Holdout) == 0 {
		report.Holdout = kvFromAny(nestedValue(probe, "verified_statistics", "holdout"))
	}
	report.Match = kvFromAny(firstPresent(probe, "match"))
	if len(report.Match) == 0 {
		report.Match = kvFromAny(nestedValue(probe, "verified_statistics", "match"))
	}
	if boolField(probe, "event_over") {
		report.Notes = append(report.Notes, "Past event: "+firstNonEmpty(stringField(probe, "reason"), "it was over before the holdout"))
	}
	if report.Statement == "" && report.ID == "" {
		return FindingReport{}, fmt.Errorf("finding report needs id or statement")
	}
	return report, nil
}

// ParseScorecard accepts a ScorecardReport, a Prove It scorecard, or an eval scorecard.
func ParseScorecard(raw []byte) (ScorecardReport, error) {
	var probe map[string]any
	if err := json.Unmarshal(raw, &probe); err != nil {
		return ScorecardReport{}, err
	}
	if nested, ok := probe["scorecard"].(map[string]any); ok {
		merged := cloneMap(nested)
		for _, key := range []string{"done_checks", "check_results", "worst_of_n", "mean", "evaluator_hash", "triage_stage_costs", "critic_outcomes", "epic"} {
			if _, exists := merged[key]; !exists {
				if value, ok := probe[key]; ok {
					merged[key] = value
				}
			}
		}
		if stringField(merged, "version") == "" {
			merged["version"] = probe["version"]
		}
		probe = merged
	}
	if nested, ok := probe["data"].(map[string]any); ok && stringField(probe, "schema") == "" && probe["summary"] == nil && probe["tables"] == nil {
		probe = nested
	}
	report := ScorecardReport{
		Title:       stringField(probe, "title"),
		Version:     stringField(probe, "version"),
		Mode:        stringField(probe, "mode"),
		Status:      firstNonEmpty(stringField(probe, "status"), boolStatus(probe, "complete")),
		Summary:     kvFromAny(probe["summary"]),
		Gates:       kvFromAny(probe["gates"]),
		Limitations: stringList(probe["limitations"]),
		Notes:       stringList(probe["notes"]),
		Epic:        parseEpic(probe),
	}
	if tables, ok := probe["tables"].([]any); ok {
		report.Tables = parseTables(tables)
	}
	if len(report.Summary) == 0 {
		report.Summary = kvFromAny(omitKeys(probe, "title", "version", "mode", "status", "complete", "schema", "tables", "limitations", "notes", "gates", "epic", "done_checks", "check_results", "worst_of_n", "mean", "n", "evaluator_hash", "triage_stage_costs", "critic_outcomes", "markdown", "manifest", "dir", "errors", "live", "prior_releases", "generality", "csv_totals"))
	}
	if gen := kvFromAny(probe["generality"]); len(gen) > 0 && !hasLabel(report.Summary, "generality_index") {
		report.Summary = append(report.Summary, gen...)
		sortKV(report.Summary)
	}
	if live := kvFromAny(probe["live"]); len(live) > 0 {
		report.Notes = append(report.Notes, kvNotes("live", live)...)
	}
	if report.Title == "" && report.Version == "" && len(report.Summary) == 0 && len(report.Tables) == 0 {
		return ScorecardReport{}, fmt.Errorf("scorecard report needs version, title, or summary")
	}
	return report, nil
}

// ParseRun accepts a RunReport, an eval run, or an investigation run.
func ParseRun(raw []byte) (RunReport, error) {
	var probe map[string]any
	if err := json.Unmarshal(raw, &probe); err != nil {
		return RunReport{}, err
	}
	if nested, ok := probe["data"].(map[string]any); ok && stringField(probe, "id") == "" {
		probe = nested
	}
	report := RunReport{
		ID:       stringField(probe, "id"),
		Kind:     firstNonEmpty(stringField(probe, "kind"), inferRunKind(probe)),
		DomainID: stringField(probe, "domain_id"),
		Status:   firstNonEmpty(stringField(probe, "status"), stringField(probe, "state")),
		Title:    stringField(probe, "title"),
		Question: stringField(probe, "question"),
		Mode:     stringField(probe, "mode"),
		Notes:    stringList(probe["notes"]),
		Epic:     parseEpic(probe),
	}
	report.Metrics = kvFromAny(probe["metrics"])
	if scorecard, ok := probe["scorecard"].(map[string]any); ok {
		report.Metrics = append(report.Metrics, kvFromAny(scorecard)...)
		sortKV(report.Metrics)
		if report.Epic.DoneChecks == nil {
			report.Epic = mergeEpic(report.Epic, parseEpic(scorecard))
		}
	}
	if len(report.Metrics) == 0 {
		report.Metrics = kvFromAny(omitKeys(probe, "id", "kind", "domain_id", "status", "state", "title", "question", "mode", "notes", "patterns", "confirmed_patterns", "scorecard", "epic", "done_checks", "check_results", "worst_of_n", "mean", "n", "evaluator_hash", "triage_stage_costs", "critic_outcomes", "tenant_id", "created_at", "updated_at", "finished_at", "holdout_records", "filters", "time_range", "budget"))
	}
	report.Patterns = patternStatements(probe["patterns"])
	if len(report.Patterns) == 0 {
		report.Patterns = patternStatements(probe["confirmed_patterns"])
	}
	if report.ID == "" && report.Question == "" && report.Title == "" {
		return RunReport{}, fmt.Errorf("run report needs id, title, or question")
	}
	return report, nil
}

func parseEpic(probe map[string]any) EpicFields {
	src := probe
	if nested, ok := probe["epic"].(map[string]any); ok {
		src = cloneMap(probe)
		for key, value := range nested {
			if _, exists := src[key]; !exists {
				src[key] = value
			}
		}
	}
	epic := EpicFields{
		DoneChecks:       parseChecks(firstPresent(src, "done_checks", "check_results", "done_criteria_results")),
		WorstOfN:         firstFloat(src, "worst_of_n", "worstOfN"),
		Mean:             firstFloat(src, "mean"),
		WorstOfNCount:    intField(src, "n", "worst_of_n_count"),
		EvaluatorHash:    firstNonEmpty(stringField(src, "evaluator_hash"), stringField(src, "evaluatorHash")),
		TriageStageCosts: parseStageCosts(firstPresent(src, "triage_stage_costs", "stage_costs")),
		CriticOutcomes:   parseCritic(firstPresent(src, "critic_outcomes", "critic")),
	}
	if len(epic.DoneChecks) == 0 {
		if eval, ok := src["done_evaluation"].(map[string]any); ok {
			epic.DoneChecks = parseChecks(eval["results"])
		}
	}
	if epic.WorstOfN == nil {
		if nested, ok := src["worst_of_n"].(map[string]any); ok {
			epic.WorstOfN = firstFloat(nested, "worst", "worst_of_n", "value")
			if epic.Mean == nil {
				epic.Mean = firstFloat(nested, "mean")
			}
			if epic.WorstOfNCount == 0 {
				epic.WorstOfNCount = intField(nested, "n", "count")
			}
		}
	}
	return epic
}

func mergeEpic(base, extra EpicFields) EpicFields {
	if len(base.DoneChecks) == 0 {
		base.DoneChecks = extra.DoneChecks
	}
	if base.WorstOfN == nil {
		base.WorstOfN = extra.WorstOfN
	}
	if base.Mean == nil {
		base.Mean = extra.Mean
	}
	if base.WorstOfNCount == 0 {
		base.WorstOfNCount = extra.WorstOfNCount
	}
	if base.EvaluatorHash == "" {
		base.EvaluatorHash = extra.EvaluatorHash
	}
	if len(base.TriageStageCosts) == 0 {
		base.TriageStageCosts = extra.TriageStageCosts
	}
	if len(base.CriticOutcomes) == 0 {
		base.CriticOutcomes = extra.CriticOutcomes
	}
	return base
}

func parseChecks(raw any) []CheckResult {
	rows, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]CheckResult, 0, len(rows))
	for _, row := range rows {
		item, ok := row.(map[string]any)
		if !ok {
			continue
		}
		out = append(out, CheckResult{
			ID:       firstNonEmpty(stringField(item, "id"), stringField(item, "check_id")),
			Kind:     stringField(item, "kind"),
			Expected: stringify(item["expected"]),
			Observed: stringify(item["observed"]),
			Passed:   boolField(item, "passed"),
			Error:    stringField(item, "error"),
		})
	}
	return out
}

func parseStageCosts(raw any) []StageCost {
	switch value := raw.(type) {
	case []any:
		out := make([]StageCost, 0, len(value))
		for _, row := range value {
			item, ok := row.(map[string]any)
			if !ok {
				continue
			}
			cost, _ := asFloat(item["cost_usd"])
			out = append(out, StageCost{
				Stage:   firstNonEmpty(stringField(item, "stage"), stringField(item, "name")),
				CostUSD: cost,
				Tokens:  intFrom(item["tokens"]),
			})
		}
		return out
	case map[string]any:
		keys := sortedKeys(value)
		out := make([]StageCost, 0, len(keys))
		for _, key := range keys {
			cost, _ := asFloat(value[key])
			out = append(out, StageCost{Stage: key, CostUSD: cost})
		}
		return out
	default:
		return nil
	}
}

func parseCritic(raw any) []CriticOutcome {
	switch value := raw.(type) {
	case []any:
		out := make([]CriticOutcome, 0, len(value))
		for _, row := range value {
			item, ok := row.(map[string]any)
			if !ok {
				if text := stringify(row); text != "" {
					out = append(out, CriticOutcome{Verdict: text})
				}
				continue
			}
			out = append(out, CriticOutcome{
				Verdict: firstNonEmpty(stringField(item, "verdict"), stringField(item, "outcome")),
				Status:  stringField(item, "status"),
				Reason:  firstNonEmpty(stringField(item, "reason"), stringField(item, "note")),
			})
		}
		return out
	case map[string]any:
		return []CriticOutcome{{
			Verdict: firstNonEmpty(stringField(value, "verdict"), stringField(value, "outcome")),
			Status:  stringField(value, "status"),
			Reason:  firstNonEmpty(stringField(value, "reason"), stringField(value, "note")),
		}}
	case string:
		if value == "" {
			return nil
		}
		return []CriticOutcome{{Verdict: value}}
	default:
		return nil
	}
}

func parseTables(rows []any) []Table {
	out := make([]Table, 0, len(rows))
	for _, row := range rows {
		item, ok := row.(map[string]any)
		if !ok {
			continue
		}
		table := Table{Title: stringField(item, "title"), Headers: stringList(item["headers"])}
		if rawRows, ok := item["rows"].([]any); ok {
			for _, rawRow := range rawRows {
				switch cells := rawRow.(type) {
				case []any:
					line := make([]string, 0, len(cells))
					for _, cell := range cells {
						line = append(line, stringify(cell))
					}
					table.Rows = append(table.Rows, line)
				case map[string]any:
					if len(table.Headers) == 0 {
						table.Headers = sortedKeys(cells)
					}
					line := make([]string, 0, len(table.Headers))
					for _, header := range table.Headers {
						line = append(line, stringify(cells[header]))
					}
					table.Rows = append(table.Rows, line)
				}
			}
		}
		out = append(out, table)
	}
	return out
}

func evidenceList(raw any) []EvidenceItem {
	rows, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]EvidenceItem, 0, len(rows))
	for _, row := range rows {
		item, ok := row.(map[string]any)
		if !ok {
			out = append(out, EvidenceItem{Note: stringify(row)})
			continue
		}
		out = append(out, EvidenceItem{
			Kind:   stringField(item, "kind"),
			Ref:    firstNonEmpty(stringField(item, "ref"), stringField(item, "id")),
			CaseID: stringField(item, "case_id"),
			Note:   stringField(item, "note"),
		})
	}
	return out
}

func kvFromAny(raw any) []KV {
	switch value := raw.(type) {
	case nil:
		return nil
	case []KV:
		out := append([]KV(nil), value...)
		sortKV(out)
		return out
	case []any:
		out := make([]KV, 0, len(value))
		for _, row := range value {
			item, ok := row.(map[string]any)
			if !ok {
				continue
			}
			out = append(out, KV{Label: firstNonEmpty(stringField(item, "label"), stringField(item, "name")), Value: stringify(item["value"])})
		}
		return out
	case map[string]any:
		keys := sortedKeys(value)
		out := make([]KV, 0, len(keys))
		for _, key := range keys {
			out = append(out, KV{Label: key, Value: stringify(value[key])})
		}
		return out
	default:
		text := stringify(raw)
		if text == "" {
			return nil
		}
		return []KV{{Label: "value", Value: text}}
	}
}

func stringify(v any) string {
	switch value := v.(type) {
	case nil:
		return ""
	case string:
		return value
	case bool:
		if value {
			return "true"
		}
		return "false"
	case float64:
		return formatNumber(value)
	case json.Number:
		return value.String()
	case []any:
		parts := make([]string, 0, len(value))
		for _, item := range value {
			parts = append(parts, stringify(item))
		}
		return strings.Join(parts, ", ")
	case map[string]any:
		keys := sortedKeys(value)
		parts := make([]string, 0, len(keys))
		for _, key := range keys {
			parts = append(parts, key+"="+stringify(value[key]))
		}
		return strings.Join(parts, "; ")
	default:
		return fmt.Sprint(value)
	}
}

func looksLikeFinding(probe map[string]any) bool {
	return stringField(probe, "statement") != "" || stringField(probe, "id") != ""
}

func inferRunKind(probe map[string]any) string {
	if stringField(probe, "question") != "" {
		return "investigation"
	}
	if probe["scorecard"] != nil || stringField(probe, "cases_path") != "" {
		return "evaluation"
	}
	return "run"
}

func patternStatements(raw any) []string {
	rows, ok := raw.([]any)
	if !ok {
		return stringList(raw)
	}
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		if item, ok := row.(map[string]any); ok {
			text := firstNonEmpty(stringField(item, "statement"), stringField(item, "id"), stringify(item))
			if text != "" {
				out = append(out, text)
			}
			continue
		}
		if text := stringify(row); text != "" {
			out = append(out, text)
		}
	}
	return out
}

func kvNotes(prefix string, rows []KV) []string {
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, prefix+" "+row.Label+": "+row.Value)
	}
	return out
}

func hasLabel(rows []KV, label string) bool {
	for _, row := range rows {
		if row.Label == label {
			return true
		}
	}
	return false
}

func sortKV(rows []KV) {
	sort.Slice(rows, func(i, j int) bool { return rows[i].Label < rows[j].Label })
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func omitKeys(m map[string]any, keys ...string) map[string]any {
	skip := map[string]bool{}
	for _, key := range keys {
		skip[key] = true
	}
	out := map[string]any{}
	for key, value := range m {
		if skip[key] || value == nil {
			continue
		}
		out[key] = value
	}
	return out
}

func cloneMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for key, value := range m {
		out[key] = value
	}
	return out
}

func firstPresent(m map[string]any, keys ...string) any {
	for _, key := range keys {
		if value, ok := m[key]; ok && value != nil {
			return value
		}
	}
	return nil
}

func nestedValue(m map[string]any, keys ...string) any {
	var current any = m
	for _, key := range keys {
		obj, ok := current.(map[string]any)
		if !ok {
			return nil
		}
		current = obj[key]
	}
	return current
}

func nestedFloat(m map[string]any, keys ...string) *float64 {
	value := nestedValue(m, keys...)
	n, ok := asFloat(value)
	if !ok {
		return nil
	}
	return &n
}

func stringField(m map[string]any, key string) string {
	return stringify(m[key])
}

func boolField(m map[string]any, key string) bool {
	switch value := m[key].(type) {
	case bool:
		return value
	case string:
		return value == "true" || value == "1"
	default:
		return false
	}
}

func boolStatus(m map[string]any, key string) string {
	if _, ok := m[key]; !ok {
		return ""
	}
	if boolField(m, key) {
		return "complete"
	}
	return "incomplete"
}

func floatPtr(m map[string]any, keys ...string) *float64 {
	return firstFloat(m, keys...)
}

func firstFloat(m map[string]any, keys ...string) *float64 {
	for _, key := range keys {
		if n, ok := asFloat(m[key]); ok {
			return &n
		}
	}
	return nil
}

func asFloat(v any) (float64, bool) {
	switch value := v.(type) {
	case float64:
		return value, true
	case float32:
		return float64(value), true
	case int:
		return float64(value), true
	case int64:
		return float64(value), true
	case json.Number:
		n, err := value.Float64()
		return n, err == nil
	case string:
		n, err := strconv.ParseFloat(value, 64)
		return n, err == nil
	default:
		return 0, false
	}
}

func intField(m map[string]any, keys ...string) int {
	for _, key := range keys {
		if n := intFrom(m[key]); n != 0 {
			return n
		}
	}
	return 0
}

func intFrom(v any) int {
	n, ok := asFloat(v)
	if !ok {
		return 0
	}
	return int(n)
}

func stringList(raw any) []string {
	switch value := raw.(type) {
	case []string:
		return append([]string(nil), value...)
	case []any:
		out := make([]string, 0, len(value))
		for _, item := range value {
			if text := stringify(item); text != "" {
				out = append(out, text)
			}
		}
		return out
	case string:
		if value == "" {
			return nil
		}
		return []string{value}
	default:
		return nil
	}
}
