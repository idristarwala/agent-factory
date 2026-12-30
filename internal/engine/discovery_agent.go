package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/codemode"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"

	_ "modernc.org/sqlite"
)

const discoverySpecialistPurpose = "discovery_specialist"

// RunDiscoverySpecialist prompts a provider, executes the emitted Starlark or
// read-only SQL under CodeMode/SQL caps, and returns scored findings.
// Invalid model plans are repaired once, then fall back to the pack detector.
func (f *Factory) RunDiscoverySpecialist(ctx context.Context, d model.Domain, req InvestigationRequest, records []map[string]any, partition string) (DiscoveryQueryPlan, []detectedPattern, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	plan, err := f.promptDiscoverySpecialist(ctx, d, req, records, partition, "")
	if err != nil {
		return plan, nil, err
	}
	found, execErr := f.executeDiscoveryPlan(ctx, plan, d, req, records)
	if execErr == nil {
		return plan, found, nil
	}
	return f.recoverDiscoveryPlan(ctx, d, req, records, partition, plan, execErr)
}

func (f *Factory) recoverDiscoveryPlan(ctx context.Context, d model.Domain, req InvestigationRequest, records []map[string]any, partition string, failed DiscoveryQueryPlan, cause error) (DiscoveryQueryPlan, []detectedPattern, error) {
	original := ""
	if cause != nil {
		original = cause.Error()
	}
	repaired, repairErr := f.promptDiscoverySpecialist(ctx, d, req, records, partition, original)
	if repairErr == nil {
		found, execErr := f.executeDiscoveryPlan(ctx, repaired, d, req, records)
		if execErr == nil {
			repaired.Recovered = true
			repaired.Recovery = "repair_retry"
			if strings.TrimSpace(repaired.SQL) == "" && strings.TrimSpace(repaired.Starlark) == packDiscoveryStarlark() {
				repaired.Recovery = "pack_detector"
			}
			repaired.OriginalError = original
			f.recordDiscoveryRecovery(d.ID, partition, repaired)
			return repaired, found, nil
		}
		if execErr != nil {
			cause = execErr
		}
	}
	fallback := failed
	fallback.Kind = "starlark"
	fallback.SQL = ""
	fallback.Starlark = packDiscoveryStarlark()
	if fallback.Measure == "" {
		fallback.Measure = inferMeasure(req, records, d.PatternVocab)
	}
	if len(fallback.SliceKeys) == 0 {
		fallback.SliceKeys = discoverySliceKeys(d, req, records)
	}
	found, execErr := f.executeDiscoveryPlan(ctx, fallback, d, req, records)
	if execErr != nil {
		fallback.Recovered = false
		fallback.Recovery = "execution_failed"
		fallback.OriginalError = original
		if cause != nil {
			return fallback, nil, fmt.Errorf("discovery execution failed: %v; pack detector: %w", cause, execErr)
		}
		return fallback, nil, fmt.Errorf("discovery execution failed: %w", execErr)
	}
	fallback.Recovered = true
	fallback.Recovery = "pack_detector"
	fallback.OriginalError = original
	f.recordDiscoveryRecovery(d.ID, partition, fallback)
	return fallback, found, nil
}

func (f *Factory) recordDiscoveryRecovery(domainID, partition string, plan DiscoveryQueryPlan) {
	if f == nil {
		return
	}
	f.event("discovery_plan_recovered", map[string]any{
		"domain_id":      domainID,
		"partition":      partition,
		"recovery":       plan.Recovery,
		"original_error": plan.OriginalError,
		"kind":           plan.Kind,
		"query_kind":     plan.Kind,
	})
}

func (f *Factory) promptDiscoverySpecialist(ctx context.Context, d model.Domain, req InvestigationRequest, records []map[string]any, partition string, repairError string) (DiscoveryQueryPlan, error) {
	keys := discoverySliceKeys(d, req, records)
	measure := inferMeasure(req, records, d.PatternVocab)
	sample := records
	if len(sample) > 8 {
		sample = sample[:8]
	}
	snapshot := map[string]any{
		"question":     req.Question,
		"partition":    partition,
		"slice_keys":   keys,
		"group_by":     req.GroupBy,
		"measure":      measure,
		"measures":     req.Measures,
		"mechanisms":   d.PatternVocab.Mechanisms,
		"time_fields":  d.PatternVocab.TimeFields,
		"detectors":    detectorMaps(d.PatternVocab),
		"sample":       sample,
		"record_count": len(records),
		"sql_table":    "records",
	}
	provider := f.Provider
	if provider == nil {
		provider = f.workerProvider()
	}
	instructions := discoverySpecialistPrompt(d, req, keys, measure)
	if strings.TrimSpace(repairError) != "" {
		instructions += "\nThe previous plan failed: " + repairError + "\nReturn a corrected Starlark script or a single read-only SQL SELECT. Do not use Python syntax."
		snapshot["previous_error"] = repairError
	}
	resp, err := provider.Complete(ctx, providers.Request{
		Purpose:      discoverySpecialistPurpose,
		Instructions: instructions,
		Snapshot:     snapshot,
		JSONSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"kind":       map[string]any{"type": "string"},
				"starlark":   map[string]any{"type": "string"},
				"sql":        map[string]any{"type": "string"},
				"measure":    map[string]any{"type": "string"},
				"mechanism":  map[string]any{"type": "string"},
				"slice_keys": map[string]any{"type": "array"},
			},
		},
		JSONSchemaName: "discovery_query_plan",
	})
	plan := DiscoveryQueryPlan{SliceKeys: keys, Measure: measure}
	if err == nil {
		plan = parseDiscoveryPlan(resp, plan)
	}
	if strings.TrimSpace(plan.Starlark) == "" && strings.TrimSpace(plan.SQL) == "" {
		if provider != nil && provider.Name() != "offline" && err != nil {
			return plan, err
		}
		plan.Kind = "starlark"
		plan.Starlark = packDiscoveryStarlark()
	}
	if plan.Kind == "" {
		if plan.SQL != "" && plan.Starlark == "" {
			plan.Kind = "sql"
		} else {
			plan.Kind = "starlark"
		}
	}
	if plan.Measure == "" {
		plan.Measure = measure
	}
	if len(plan.SliceKeys) == 0 {
		plan.SliceKeys = keys
	}
	return plan, nil
}

func discoverySpecialistPrompt(d model.Domain, req InvestigationRequest, keys []string, measure string) string {
	return strings.TrimSpace(fmt.Sprintf(`You are a specialist discovery agent. Write one bounded Starlark script and/or one read-only SQL SELECT over table records.
Use only pack slice_keys %v and measure %q. Do not hard-code column names that are absent from slice_keys.
Question: %s
Return JSON with kind, starlark, sql, measure, mechanism, and slice_keys.
Starlark globals: records, detectors, slice_keys, group_by, measure, time_fields, mechanism.
SQL must be a single SELECT or WITH query. Caps: 8192-byte scripts, 32 tool calls, 20000 rows.`, keys, measure, req.Question))
}

func parseDiscoveryPlan(resp providers.Response, fallback DiscoveryQueryPlan) DiscoveryQueryPlan {
	plan := fallback
	src := resp.Parsed
	if src == nil && strings.TrimSpace(resp.Text) != "" {
		_ = json.Unmarshal([]byte(resp.Text), &src)
	}
	if src == nil {
		return plan
	}
	if v := strings.TrimSpace(fmt.Sprint(src["kind"])); v != "" && v != "<nil>" {
		plan.Kind = v
	}
	if v := strings.TrimSpace(fmt.Sprint(src["starlark"])); v != "" && v != "<nil>" {
		plan.Starlark = v
	}
	if v := strings.TrimSpace(fmt.Sprint(src["sql"])); v != "" && v != "<nil>" {
		plan.SQL = v
	}
	if v := strings.TrimSpace(fmt.Sprint(src["measure"])); v != "" && v != "<nil>" {
		plan.Measure = v
	}
	if v := strings.TrimSpace(fmt.Sprint(src["mechanism"])); v != "" && v != "<nil>" {
		plan.Mechanism = v
	}
	if keys := stringSlice(src["slice_keys"]); len(keys) > 0 {
		plan.SliceKeys = keys
	}
	return plan
}

func (f *Factory) executeDiscoveryPlan(ctx context.Context, plan DiscoveryQueryPlan, d model.Domain, req InvestigationRequest, records []map[string]any) ([]detectedPattern, error) {
	var raw any
	switch plan.Kind {
	case "sql":
		pre := PreflightSQL(plan.SQL, records)
		if !pre.OK {
			return nil, fmt.Errorf("sql preflight: %s", pre.Error)
		}
		query := plan.SQL
		if pre.Repaired != "" {
			query = pre.Repaired
		}
		rows, err := executeDiscoverySQL(query, records, 20000)
		if err != nil {
			return nil, err
		}
		raw = rows
	default:
		script := plan.Starlark
		if strings.TrimSpace(script) == "" {
			script = packDiscoveryStarlark()
		}
		pre := PreflightStarlark(script, records)
		if !pre.OK {
			return nil, fmt.Errorf("starlark preflight: %s", pre.Error)
		}
		if pre.Repaired != "" {
			script = pre.Repaired
		}
		timeFields := d.PatternVocab.TimeFields
		if len(timeFields) == 0 {
			timeFields = []string{"ts", "timestamp"}
		}
		sample := records
		if len(sample) > 20000 {
			sample = sample[:20000]
		}
		result, err := codemode.EvalPure(ctx, script, map[string]any{
			"records":     starlarkReadyRecords(sample),
			"detectors":   detectorMaps(d.PatternVocab),
			"slice_keys":  plan.SliceKeys,
			"group_by":    req.GroupBy,
			"measure":     plan.Measure,
			"time_fields": timeFields,
			"mechanism":   first(plan.Mechanism, "slice_difference"),
		}, codemode.Limits{Timeout: 15 * time.Second, MaxSteps: codemode.HardAnalyticsMaxSteps, MemoryMB: 64, MaxRows: 20000, Analytics: true})
		if err != nil {
			return nil, err
		}
		raw = discoveryStarlarkValue(result.Value)
		if raw == nil {
			return nil, fmt.Errorf("starlark discovery script produced no result")
		}
		if !usableDiscoveryResult(raw) {
			return nil, fmt.Errorf("starlark discovery script produced an invalid result")
		}
	}
	found := parseDiscoveryFindings(raw, plan)
	found = scoreDiscoveryFindings(found, records, plan)
	sort.Slice(found, func(i, j int) bool {
		if found[i].Effect == found[j].Effect {
			return found[i].Mechanism < found[j].Mechanism
		}
		return abs(found[i].Effect) > abs(found[j].Effect)
	})
	_ = ids.New
	return found, nil
}

func discoveryStarlarkValue(raw any) any {
	typed, ok := raw.(map[string]any)
	if !ok {
		return raw
	}
	if result, exists := typed["result"]; exists {
		return result
	}
	if findings, exists := typed["findings"]; exists {
		return findings
	}
	return raw
}

func usableDiscoveryResult(raw any) bool {
	switch typed := raw.(type) {
	case []map[string]any, []any:
		return true
	case map[string]any:
		if findings, ok := typed["findings"]; ok {
			return findings != nil && usableDiscoveryResult(findings)
		}
		if result, ok := typed["result"]; ok {
			return result != nil && usableDiscoveryResult(result)
		}
		if _, ok := typed["mechanism"]; ok {
			return true
		}
		if _, ok := typed["slice"]; ok {
			return true
		}
		// Leftover interpreter globals are not a discovery result.
		if _, ok := typed["records"]; ok {
			return false
		}
		if _, ok := typed["detectors"]; ok {
			return false
		}
		return true
	default:
		return false
	}
}

func parseDiscoveryFindings(raw any, plan DiscoveryQueryPlan) []detectedPattern {
	rows := findingsFromAny(raw)
	out := make([]detectedPattern, 0, len(rows))
	for _, row := range rows {
		slice := map[string]any{}
		switch typed := row["slice"].(type) {
		case map[string]any:
			slice = typed
		default:
			for _, key := range plan.SliceKeys {
				if v, ok := row[key]; ok {
					slice[key] = v
				}
			}
		}
		mech := asString(row["mechanism"])
		if mech == "" {
			mech = first(plan.Mechanism, "slice_difference")
		}
		effect := asFloatVal(row["effect"])
		if effect == 0 {
			effect = asFloatVal(row["effect_size"])
		}
		if effect == 0 {
			effect = asFloatVal(row["mean_value"])
		}
		support := int(asFloatVal(row["support"]))
		if support == 0 {
			support = int(asFloatVal(row["n"]))
		}
		out = append(out, detectedPattern{
			Mechanism: mech,
			Slice:     slice,
			Onset:     asString(row["onset"]),
			Support:   support,
			PValue:    asFloatVal(row["p_value"]),
			Effect:    effect,
			QueryKind: plan.Kind,
			Query:     first(plan.Starlark, plan.SQL),
			Measure:   first(asString(row["measure"]), plan.Measure),
			SliceKeys: append([]string{}, plan.SliceKeys...),
		})
	}
	return out
}

func findingsFromAny(raw any) []map[string]any {
	switch typed := raw.(type) {
	case []map[string]any:
		return typed
	case []any:
		out := make([]map[string]any, 0, len(typed))
		for _, item := range typed {
			if row, ok := item.(map[string]any); ok {
				out = append(out, row)
			}
		}
		return out
	case map[string]any:
		if nested, ok := typed["findings"]; ok {
			return findingsFromAny(nested)
		}
		if nested, ok := typed["result"]; ok {
			return findingsFromAny(nested)
		}
		return []map[string]any{typed}
	default:
		return nil
	}
}

func scoreDiscoveryFindings(found []detectedPattern, records []map[string]any, plan DiscoveryQueryPlan) []detectedPattern {
	out := make([]detectedPattern, 0, len(found))
	for _, hit := range found {
		if hit.PValue <= 0 || hit.PValue > 1 {
			hit.PValue = discoverySlicePValue(hit, records, first(hit.Measure, plan.Measure))
		}
		if hit.Support == 0 {
			hit.Support = sliceSupport(hit, records)
		}
		out = append(out, hit)
	}
	return out
}

func discoverySlicePValue(hit detectedPattern, records []map[string]any, measure string) float64 {
	inNum, outNum := []float64{}, []float64{}
	inHits, inN, outHits, outN := 0, 0, 0, 0
	binary := true
	for _, rec := range records {
		match := sliceMatches(hit.Slice, rec)
		val := asFloatVal(rec[measure])
		if rec[measure] != nil && val != 0 && val != 1 {
			binary = false
		}
		if match {
			inN++
			inNum = append(inNum, val)
			if val > 0 {
				inHits++
			}
		} else {
			outN++
			outNum = append(outNum, val)
			if val > 0 {
				outHits++
			}
		}
	}
	if inN < 2 {
		return 1
	}
	if binary && outN > 0 {
		return learning.FisherExactTwoSided(inHits, inN-inHits, outHits, outN-outHits)
	}
	if len(inNum) >= 2 && len(outNum) >= 2 {
		return learning.WelchTTest(inNum, outNum)
	}
	return learning.BinomialTail(max(hit.Support, 1), max(hit.Support, 1))
}

func sliceMatches(slice map[string]any, rec map[string]any) bool {
	if len(slice) == 0 {
		return true
	}
	for k, v := range slice {
		if asString(rec[k]) != asString(v) {
			return false
		}
	}
	return true
}

func sliceSupport(hit detectedPattern, records []map[string]any) int {
	n := 0
	for _, rec := range records {
		if sliceMatches(hit.Slice, rec) {
			n++
		}
	}
	return n
}

func executeDiscoverySQL(query string, records []map[string]any, maxRows int) ([]map[string]any, error) {
	if err := sqlLooksReadOnly(query); err != nil {
		return nil, err
	}
	if maxRows <= 0 {
		maxRows = 20000
	}
	db, err := sql.Open("sqlite", "file:"+ids.New("discsql")+"?mode=memory")
	if err != nil {
		return nil, err
	}
	defer db.Close()
	cols := []string{"id TEXT"}
	names := []string{"id"}
	seen := map[string]bool{"id": true}
	if len(records) > 0 {
		for key := range records[0] {
			if !safeSQLIdent(key) || seen[key] {
				continue
			}
			seen[key] = true
			cols = append(cols, key+" TEXT")
			names = append(names, key)
		}
	}
	if _, err := db.Exec(`CREATE TABLE records (` + strings.Join(cols, ",") + `)`); err != nil {
		return nil, err
	}
	placeholders := make([]string, len(names))
	for i := range names {
		placeholders[i] = "?"
	}
	stmt := `INSERT INTO records(` + strings.Join(names, ",") + `) VALUES (` + strings.Join(placeholders, ",") + `)`
	for i, rec := range records {
		args := make([]any, len(names))
		for j, name := range names {
			if name == "id" && asString(rec["id"]) == "" {
				args[j] = fmt.Sprintf("row-%d", i+1)
				continue
			}
			args[j] = fmt.Sprint(rec[name])
		}
		if _, err := db.Exec(stmt, args...); err != nil {
			return nil, err
		}
	}
	rows, err := db.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	colNames, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	var out []map[string]any
	for rows.Next() {
		if len(out) >= maxRows {
			return out, fmt.Errorf("sql result truncated at %d rows", maxRows)
		}
		vals := make([]any, len(colNames))
		ptrs := make([]any, len(colNames))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		row := map[string]any{}
		for i, name := range colNames {
			row[name] = sqlCell(vals[i])
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func sqlCell(v any) any {
	switch t := v.(type) {
	case []byte:
		return string(t)
	default:
		return t
	}
}

func (f *Factory) replicateDiscoveryHoldout(plan DiscoveryQueryPlan, cand detectedPattern, holdout []map[string]any, d model.Domain, req InvestigationRequest) (bool, detectedPattern, error) {
	if len(holdout) == 0 {
		return false, cand, nil
	}
	found, err := f.executeDiscoveryPlan(context.Background(), plan, d, req, holdout)
	if err != nil {
		return false, cand, err
	}
	if holdoutSupportsQuery(cand, found, holdout) {
		return true, cand, nil
	}
	return false, cand, nil
}

func holdoutSupportsQuery(cand detectedPattern, found []detectedPattern, holdout []map[string]any) bool {
	for _, hit := range found {
		if hit.Mechanism != cand.Mechanism {
			continue
		}
		if sliceContains(hit.Slice, cand.Slice) || sliceContains(cand.Slice, hit.Slice) {
			if cand.Effect == 0 || hit.Effect == 0 || (cand.Effect > 0) == (hit.Effect > 0) {
				if hit.PValue <= learning.DefaultAlpha || hit.Support >= 2 {
					return true
				}
			}
		}
	}
	if holdoutEffectAgrees(cand, holdout) {
		return true
	}
	return holdoutSupportsFound(cand, holdout, found)
}

func starlarkReadyRecords(records []map[string]any) []map[string]any {
	out := make([]map[string]any, 0, len(records))
	for _, rec := range records {
		row := make(map[string]any, len(rec))
		for key, value := range rec {
			if looksNumeric(value) {
				row[key] = asFloatVal(value)
				continue
			}
			row[key] = value
		}
		out = append(out, row)
	}
	return out
}

func casesToDiscoveryRecords(cases []model.Case) []map[string]any {
	out := make([]map[string]any, 0, len(cases))
	for _, c := range cases {
		row := map[string]any{"id": c.ID}
		for k, v := range c.Input {
			row[k] = v
		}
		for k, v := range c.Metadata {
			if _, exists := row[k]; !exists {
				row[k] = v
			}
		}
		out = append(out, row)
	}
	return out
}
