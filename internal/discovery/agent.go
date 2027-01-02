package discovery

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/codemode"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/source"
)

// discoveryMaxCuts bounds the thresholds one slice test may try.
const discoveryMaxCuts = 32

const discoverySpecialistPurpose = "discovery_specialist"

// RunDiscoverySpecialist lets an agent explore the records and returns the findings
// that pass verification. Every finding comes from the agent or from a generic tool
// scan, and says which. The checks a pack ships with never run here.
func (l *Loop) RunDiscoverySpecialist(ctx context.Context, d model.Domain, req Request, records []map[string]any, partition string) (DiscoveryQueryPlan, []Pattern, error) {
	if req.Budget == nil {
		tokens := req.MaxTokens
		if req.MaxCostUSD <= 0 && tokens <= 0 {
			tokens = DefaultRunTokens
		}
		req.Budget = NewBudget(req.MaxCostUSD, tokens, firstUnitCosts(req.UnitCosts, d.UnitCosts))
	}
	ctx, span := obs.Start(ctx, "invoke_agent discovery", obs.WithAttrs(
		"gen_ai.operation.name", "invoke_agent", "gen_ai.agent.name", "discovery", "agent_factory.partition", partition))
	plan, found, err := l.runDiscoveryHypothesisLoop(ctx, d, req, records, partition)
	span.Set("agent_factory.turns", plan.Turns)
	span.Set("agent_factory.discovery.path", plan.Path)
	if plan.Fallback != "" {
		span.Set("agent_factory.discovery.fallback", plan.Fallback)
	}
	span.Set("agent_factory.findings.count", len(found))
	span.FailErr(err)
	span.End()
	return plan, found, err
}

func firstUnitCosts(asked, domain map[string]float64) map[string]float64 {
	if len(asked) > 0 {
		return asked
	}
	return domain
}

func (l *Loop) recordDiscoveryRecovery(domainID, partition string, plan DiscoveryQueryPlan) {
	if l == nil || l.Host == nil {
		return
	}
	l.event("discovery_plan_recovered", map[string]any{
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

func DiscoveryPlanQuery(plan DiscoveryQueryPlan) string {
	if discoveryPlanKind(plan) == "sql" {
		return plan.SQL
	}
	return plan.Starlark
}

// CandidateQueryPlan returns the plan that found one candidate, so the holdout
// repeats that query and no other.
func CandidateQueryPlan(cand Pattern, keys []string) DiscoveryQueryPlan {
	plan := DiscoveryQueryPlan{Kind: cand.QueryKind, Measure: cand.Measure, SliceKeys: keys, Mechanism: cand.Mechanism}
	switch cand.QueryKind {
	case "tool", discoveryKindClaim:
	case "sql":
		plan.SQL = cand.Query
		plan.SQLSchema = cand.SQLSchema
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

// queryDiscovery runs one SQL or Starlark query over the records and returns what it
// gave back. The plan comes back with the layout the query ran against.
func (l *Loop) queryDiscovery(ctx context.Context, plan DiscoveryQueryPlan, d model.Domain, req Request, records []map[string]any) (any, DiscoveryQueryPlan, error) {
	if !PlanHasQuery(plan) {
		return nil, plan, fmt.Errorf("discovery plan has no query to run")
	}
	var raw any
	plan.TimeFields = d.PatternVocab.TimeFields
	plan.Kind = discoveryPlanKind(plan)
	switch plan.Kind {
	case "sql":
		pre := PreflightSQL(plan.SQL, records)
		if !pre.OK {
			return nil, plan, fmt.Errorf("sql preflight: %s", pre.Error)
		}
		query := plan.SQL
		if pre.Repaired != "" {
			query = pre.Repaired
		}
		schema := plan.SQLSchema
		if len(schema.Names) == 0 {
			var schemaErr error
			schema, schemaErr = SQLSchemaFrom(records)
			if schemaErr != nil {
				return nil, plan, schemaErr
			}
		}
		rows, err := executeDiscoverySQLOnLoop(ctx, l, query, records, source.CatalogSQLMaxRows, schema)
		if err != nil {
			return nil, plan, fmt.Errorf("%s", redactDiscoveryError(err))
		}
		for _, row := range rows {
			normalizeSQLSliceKeys(row, plan.SliceKeys)
		}
		raw = rows
		plan.SQLSchema = schema
	default:
		script := plan.Starlark
		pre := PreflightStarlark(script, records)
		if !pre.OK {
			return nil, plan, fmt.Errorf("starlark preflight: %s", pre.Error)
		}
		if pre.Repaired != "" {
			script = pre.Repaired
		}
		timeFields := d.PatternVocab.TimeFields
		if len(timeFields) == 0 {
			timeFields = []string{"ts", "timestamp"}
		}
		if len(records) > source.CatalogSQLMaxRows {
			return nil, plan, fmt.Errorf("starlark discovery refuses more than %d rows", source.CatalogSQLMaxRows)
		}
		typed := starlarkReadyRecords(records)
		tables, schemaMaps, err := starlarkTables(records, timeFields)
		if err != nil {
			return nil, plan, err
		}
		result, err := l.evalDiscoveryScript(ctx, d, records, script, map[string]any{
			"records":       typed,
			"tables":        tables,
			"table_schemas": schemaMaps,
			"detectors":     []any{},
			"slice_keys":    plan.SliceKeys,
			"group_by":      req.GroupBy,
			"measure":       plan.Measure,
			"time_fields":   timeFields,
			"mechanism":     first(plan.Mechanism, "slice_difference"),
		}, codemode.Limits{Timeout: 15 * time.Second, MaxSteps: codemode.HardAnalyticsMaxSteps, MemoryMB: starlarkMemoryMB(script, len(records)), MaxRows: source.CatalogSQLMaxRows, MaxScript: discoveryMaxScript, Analytics: true})
		if err != nil {
			return nil, plan, fmt.Errorf("%s", redactDiscoveryError(err))
		}
		raw = discoveryStarlarkValue(result.Value)
		if raw == nil {
			return nil, plan, fmt.Errorf("starlark discovery script produced no result")
		}
	}
	return raw, plan, nil
}

// starlarkMemoryMB is how much a script may allocate in all. It is counted over the
// whole run and never given back, so it has to grow with the rows. The engine's own
// script copies every row it reads and gets more than a script a model wrote.
func starlarkMemoryMB(script string, rows int) int {
	if engineScript(script) {
		return max(64, min(1024, rows/20))
	}
	return max(64, min(256, rows/100))
}

// engineScript reports whether a script is the engine's own, with only data filled
// in. The text has to match exactly, so a model cannot claim it.
func engineScript(script string) bool {
	head, body, ok := strings.Cut(strings.TrimSpace(script), "\n")
	data, named := strings.CutPrefix(head, "detectors = ")
	if !ok || !named || !json.Valid([]byte(data)) {
		return false
	}
	body = strings.TrimSpace(body)
	if body == strings.TrimSpace(packDiscoveryStarlark()) {
		return true
	}
	tests, err := discoveryTestScript(nil)
	_, want, _ := strings.Cut(tests, "\n")
	return err == nil && body == strings.TrimSpace(want)
}

// ExecuteDiscoveryPlan runs a query that tests something, and scores the slices it
// names on the records.
func (l *Loop) ExecuteDiscoveryPlan(ctx context.Context, plan DiscoveryQueryPlan, d model.Domain, req Request, records []map[string]any) ([]Pattern, error) {
	raw, plan, err := l.queryDiscovery(ctx, plan, d, req, records)
	if err != nil {
		return nil, err
	}
	if plan.Kind != "sql" && !usableDiscoveryResult(raw) {
		return nil, fmt.Errorf("starlark discovery script produced an invalid result")
	}
	found := parseDiscoveryFindings(raw, plan)
	if len(found) > 0 && len(records) > 0 && plan.Kind != "sql" && l.scriptIgnoresRecords(ctx, plan, d, req) {
		// A script that names its findings without reading a row would repeat them
		// on any holdout. Test those slices directly instead.
		for i := range found {
			found[i].QueryKind, found[i].Query = discoveryKindClaim, ""
		}
	}
	found = scoreDiscoveryFindings(found, records, plan)
	if plan.Kind == "sql" {
		for i := range found {
			found[i].SQLSchema = plan.SQLSchema
		}
	}
	sort.Slice(found, func(i, j int) bool {
		if found[i].Effect == found[j].Effect {
			return found[i].Mechanism < found[j].Mechanism
		}
		return abs(found[i].Effect) > abs(found[j].Effect)
	})
	return found, nil
}

// scriptIgnoresRecords reports whether a script still returns findings when it
// is given no rows at all.
func (l *Loop) scriptIgnoresRecords(ctx context.Context, plan DiscoveryQueryPlan, d model.Domain, req Request) bool {
	probe := &Loop{}
	if l != nil {
		probe.Host = l.Host
	}
	found, err := probe.ExecuteDiscoveryPlan(ctx, plan, d, req, []map[string]any{})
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

func parseDiscoveryFindings(raw any, plan DiscoveryQueryPlan) []Pattern {
	rows := findingsFromAny(raw)
	out := make([]Pattern, 0, len(rows))
	for _, row := range rows {
		slice := map[string]any{}
		switch typed := row["slice"].(type) {
		case map[string]any:
			slice = typed
		default:
			for _, key := range plan.SliceKeys {
				if v, ok := recordField(row, key); ok {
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
		out = append(out, Pattern{
			Mechanism: mech,
			Slice:     slice,
			Onset:     asString(row["onset"]),
			Support:   support,
			PValue:    asFloatVal(row["p_value"]),
			Effect:    effect,
			QueryKind: plan.Kind,
			Query:     DiscoveryPlanQuery(plan),
			Measure:   first(asString(row["measure"]), plan.Measure),
			SliceKeys: append([]string{}, plan.SliceKeys...),
			Basis:     parseBasis(row),
			Statement: clipDiscoveryText(first(asString(row["statement"]), asString(row["hypothesis"])), ledgerMaxStatement),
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
func scoreDiscoveryFindings(found []Pattern, records []map[string]any, plan DiscoveryQueryPlan) []Pattern {
	out := make([]Pattern, 0, len(found))
	panels := map[string]*seriesPanel{}
	rowsGiven := records
	for _, hit := range found {
		records := hit.over(rowsGiven)
		if hit.LevelShift {
			fillShiftLevels(&hit, records, first(hit.Measure, plan.Measure))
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
				fillShiftLevels(&hit, records, measure)
				out = append(out, hit)
				continue
			}
		}
		from := measure + "\x00" + hit.Basis.identity()
		if panels[from] == nil {
			panels[from] = newSeriesPanel(records, measure, plan.TimeFields)
		}
		hit.PValue = panelSlicePValue(panels[from], hit, records, measure, plan.TimeFields...)
		if hit.Path == discoveryPathDetector && changeKind(hit.Mechanism) == "" {
			// A pack check can name something that began in a slice, such as a shelf that
			// stopped selling. Its own past is then the clearer evidence of the two.
			change, _ := seriesChangeTest(hit, records, measure, plan.TimeFields...)
			hit.PValue = math.Min(1, 2*math.Min(hit.PValue, change))
		}
		if hit.LevelShift {
			fillShiftLevels(&hit, records, measure)
		}
		out = append(out, hit)
	}
	return out
}

// discoverySlicePValue is never zero, because zero means "not computed" to the
// callers. An exact separation keeps a tiny positive value.
func discoverySlicePValue(hit Pattern, records []map[string]any, measure string, timeFields ...string) float64 {
	return panelSlicePValue(newSeriesPanel(records, measure, timeFields), hit, records, measure, timeFields...)
}

func panelSlicePValue(panel *seriesPanel, hit Pattern, records []map[string]any, measure string, timeFields ...string) float64 {
	return math.Max(slicePValue(panel, hit, records, measure, timeFields...), 1e-300)
}

func slicePValue(panel *seriesPanel, hit Pattern, records []map[string]any, measure string, timeFields ...string) float64 {
	binary, inN := true, 0
	for i, val := range panel.values {
		if val != 0 && val != 1 {
			binary = false
		}
		if SliceMatches(hit.Slice, panel.rows[i]) {
			inN++
		}
	}
	if inN < 2 {
		return 1
	}
	outN := len(panel.values) - inN
	if outN >= 2 || binary && outN > 0 {
		sample := panel.split(hit.Slice)
		if binary {
			return sample.ratePValue(positives(sample.in), positives(sample.rest))
		}
		return math.Min(1, 2*math.Min(sample.meanDifferencePValue(), sample.extremeSharePValue()))
	}
	// No other rows carry the measure, so the slice can only be compared with
	// its own past. Being present in every row is not evidence.
	p, _ := seriesChangeTest(hit, records, measure, timeFields...)
	return p
}

func positives(values []float64) int {
	return atLeast(values, math.SmallestNonzeroFloat64)
}

func atLeast(values []float64, cut float64) int {
	n := 0
	for _, v := range values {
		if v >= cut {
			n++
		}
	}
	return n
}

// extremeSharePValue asks whether extreme values are more common in the slice. A
// short burst barely moves an average, so the mean test alone would miss it. The
// p-value is multiplied by the number of cut points tried.
func (s sliceSample) extremeSharePValue() float64 {
	seen := map[float64]bool{}
	cuts := []float64{}
	for _, v := range append(append([]float64{}, s.in...), s.rest...) {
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
		best = math.Min(best, s.ratePValue(atLeast(s.in, cut), atLeast(s.rest, cut)))
	}
	return math.Min(1, best*float64(len(cuts)))
}

// extremeSharePValue is the same test for readings that have no order.
func extremeSharePValue(in, rest []float64) float64 {
	return sliceSample{in: in, rest: rest, inWorth: float64(len(in)), restWorth: float64(len(rest))}.extremeSharePValue()
}

func SliceMatches(slice map[string]any, rec map[string]any) bool {
	if len(slice) == 0 {
		return true
	}
	for k, v := range slice {
		got, ok := recordField(rec, k)
		if !ok || !sliceValueEqual(got, v) {
			return false
		}
	}
	return true
}

func sliceValueEqual(got, want any) bool {
	if asString(got) == asString(want) {
		return true
	}
	if isBoolish(got) && isBoolish(want) {
		return canonicalBool(got) == canonicalBool(want)
	}
	if plainNumericText(asString(got)) && plainNumericText(asString(want)) {
		left, leftErr := strconv.ParseFloat(asString(got), 64)
		right, rightErr := strconv.ParseFloat(asString(want), 64)
		return leftErr == nil && rightErr == nil && left == right
	}
	return false
}

func plainNumericText(text string) bool {
	if text == "" || strings.ContainsAny(text, "eE") {
		return false
	}
	if text[0] == '-' {
		text = text[1:]
	}
	parts := strings.Split(text, ".")
	if len(parts) == 0 || len(parts) > 2 || parts[0] == "" {
		return false
	}
	for _, part := range parts {
		if part == "" {
			return false
		}
		for _, r := range part {
			if r < '0' || r > '9' {
				return false
			}
		}
	}
	return len(parts[0]) == 1 || parts[0][0] != '0'
}

func isBoolish(v any) bool {
	switch v.(type) {
	case bool:
		return true
	}
	text := strings.ToLower(asString(v))
	return text == "true" || text == "false"
}

func canonicalBool(v any) string {
	if b, ok := v.(bool); ok {
		if b {
			return "true"
		}
		return "false"
	}
	if strings.EqualFold(asString(v), "true") {
		return "true"
	}
	return "false"
}

// recordField reads a column without regard to case. Two spellings on one row
// are ambiguous, so the lookup reports the column as absent.
func recordField(rec map[string]any, name string) (any, bool) {
	if v, ok := rec[name]; ok {
		return v, true
	}
	var found any
	matches := 0
	for key, value := range rec {
		if strings.EqualFold(key, name) {
			found = value
			matches++
		}
	}
	if matches != 1 {
		return nil, false
	}
	return found, true
}

// normalizeSQLSliceKeys copies a case-variant SQL column onto the plan's slice key.
func normalizeSQLSliceKeys(row map[string]any, keys []string) {
	for _, key := range keys {
		if _, ok := row[key]; ok {
			continue
		}
		if v, ok := recordField(row, key); ok {
			row[key] = v
		}
	}
}

func sliceSupport(hit Pattern, records []map[string]any) int {
	n := 0
	for _, rec := range records {
		if SliceMatches(hit.Slice, rec) {
			n++
		}
	}
	return n
}

func executeDiscoverySQL(query string, records []map[string]any, maxRows int) ([]map[string]any, error) {
	return executeDiscoverySQLSchema(query, records, maxRows, SQLSchema{})
}

func executeDiscoverySQLSchema(query string, records []map[string]any, maxRows int, schema SQLSchema) ([]map[string]any, error) {
	return executeDiscoverySQLSchemaContext(context.Background(), query, records, maxRows, schema)
}

func executeDiscoverySQLSchemaContext(ctx context.Context, query string, records []map[string]any, maxRows int, schema SQLSchema) ([]map[string]any, error) {
	return executeDiscoverySQLOnLoop(ctx, nil, query, records, maxRows, schema)
}

func executeDiscoverySQLOnLoop(ctx context.Context, loop *Loop, query string, records []map[string]any, maxRows int, schema SQLSchema) ([]map[string]any, error) {
	if err := sqlLooksReadOnly(query); err != nil {
		return nil, err
	}
	if maxRows <= 0 {
		maxRows = source.CatalogSQLMaxRows
	}
	callerSchema := schema
	if loaded := loop.lookupDiscoveryCatalog(records, callerSchema); loaded != nil {
		return queryDiscoveryCatalog(ctx, loaded, query, maxRows, schema)
	}
	if _, err := foldDiscoveryRecords(records); err != nil {
		return nil, err
	}
	if len(schema.Names) == 0 && len(schema.Catalog.Tables) == 0 {
		var err error
		schema, err = SQLSchemaFrom(records)
		if err != nil {
			return nil, err
		}
		schema.TimeFields = callerSchema.TimeFields
	}
	folded, err := foldDiscoveryRecords(records)
	if err != nil {
		return nil, err
	}
	catalogSchema := schema.Catalog
	if len(catalogSchema.Tables) == 0 {
		inferred, err := source.InferCatalog(folded, schema.TimeFields)
		if err != nil {
			return nil, err
		}
		catalogSchema = inferred
	}
	loaded, owned, err := loadDiscoveryCatalog(loop, records, folded, catalogSchema, callerSchema)
	if err != nil {
		return nil, err
	}
	if owned {
		defer loaded.Close()
	}
	return queryDiscoveryCatalog(ctx, loaded, query, maxRows, schema)
}

func queryDiscoveryCatalog(ctx context.Context, loaded *source.Catalog, query string, maxRows int, schema SQLSchema) ([]map[string]any, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	page, err := loaded.Query(ctx, query, source.CatalogQueryOptions(maxRows))
	if err != nil {
		return nil, err
	}
	if page.Meta.Truncated {
		obs.IncSandboxLimit(obs.SandboxSQL, obs.SandboxRows)
		return page.Rows, fmt.Errorf("sql result truncated at %d rows", maxRows)
	}
	aliases := schema.Aliases
	if aliases == nil {
		aliases = loaded.Aliases["records"]
	}
	out := make([]map[string]any, 0, len(page.Rows))
	for _, row := range page.Rows {
		restorediscoverySQLAliases(row, aliases)
		for _, tableAliases := range loaded.Aliases {
			restorediscoverySQLAliases(row, tableAliases)
		}
		out = append(out, row)
	}
	return out, nil
}

// SQLSchema is the column layout one discovery SQL run loads.
type SQLSchema struct {
	Names      []string
	Sources    []string
	Aliases    map[string]string
	Catalog    source.CatalogSchema
	TimeFields []string
}

func SQLSchemaFrom(records []map[string]any) (SQLSchema, error) {
	names, sources, aliases, err := discoverySQLColumns(records)
	if err != nil {
		return SQLSchema{}, err
	}
	catalog, err := source.InferCatalog(records, nil)
	if err != nil {
		return SQLSchema{}, err
	}
	return SQLSchema{Names: names, Sources: sources, Aliases: aliases, Catalog: catalog}, nil
}

func (s SQLSchema) Identity() string {
	keys := make([]string, 0, len(s.Aliases))
	for key := range s.Aliases {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, key+"="+s.Aliases[key])
	}
	return strings.Join(s.Names, ",") + "|" + strings.Join(parts, ",")
}

// foldDiscoveryRecords validates each row once and indexes its columns by lowercase name.
func foldDiscoveryRecords(records []map[string]any) ([]map[string]any, error) {
	out := make([]map[string]any, len(records))
	for i, rec := range records {
		folded, err := foldDiscoveryRecord(rec)
		if err != nil {
			return nil, err
		}
		out[i] = folded
	}
	return out, nil
}

func foldDiscoveryRecord(rec map[string]any) (map[string]any, error) {
	folded := make(map[string]any, len(rec))
	for key, value := range rec {
		name := strings.ToLower(key)
		if _, exists := folded[name]; exists {
			return nil, fmt.Errorf("record has two spellings of %q", name)
		}
		folded[name] = value
	}
	return folded, nil
}

// discoverySQLColumns lists the loaded columns, including a safe alias for each
// SQLite keyword. Names are unique without regard to case, because SQLite is.
func discoverySQLColumns(records []map[string]any) (names, sources []string, aliases map[string]string, err error) {
	names = []string{"id"}
	sources = []string{"id"}
	taken := map[string]bool{"id": true}
	extra := []string{}
	if _, err := foldDiscoveryRecords(records); err != nil {
		return nil, nil, nil, err
	}
	for _, rec := range records {
		for key := range rec {
			folded := strings.ToLower(key)
			if !safeSQLIdent(key) || taken[folded] {
				continue
			}
			taken[folded] = true
			extra = append(extra, key)
		}
	}
	sort.Strings(extra)
	aliases = map[string]string{}
	for _, key := range extra {
		names = append(names, key)
		sources = append(sources, key)
		if !sqlReservedIdent(key) {
			continue
		}
		alias := discoverySQLAlias(key, taken)
		taken[strings.ToLower(alias)] = true
		names = append(names, alias)
		sources = append(sources, key)
		aliases[key] = alias
	}
	return names, sources, aliases, nil
}

// restorediscoverySQLAliases copies an alias projection back to the original
// column name, so a slice key such as group is still present.
func restorediscoverySQLAliases(row map[string]any, aliases map[string]string) {
	for original, alias := range aliases {
		if _, exists := row[original]; exists {
			continue
		}
		for key, value := range row {
			if strings.EqualFold(key, alias) {
				row[original] = value
				break
			}
		}
	}
}

func (l *Loop) ReplicateDiscoveryHoldout(ctx context.Context, plan DiscoveryQueryPlan, cand Pattern, holdout []map[string]any, d model.Domain, req Request) (bool, Pattern, error) {
	if len(holdout) == 0 {
		return false, cand, nil
	}
	if cand.Basis != nil {
		return l.basisHoldout(ctx, cand, d, req, holdout)
	}
	if !PlanHasQuery(plan) {
		return HoldoutSupportsSlice(cand, holdout), cand, nil
	}
	found, err := l.ExecuteDiscoveryPlan(ctx, plan, d, req, holdout)
	if err != nil {
		return false, cand, err
	}
	if HoldoutSupportsQuery(cand, found, holdout) {
		return true, cand, nil
	}
	return false, cand, nil
}

// HoldoutSupportsSlice repeats the slice test on the holdout rows for a finding
// that has no query to run again. The slice must differ from the rest in the
// same direction. A level shift has no comparison slice, so its series only has
// to be present.
func HoldoutSupportsSlice(cand Pattern, holdout []map[string]any) bool {
	return holdoutFindingConfirms(cand, holdout)
}

func HoldoutSupportsQuery(cand Pattern, found []Pattern, holdout []map[string]any) bool {
	for _, hit := range found {
		if hit.Mechanism != cand.Mechanism {
			continue
		}
		if sliceContains(hit.Slice, cand.Slice) || sliceContains(cand.Slice, hit.Slice) {
			if !queryHitSignificant(hit) {
				continue
			}
			if cand.Effect != 0 && hit.Effect != 0 && (cand.Effect > 0) != (hit.Effect > 0) {
				continue
			}
			if holdoutFindingConfirms(cand, holdout) {
				return true
			}
		}
	}
	return holdoutFindingConfirms(cand, holdout)
}

func starlarkTables(records []map[string]any, timeFields []string) (map[string]any, []map[string]any, error) {
	groups, order, err := source.NamedTables(records)
	if err != nil {
		return nil, nil, err
	}
	catalog, err := source.InferCatalog(records, timeFields)
	if err != nil {
		return nil, nil, err
	}
	tables := map[string]any{}
	for _, name := range order {
		tables[name] = starlarkReadyRecords(groups[name])
	}
	schemas := make([]map[string]any, 0, len(catalog.Tables))
	for _, table := range catalog.Tables {
		schemas = append(schemas, map[string]any{
			"name":                table.Name,
			"row_count":           table.RowCount,
			"timestamp_column":    table.TimestampColumn,
			"timestamp_known":     table.TimestampKnown,
			"timestamp_warning":   table.TimestampWarning,
			"entity_keys":         table.EntityKeys,
			"entity_keys_known":   table.EntityKeysKnown,
			"entity_keys_warning": table.EntityKeysWarning,
			"warnings":            table.Warnings,
			"columns":             table.Columns,
		})
	}
	return tables, schemas, nil
}

func sqlTableNames(records []map[string]any) []string {
	_, order, err := source.NamedTables(records)
	if err != nil {
		return []string{"records"}
	}
	return order
}

func starlarkReadyRecords(records []map[string]any) []map[string]any {
	out := make([]map[string]any, 0, len(records))
	for _, rec := range records {
		row := make(map[string]any, len(rec))
		for key, value := range rec {
			if looksNumeric(value) && !codeLikeNumber(value) {
				row[key] = asFloatVal(value)
				continue
			}
			row[key] = value
		}
		out = append(out, row)
	}
	return out
}

func sqlReservedIdent(name string) bool {
	_, ok := sqliteKeywords[strings.ToLower(name)]
	return ok
}

func discoverySQLAlias(name string, taken map[string]bool) string {
	base := "sql_" + strings.ToLower(name)
	alias := base
	for n := 2; taken[strings.ToLower(alias)]; n++ {
		alias = fmt.Sprintf("%s_%d", base, n)
	}
	return alias
}

func discoverySQLAliases(records []map[string]any) map[string]string {
	_, _, aliases, err := discoverySQLColumns(records)
	if err != nil {
		return nil
	}
	return aliases
}

// sqliteKeywords is the SQLite keyword list. A column with one of these names
// is also loaded under a safe alias.
var sqliteKeywords = map[string]struct{}{
	"abort": {}, "action": {}, "add": {}, "after": {}, "all": {}, "alter": {}, "always": {}, "analyze": {}, "and": {}, "as": {}, "asc": {}, "attach": {}, "autoincrement": {},
	"before": {}, "begin": {}, "between": {}, "by": {}, "cascade": {}, "case": {}, "cast": {}, "check": {}, "collate": {}, "column": {}, "commit": {}, "conflict": {}, "constraint": {}, "create": {}, "cross": {}, "current": {}, "current_date": {}, "current_time": {}, "current_timestamp": {},
	"database": {}, "default": {}, "deferrable": {}, "deferred": {}, "delete": {}, "desc": {}, "detach": {}, "distinct": {}, "do": {}, "drop": {},
	"each": {}, "else": {}, "end": {}, "escape": {}, "except": {}, "exclude": {}, "exclusive": {}, "exists": {}, "explain": {},
	"fail": {}, "filter": {}, "first": {}, "following": {}, "for": {}, "foreign": {}, "from": {}, "full": {},
	"generated": {}, "glob": {}, "group": {}, "groups": {},
	"having": {},
	"if":     {}, "ignore": {}, "immediate": {}, "in": {}, "index": {}, "indexed": {}, "initially": {}, "inner": {}, "insert": {}, "instead": {}, "intersect": {}, "into": {}, "is": {}, "isnull": {},
	"join": {},
	"key":  {},
	"last": {}, "left": {}, "like": {}, "limit": {},
	"match": {}, "materialized": {},
	"natural": {}, "no": {}, "not": {}, "nothing": {}, "notnull": {}, "null": {}, "nulls": {},
	"of": {}, "offset": {}, "on": {}, "or": {}, "order": {}, "others": {}, "outer": {}, "over": {},
	"partition": {}, "plan": {}, "pragma": {}, "preceding": {}, "primary": {},
	"query": {},
	"raise": {}, "range": {}, "recursive": {}, "references": {}, "regexp": {}, "reindex": {}, "release": {}, "rename": {}, "replace": {}, "restrict": {}, "returning": {}, "right": {}, "rollback": {}, "row": {}, "rows": {},
	"savepoint": {}, "select": {}, "set": {},
	"table": {}, "temp": {}, "temporary": {}, "then": {}, "ties": {}, "to": {}, "transaction": {}, "trigger": {},
	"unbounded": {}, "union": {}, "unique": {}, "update": {}, "using": {},
	"vacuum": {}, "values": {}, "view": {}, "virtual": {},
	"when": {}, "where": {}, "window": {}, "with": {}, "without": {},
}

func CasesToDiscoveryRecords(cases []model.Case) []map[string]any {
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
