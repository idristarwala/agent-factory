package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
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

// discoveryMaxCuts bounds the thresholds one slice test may try.
const discoveryMaxCuts = 32

const discoverySpecialistPurpose = "discovery_specialist"

// RunDiscoverySpecialist runs a bounded tool-using hypothesis loop, verifies
// slice-level findings, and falls back to the pack detector only as a recorded
// safety net. Invalid, empty, truncated, or nested plans stay inside the loop.
func (f *Factory) RunDiscoverySpecialist(ctx context.Context, d model.Domain, req InvestigationRequest, records []map[string]any, partition string) (DiscoveryQueryPlan, []detectedPattern, error) {
	return f.runDiscoveryHypothesisLoop(ctx, d, req, records, partition)
}

func (f *Factory) recordDiscoveryRecovery(domainID, partition string, plan DiscoveryQueryPlan) {
	if f == nil {
		return
	}
	f.event("discovery_plan_recovered", map[string]any{
		"domain_id":       domainID,
		"partition":       partition,
		"recovery":        plan.Recovery,
		"original_error":  plan.OriginalError,
		"kind":            plan.Kind,
		"query_kind":      plan.Kind,
		"path":            plan.Path,
		"fallback_reason": plan.Fallback,
	})
}

func parseDiscoveryPlan(resp providers.Response, fallback DiscoveryQueryPlan) DiscoveryQueryPlan {
	plan := fallback
	src := resp.Parsed
	if src == nil && strings.TrimSpace(resp.Text) != "" {
		_ = json.Unmarshal([]byte(resp.Text), &src)
	}
	src = unwrapDiscoveryPlan(src)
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

func unwrapDiscoveryPlan(src map[string]any) map[string]any {
	if src == nil {
		return nil
	}
	if planHasFields(src) {
		return src
	}
	if nested := nestedPlanMap(src["answer"]); nested != nil {
		return unwrapDiscoveryPlan(nested)
	}
	if nested := nestedPlanMap(src["plan"]); nested != nil {
		return unwrapDiscoveryPlan(nested)
	}
	if nested := nestedPlanMap(src["result"]); nested != nil {
		return unwrapDiscoveryPlan(nested)
	}
	return src
}

func planHasFields(src map[string]any) bool {
	if src == nil {
		return false
	}
	for _, key := range []string{"starlark", "sql"} {
		if v, ok := src[key].(string); ok && strings.TrimSpace(v) != "" {
			return true
		}
	}
	for _, field := range []string{"findings", "tests"} {
		for _, row := range findingsFromAny(src[field]) {
			if len(row) > 0 {
				return true
			}
		}
	}
	return false
}

// discoveryPlanKind follows the query the plan carries, because a model can
// label its plan with the wrong kind or with none.
func discoveryPlanKind(plan DiscoveryQueryPlan) string {
	starlark, sql := strings.TrimSpace(plan.Starlark) != "", strings.TrimSpace(plan.SQL) != ""
	switch {
	case plan.Kind == "sql" && sql, sql && !starlark:
		return "sql"
	case starlark:
		return "starlark"
	}
	return first(plan.Kind, "starlark")
}

func discoveryPlanQuery(plan DiscoveryQueryPlan) string {
	if discoveryPlanKind(plan) == "sql" {
		return plan.SQL
	}
	return plan.Starlark
}

// candidateQueryPlan returns the plan that found one candidate, so the holdout
// repeats that query and no other.
func candidateQueryPlan(cand detectedPattern, keys []string) DiscoveryQueryPlan {
	plan := DiscoveryQueryPlan{Kind: cand.QueryKind, Measure: cand.Measure, SliceKeys: keys, Mechanism: cand.Mechanism}
	switch cand.QueryKind {
	case "tool", discoveryKindClaim:
	case "sql":
		plan.SQL = cand.Query
	default:
		plan.Kind = "starlark"
		plan.Starlark = cand.Query
	}
	return plan
}

func nestedPlanMap(v any) map[string]any {
	switch typed := v.(type) {
	case map[string]any:
		return typed
	case string:
		text := strings.TrimSpace(typed)
		if text == "" {
			return nil
		}
		var nested map[string]any
		if json.Unmarshal([]byte(text), &nested) == nil {
			return nested
		}
		start := strings.Index(text, "{")
		end := strings.LastIndex(text, "}")
		if start >= 0 && end > start {
			if json.Unmarshal([]byte(text[start:end+1]), &nested) == nil {
				return nested
			}
		}
	}
	return nil
}

func (f *Factory) executeDiscoveryPlan(ctx context.Context, plan DiscoveryQueryPlan, d model.Domain, req InvestigationRequest, records []map[string]any) ([]detectedPattern, error) {
	if !planHasQuery(plan) {
		return nil, fmt.Errorf("discovery plan has no query to run")
	}
	var raw any
	plan.TimeFields = d.PatternVocab.TimeFields
	plan.Kind = discoveryPlanKind(plan)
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
		query = repairDiscoverySQL(query, records)
		rows, err := executeDiscoverySQL(query, records, 20000)
		if err != nil {
			return nil, err
		}
		raw = rows
	default:
		script := plan.Starlark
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
		}, codemode.Limits{Timeout: 15 * time.Second, MaxSteps: codemode.HardAnalyticsMaxSteps, MemoryMB: 64, MaxRows: 20000, MaxScript: discoveryMaxScript, Analytics: true})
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
	if len(found) > 0 && len(records) > 0 && plan.Kind != "sql" && scriptIgnoresRecords(ctx, plan, d, req) {
		// A script that names its findings without reading a row would repeat them
		// on any holdout. Test those slices directly instead.
		for i := range found {
			found[i].QueryKind, found[i].Query = discoveryKindClaim, ""
		}
	}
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

// scriptIgnoresRecords reports whether a script still returns findings when it
// is given no rows at all.
func scriptIgnoresRecords(ctx context.Context, plan DiscoveryQueryPlan, d model.Domain, req InvestigationRequest) bool {
	found, err := (&Factory{}).executeDiscoveryPlan(ctx, plan, d, req, []map[string]any{})
	return err == nil && len(found) > 0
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
			Query:     discoveryPlanQuery(plan),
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

// scoreDiscoveryFindings measures every finding on the records. A p-value or
// support that arrives with a finding is a claim, whoever wrote it, so it never
// reaches the gates. A slice named without its own query also gets its effect
// from the records.
func scoreDiscoveryFindings(found []detectedPattern, records []map[string]any, plan DiscoveryQueryPlan) []detectedPattern {
	out := make([]detectedPattern, 0, len(found))
	for _, hit := range found {
		if hit.LevelShift {
			out = append(out, hit)
			continue
		}
		measure := first(hit.Measure, plan.Measure)
		rows := sliceSupport(hit, records)
		if hit.Support <= 0 || hit.Support > rows {
			hit.Support = rows
		}
		if hit.QueryKind == "tool" || hit.QueryKind == discoveryKindClaim {
			hit.Support = rows
			hit.Effect = 0
			if in, rest := splitMeasure(hit, records, measure); len(in) > 0 && len(rest) > 1 {
				hit.Effect = meanOf(in) - meanOf(rest)
			} else if hit.QueryKind == discoveryKindClaim {
				hit.PValue, hit.Effect = seriesChangeTest(hit, records, measure, plan.TimeFields...)
				hit.LevelShift = true
				out = append(out, hit)
				continue
			}
		}
		hit.PValue = discoverySlicePValue(hit, records, measure, plan.TimeFields...)
		out = append(out, hit)
	}
	return out
}

// discoverySlicePValue is never zero, because zero means "not computed" to the
// callers. An exact separation keeps a tiny positive value.
func discoverySlicePValue(hit detectedPattern, records []map[string]any, measure string, timeFields ...string) float64 {
	return math.Max(slicePValue(hit, records, measure, timeFields...), 1e-300)
}

func slicePValue(hit detectedPattern, records []map[string]any, measure string, timeFields ...string) float64 {
	inNum, outNum := []float64{}, []float64{}
	inHits, inN, outHits, outN := 0, 0, 0, 0
	binary := true
	for _, rec := range records {
		// A row from another table has no value for this measure. It is not a zero.
		val, ok := measureValue(rec, measure)
		if !ok {
			continue
		}
		match := sliceMatches(hit.Slice, rec)
		if val != 0 && val != 1 {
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
	if len(outNum) >= 2 {
		return math.Min(1, 2*math.Min(learning.WelchTTest(inNum, outNum), extremeSharePValue(inNum, outNum)))
	}
	// No other rows carry the measure, so the slice can only be compared with
	// its own past. Being present in every row is not evidence.
	p, _ := seriesChangeTest(hit, records, measure, timeFields...)
	return p
}

// extremeSharePValue asks whether extreme values are more common in the slice. A
// short burst barely moves an average, so the mean test alone would miss it. The
// p-value is multiplied by the number of cut points tried.
func extremeSharePValue(in, rest []float64) float64 {
	seen := map[float64]bool{}
	cuts := []float64{}
	for _, v := range append(append([]float64{}, in...), rest...) {
		if !seen[v] {
			seen[v] = true
			cuts = append(cuts, v)
		}
	}
	sort.Float64s(cuts)
	if len(cuts) > discoveryMaxCuts {
		picked := make([]float64, 0, discoveryMaxCuts)
		for i := 1; i <= discoveryMaxCuts; i++ {
			picked = append(picked, cuts[i*len(cuts)/(discoveryMaxCuts+1)])
		}
		cuts = picked
	}
	best := 1.0
	for _, cut := range cuts {
		a, b := 0, 0
		for _, v := range in {
			if v >= cut {
				a++
			}
		}
		for _, v := range rest {
			if v >= cut {
				b++
			}
		}
		best = math.Min(best, learning.FisherExactTwoSided(a, len(in)-a, b, len(rest)-b))
	}
	return math.Min(1, best*float64(len(cuts)))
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
	cols := []string{quoteSQLIdent("id") + " TEXT"}
	names := []string{"id"}
	seen := map[string]bool{"id": true}
	extra := []string{}
	for _, rec := range records {
		for key := range rec {
			if !safeSQLIdent(key) || seen[key] {
				continue
			}
			seen[key] = true
			extra = append(extra, key)
		}
	}
	sort.Strings(extra)
	for _, key := range extra {
		cols = append(cols, quoteSQLIdent(key)+" TEXT")
		names = append(names, key)
	}
	if _, err := db.Exec(`CREATE TABLE records (` + strings.Join(cols, ",") + `)`); err != nil {
		return nil, err
	}
	placeholders := make([]string, len(names))
	quoted := make([]string, len(names))
	for i, name := range names {
		placeholders[i] = "?"
		quoted[i] = quoteSQLIdent(name)
	}
	stmt := `INSERT INTO records(` + strings.Join(quoted, ",") + `) VALUES (` + strings.Join(placeholders, ",") + `)`
	for i, rec := range records {
		args := make([]any, len(names))
		for j, name := range names {
			if name == "id" && asString(rec["id"]) == "" {
				args[j] = fmt.Sprintf("row-%d", i+1)
				continue
			}
			if rec[name] == nil {
				args[j] = nil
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
	if !planHasQuery(plan) {
		return holdoutSupportsSlice(cand, holdout), cand, nil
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

// holdoutSupportsSlice repeats the slice test on the holdout rows for a finding
// that has no query to run again. The slice must differ from the rest in the
// same direction. A level shift has no comparison slice, so its series only has
// to be present.
func holdoutSupportsSlice(cand detectedPattern, holdout []map[string]any) bool {
	if cand.EventOver {
		return sliceStillReports(cand, holdout)
	}
	if cand.LevelShift {
		return holdoutEffectAgrees(cand, holdout)
	}
	in, rest := splitMeasure(cand, holdout, cand.Measure)
	if len(in) < 2 || len(rest) < 2 || cand.Effect == 0 {
		return false
	}
	return (meanOf(in) > meanOf(rest)) == (cand.Effect > 0) &&
		learning.PassesEffectSize(in, rest, learning.DefaultEffectD, learning.DefaultCliff) &&
		discoverySlicePValue(cand, holdout, cand.Measure) <= learning.DefaultAlpha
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
	if cand.EventOver {
		return sliceStillReports(cand, holdout)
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

func quoteSQLIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func repairDiscoverySQL(query string, records []map[string]any) string {
	reserved := map[string]string{}
	for _, rec := range records {
		for key := range rec {
			if sqlReservedIdent(key) {
				reserved[strings.ToLower(key)] = key
			}
		}
	}
	if len(reserved) == 0 {
		return query
	}
	return quoteReservedSQLIdents(query, reserved)
}

func sqlReservedIdent(name string) bool {
	switch strings.ToLower(name) {
	case "table", "index", "order", "group", "check", "default", "select", "from", "where":
		return true
	default:
		return false
	}
}

func quoteReservedSQLIdents(query string, reserved map[string]string) string {
	var b strings.Builder
	i := 0
	prev := ""
	clause := "start"
	pendingFilter := false
	filterDepth := 0
	for i < len(query) {
		if next, ok := skipSQLTrivia(query, i); ok {
			b.WriteString(query[i:next])
			i = next
			continue
		}
		if query[i] == '\'' {
			next := skipSQLString(query, i)
			b.WriteString(query[i:next])
			i = next
			continue
		}
		if query[i] == '"' || query[i] == '`' || query[i] == '[' {
			next := skipSQLQuotedIdent(query, i)
			b.WriteString(query[i:next])
			prev = "ident"
			i = next
			continue
		}
		if sqlIdentStart(query[i]) {
			start := i
			i++
			for i < len(query) && sqlIdentByte(query[i]) {
				i++
			}
			word := query[start:i]
			nextWord := peekSQLWord(query, i)
			lower := strings.ToLower(word)
			keyword := sqlKeywordUse(word, prev, nextWord, clause, filterDepth > 0)
			if _, ok := reserved[lower]; ok && !keyword {
				b.WriteString(quoteSQLIdent(word))
				prev = "ident"
			} else {
				b.WriteString(word)
				prev = lower
				if filterDepth == 0 {
					clause = nextSQLClause(clause, lower, nextWord, keyword)
				}
			}
			if lower == "filter" {
				pendingFilter = true
			}
			continue
		}
		if query[i] == '(' {
			if pendingFilter {
				filterDepth = 1
				pendingFilter = false
			} else if filterDepth > 0 {
				filterDepth++
			}
		}
		if query[i] == ')' && filterDepth > 0 {
			filterDepth--
		}
		b.WriteByte(query[i])
		if query[i] > ' ' {
			prev = string(query[i])
		}
		i++
	}
	return b.String()
}

func nextSQLClause(clause, word, next string, keyword bool) string {
	if !keyword {
		return clause
	}
	switch word {
	case "select":
		return "select"
	case "from":
		return "from"
	case "where":
		return "where"
	case "group", "order":
		if strings.EqualFold(next, "by") {
			return word
		}
	}
	return clause
}

func sqlKeywordUse(word, prev, next, clause string, inFilter bool) bool {
	lower := strings.ToLower(word)
	if lower == "select" && (prev == "" || prev == "(" || prev == ")" || prev == "union" || prev == "all" || prev == "intersect" || prev == "except" || prev == "as") {
		return true
	}
	switch clause {
	case "select":
		// FILTER (WHERE ...) is a clause inside the select list. FROM ends the list.
		if inFilter && lower == "where" && prev == "(" {
			return true
		}
		return lower == "from" && prev != "select" && prev != "distinct" && prev != "," && prev != "("
	case "from":
		return lower == "where" || ((lower == "group" || lower == "order") && strings.EqualFold(next, "by"))
	case "where", "group", "order":
		if inFilter && lower == "where" && prev == "(" {
			return true
		}
		return (lower == "group" || lower == "order") && strings.EqualFold(next, "by")
	}
	switch lower {
	case "select":
		// A query can start after a CTE, a set operator, or a closing parenthesis.
		return prev == "" || prev == "(" || prev == ")" || prev == "union" || prev == "all" || prev == "intersect" || prev == "except" || prev == "as"
	case "from":
		return prev != "" && prev != "delete" && prev != "distinct" && prev != "select" && prev != "," && prev != "(" && prev != "."
	case "where":
		return prev != "" && prev != "," && prev != "select" && prev != "distinct" && prev != "by" && (prev != "(" || inFilter)
	case "group", "order":
		return strings.EqualFold(next, "by")
	case "index", "check", "default":
		return prev == "create" || prev == "unique" || prev == "primary"
	case "table":
		return prev == "create" || prev == "drop" || prev == "alter"
	default:
		return false
	}
}

func skipSQLTrivia(query string, i int) (int, bool) {
	if i+1 < len(query) && query[i] == '-' && query[i+1] == '-' {
		i += 2
		for i < len(query) && query[i] != '\n' {
			i++
		}
		return i, true
	}
	if i+1 < len(query) && query[i] == '/' && query[i+1] == '*' {
		i += 2
		for i+1 < len(query) && !(query[i] == '*' && query[i+1] == '/') {
			i++
		}
		if i+1 < len(query) {
			i += 2
		} else {
			i = len(query)
		}
		return i, true
	}
	return i, false
}

func skipSQLString(query string, i int) int {
	i++
	for i < len(query) {
		if query[i] == '\'' {
			if i+1 < len(query) && query[i+1] == '\'' {
				i += 2
				continue
			}
			return i + 1
		}
		i++
	}
	return len(query)
}

func skipSQLQuotedIdent(query string, i int) int {
	open, close := query[i], query[i]
	if open == '[' {
		close = ']'
	}
	i++
	for i < len(query) {
		if query[i] == close {
			if close != ']' && i+1 < len(query) && query[i+1] == close {
				i += 2
				continue
			}
			return i + 1
		}
		i++
	}
	return len(query)
}

func peekSQLWord(query string, i int) string {
	for i < len(query) && query[i] <= ' ' {
		i++
	}
	if next, ok := skipSQLTrivia(query, i); ok {
		return peekSQLWord(query, next)
	}
	if i >= len(query) || !sqlIdentStart(query[i]) {
		return ""
	}
	start := i
	i++
	for i < len(query) && sqlIdentByte(query[i]) {
		i++
	}
	return query[start:i]
}

func sqlIdentStart(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b == '_'
}

func sqlIdentByte(b byte) bool {
	return sqlIdentStart(b) || b >= '0' && b <= '9'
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
