package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

const (
	discoveryLoopMaxTurns  = 4
	discoveryLoopMaxTools  = 32
	discoveryFindingCap    = 8
	discoveryGenericCap    = 3
	discoveryLoopPurpose   = discoverySpecialistPurpose
	discoveryCriticPurpose = "discovery_critic"
	discoveryPathLoop      = "hypothesis_loop"
	discoveryPathToolScan  = "tool_scan"
	discoveryPathRepair    = "repair_retry"
	discoveryPathFallback  = "pack_detector"
	discoveryPathModelPlan = "model_plan"
)

// discoveryKindClaim marks a slice the model named without a query. The engine
// tests the slice itself, on the discovery rows and again on the holdout rows.
const discoveryKindClaim = "slice_claim"

type discoveryLedgerEntry struct {
	Hypothesis string
	Slice      map[string]any
	Mechanism  string
	Status     string
	PValue     float64
	Effect     float64
	Support    int
	Path       string
	Round      int
}

func (f *Factory) runDiscoveryHypothesisLoop(ctx context.Context, d model.Domain, req InvestigationRequest, records []map[string]any, partition string) (DiscoveryQueryPlan, []detectedPattern, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	keys := discoverySliceKeys(d, req, records)
	measure := inferMeasure(req, records, d.PatternVocab)
	plan := DiscoveryQueryPlan{SliceKeys: keys, Measure: measure, Kind: "starlark", Path: discoveryPathLoop}
	ledger := []discoveryLedgerEntry{}
	scanFindings, scanNotes := f.scanDiscoveryTools(d, req, records, keys, measure)
	for _, hit := range scanFindings {
		hit.Path = discoveryPathToolScan
		ledger = append(ledger, ledgerFromPattern(hit, "tested", 0))
	}

	var lastErr error
	modelFindings := []detectedPattern{}
	turns := 0
	providerFailed := false
	for turn := 1; turn <= discoveryLoopMaxTurns; turn++ {
		turns = turn
		resp, callErr := f.promptDiscoveryLoop(ctx, d, req, records, partition, turn, scanNotes, ledger, lastErr)
		if callErr != nil {
			lastErr = callErr
			providerFailed = true
			f.recordDiscoveryRecovery(d.ID, partition, DiscoveryQueryPlan{Recovery: "provider_error", OriginalError: callErr.Error(), Path: discoveryPathLoop, Fallback: "provider_error"})
			if strings.Contains(strings.ToLower(callErr.Error()), "unavailable") || strings.Contains(strings.ToLower(callErr.Error()), "truncated") {
				if strings.Contains(strings.ToLower(callErr.Error()), "unavailable") {
					plan.Turns = turn
					plan.Path = discoveryPathLoop
					plan.Fallback = "provider_error"
					plan.OriginalError = callErr.Error()
					return plan, nil, callErr
				}
			}
			continue
		}
		if len(resp.ToolCalls) > 0 {
			toolFindings, notes := f.executeDiscoveryToolCalls(d, req, records, keys, measure, resp.ToolCalls)
			scanNotes = append(scanNotes, notes...)
			for _, hit := range toolFindings {
				hit.Path = discoveryPathLoop
				modelFindings = append(modelFindings, hit)
				ledger = append(ledger, ledgerFromPattern(hit, "tested", turn))
			}
		}
		parsed := parseDiscoveryPlan(resp, DiscoveryQueryPlan{SliceKeys: keys, Measure: measure})
		if direct := findingsFromModelResponse(resp, parsed); !planHasQuery(parsed) && hasSliceFindings(direct) {
			parsed.Kind = discoveryKindClaim
			for i := range direct {
				direct[i].QueryKind = discoveryKindClaim
			}
			direct = filterDiscoveryFindings(direct, records, parsed)
			path := discoveryPathModelPlan
			if turn > 1 {
				path = discoveryPathRepair
			}
			for i := range direct {
				direct[i].Path = path
				ledger = append(ledger, ledgerFromPattern(direct[i], "supported", turn))
			}
			modelFindings = append(modelFindings, direct...)
			plan = parsed
			plan.Path = path
			plan.Turns = turn
			break
		}
		if !planHasQuery(parsed) && len(resp.ToolCalls) == 0 {
			reason := emptyPlanReason(resp)
			lastErr = fmt.Errorf("%s", reason)
			f.recordDiscoveryRecovery(d.ID, partition, DiscoveryQueryPlan{Recovery: reason, OriginalError: reason, Path: discoveryPathLoop, Fallback: reason})
			continue
		}
		if !planHasQuery(parsed) {
			continue
		}
		found, execErr := f.executeDiscoveryPlan(ctx, parsed, d, req, records)
		if execErr != nil {
			lastErr = execErr
			continue
		}
		found = filterDiscoveryFindings(found, records, parsed)
		if !hasSliceFindings(found) {
			lastErr = fmt.Errorf("plan confirmed nothing")
			f.recordDiscoveryRecovery(d.ID, partition, DiscoveryQueryPlan{Kind: parsed.Kind, Recovery: "empty_findings", OriginalError: lastErr.Error(), Path: discoveryPathLoop, Fallback: "empty_findings"})
			continue
		}
		path := discoveryPathModelPlan
		parsed.Kind = discoveryPlanKind(parsed)
		if parsed.Kind == "starlark" && strings.TrimSpace(parsed.Starlark) == packDiscoveryStarlark() {
			path = discoveryPathFallback
		}
		if turn > 1 && path != discoveryPathFallback {
			path = discoveryPathRepair
		}
		for i := range found {
			found[i].Path = path
			ledger = append(ledger, ledgerFromPattern(found[i], "supported", turn))
		}
		modelFindings = append(modelFindings, found...)
		plan = parsed
		plan.Path = path
		plan.Turns = turn
		if turn > 1 {
			plan.Recovered = true
			plan.Recovery = path
			if lastErr != nil {
				plan.OriginalError = lastErr.Error()
			}
		}
		break
	}

	combined := append([]detectedPattern{}, scanFindings...)
	combined = append(combined, modelFindings...)
	combined = filterDiscoveryFindings(combined, records, plan)
	combined = f.criticDiscoveryFindings(ctx, d, req, combined, scanNotes)
	combined = verifyDiscoveryFindings(combined, records, plan)
	if len(combined) > 0 {
		if plan.Path == "" {
			plan.Path = discoveryPathLoop
		}
		if len(modelFindings) == 0 && len(scanFindings) > 0 {
			plan.Path = discoveryPathToolScan
			if lastErr != nil {
				plan.Recovered = true
				plan.Recovery = discoveryPathToolScan
				plan.OriginalError = lastErr.Error()
				plan.Fallback = discoveryFallbackReason(lastErr)
				f.recordDiscoveryRecovery(d.ID, partition, plan)
			}
		}
		plan.Turns = turns
		stampFindingPath(combined, plan.Path)
		return plan, combined, nil
	}

	if providerFailed && lastErr != nil && strings.Contains(strings.ToLower(lastErr.Error()), "unavailable") {
		plan.Turns = turns
		plan.Path = discoveryPathLoop
		plan.Fallback = "provider_error"
		plan.OriginalError = lastErr.Error()
		return plan, nil, lastErr
	}

	fallback, found, ferr := f.fallbackPackDetector(ctx, d, req, records, partition, plan, lastErr)
	fallback.Turns = turns
	return fallback, found, ferr
}

func (f *Factory) fallbackPackDetector(ctx context.Context, d model.Domain, req InvestigationRequest, records []map[string]any, partition string, plan DiscoveryQueryPlan, cause error) (DiscoveryQueryPlan, []detectedPattern, error) {
	fallback := plan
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
	reason := "no_confirmed_findings"
	if cause != nil {
		reason = discoveryFallbackReason(cause)
		fallback.OriginalError = cause.Error()
	}
	if execErr != nil {
		fallback.Recovered = false
		fallback.Recovery = "execution_failed"
		fallback.Path = discoveryPathFallback
		fallback.Fallback = reason
		f.recordDiscoveryRecovery(d.ID, partition, fallback)
		if cause != nil {
			return fallback, nil, fmt.Errorf("discovery execution failed: %v; pack detector: %w", cause, execErr)
		}
		return fallback, nil, fmt.Errorf("discovery execution failed: %w", execErr)
	}
	found = filterDiscoveryFindings(found, records, fallback)
	found = verifyDiscoveryFindings(found, records, fallback)
	fallback.Recovered = true
	fallback.Recovery = discoveryPathFallback
	fallback.Path = discoveryPathFallback
	fallback.Fallback = reason
	stampFindingPath(found, discoveryPathFallback)
	f.recordDiscoveryRecovery(d.ID, partition, fallback)
	return fallback, found, nil
}

func discoveryFallbackReason(cause error) string {
	if cause == nil {
		return "no_confirmed_findings"
	}
	msg := strings.ToLower(cause.Error())
	switch {
	case strings.Contains(msg, "truncat"):
		return "truncated"
	case strings.Contains(msg, "empty"):
		return "empty_response"
	case strings.Contains(msg, "unparse"):
		return "unparseable"
	case strings.Contains(msg, "confirmed nothing"):
		return "empty_findings"
	case strings.Contains(msg, "nested"):
		return "nested_plan"
	default:
		return "execution_error"
	}
}

func (f *Factory) promptDiscoveryLoop(ctx context.Context, d model.Domain, req InvestigationRequest, records []map[string]any, partition string, turn int, scanNotes []map[string]any, ledger []discoveryLedgerEntry, lastErr error) (providers.Response, error) {
	keys := discoverySliceKeys(d, req, records)
	measure := inferMeasure(req, records, d.PatternVocab)
	sample := records
	if len(sample) > 8 {
		sample = sample[:8]
	}
	tools := f.discoveryToolDefs(d)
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
		"turn":         turn,
		"max_turns":    discoveryLoopMaxTurns,
		"scan":         scanNotes,
		"ledger":       ledgerMaps(ledger),
		"tools":        toolNames(tools),
	}
	if lastErr != nil {
		snapshot["previous_error"] = lastErr.Error()
	}
	provider := f.Provider
	if provider == nil {
		provider = f.workerProvider()
	}
	instructions := discoveryLoopPrompt(d, req, keys, measure, turn)
	reqComplete := providers.Request{
		Purpose:        discoveryLoopPurpose,
		Instructions:   instructions,
		Snapshot:       snapshot,
		Tools:          tools,
		JSONSchema:     discoveryPlanSchema(),
		JSONSchemaName: "discovery_query_plan",
		MaxTokens:      8192,
	}
	resp, err := completeDiscoveryTurn(ctx, provider, reqComplete)
	if err != nil {
		return resp, err
	}
	return resp, nil
}

func completeDiscoveryTurn(ctx context.Context, provider providers.Provider, req providers.Request) (providers.Response, error) {
	if provider == nil {
		return providers.Response{}, fmt.Errorf("discovery provider is unavailable")
	}
	resp, err := provider.Complete(ctx, req)
	if err != nil {
		return resp, err
	}
	if !truncatedAnswer(resp) {
		return resp, nil
	}
	retry := req
	retry.MaxTokens = providers.EscalateMaxTokens(req.MaxTokens, false)
	resp, err = provider.Complete(ctx, retry)
	if err != nil {
		return resp, err
	}
	if !truncatedAnswer(resp) {
		return resp, nil
	}
	compact := req
	compact.SkipTruncationRetry = true
	compact.ReasoningEffort = "none"
	compact.MaxTokens = 2048
	compact.Instructions = strings.TrimSpace(req.Instructions + "\nReturn one compact JSON object with kind, starlark, sql, measure, mechanism, and slice_keys. Do not add commentary.")
	resp, err = provider.Complete(ctx, compact)
	if err != nil {
		return resp, err
	}
	if truncatedAnswer(resp) {
		return resp, fmt.Errorf("truncated discovery response")
	}
	return resp, nil
}

func discoveryPlanSchema() map[string]any {
	return map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"properties": map[string]any{
			"kind":       map[string]any{"type": "string"},
			"starlark":   map[string]any{"type": "string"},
			"sql":        map[string]any{"type": "string"},
			"measure":    map[string]any{"type": "string"},
			"mechanism":  map[string]any{"type": "string"},
			"slice_keys": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"answer":     map[string]any{"type": "string"},
			"findings":   map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
		},
	}
}

func discoveryLoopPrompt(d model.Domain, req InvestigationRequest, keys []string, measure string, turn int) string {
	return strings.TrimSpace(fmt.Sprintf(`You are a specialist discovery agent in a bounded hypothesis loop (turn %d of %d).
First read the deterministic scan tools, then form slice-level hypotheses, then test them.
Call registered read-only tools when useful, including pattern scan tools and labeled forecasting or regime tools. You may also return one bounded Starlark script and/or one read-only SQL SELECT over table records.
Use only pack slice_keys %v and measure %q. Do not hard-code column names that are absent from slice_keys.
Reject empty slice values. Do not claim a mechanism without a slice and supporting statistic.
A query that returns only totals or confirms nothing is not success.
Question: %s
Return JSON with kind, starlark, sql, measure, mechanism, and slice_keys.
Starlark globals: records, detectors, slice_keys, group_by, measure, time_fields, mechanism.
SQL must be a single SELECT or WITH query. Caps: 8192-byte scripts, 32 tool calls, 20000 rows.`, turn, discoveryLoopMaxTurns, keys, measure, req.Question))
}

func (f *Factory) discoveryRegistryTools(d model.Domain) []registeredTool {
	tools := append([]registeredTool{}, f.patternBuiltinTools()...)
	tools = append(tools, f.compareRecordsTool())
	if forecastToolsEnabled(d) {
		tools = append(tools, f.forecastBuiltinTools()...)
	}
	return tools
}

func (f *Factory) discoveryToolDefs(d model.Domain) []providers.ToolDef {
	registered := f.discoveryRegistryTools(d)
	out := make([]providers.ToolDef, 0, len(registered))
	for _, tool := range registered {
		out = append(out, providers.ToolDef{Type: "function", Function: providers.ToolFunction{Name: tool.Name, Description: tool.Description, Parameters: tool.InputSchema}})
	}
	return out
}

func (f *Factory) callDiscoveryRegistryTool(name string, args map[string]any) (any, error) {
	if got, handled, err := f.handlePatternTool(name, args); handled {
		return got, err
	}
	if got, handled, err := f.handleCompareRecordsTool(name, args); handled {
		return got, err
	}
	if got, handled, err := f.handleForecastTool(name, args); handled {
		return got, err
	}
	return nil, fmt.Errorf("unknown discovery tool %s", name)
}

func (f *Factory) scanDiscoveryTools(d model.Domain, req InvestigationRequest, records []map[string]any, keys []string, measure string) ([]detectedPattern, []map[string]any) {
	notes := []map[string]any{}
	found := []detectedPattern{}
	called := 0
	for _, tool := range f.discoveryRegistryTools(d) {
		if called >= discoveryLoopMaxTools {
			break
		}
		if skipDiscoveryForecastScan(tool.Name) {
			continue
		}
		args := defaultDiscoveryToolArgs(tool, records, keys, measure, req)
		if args == nil {
			continue
		}
		called++
		raw, err := f.callDiscoveryRegistryTool(tool.Name, args)
		note := map[string]any{"tool": tool.Name, "ok": err == nil}
		if err != nil {
			note["error"] = err.Error()
			notes = append(notes, note)
			continue
		}
		note["result"] = summarizeToolResult(raw)
		notes = append(notes, note)
		found = append(found, findingsFromToolResult(tool.Name, raw, DiscoveryQueryPlan{SliceKeys: keys, Measure: measure, Mechanism: "slice_difference"})...)
		found = append(found, findingsFromForecastResult(tool.Name, raw, records, keys, measure)...)
	}
	return filterDiscoveryFindings(found, records, DiscoveryQueryPlan{SliceKeys: keys, Measure: measure}), notes
}

func (f *Factory) executeDiscoveryToolCalls(d model.Domain, req InvestigationRequest, records []map[string]any, keys []string, measure string, calls []providers.ToolCall) ([]detectedPattern, []map[string]any) {
	found := []detectedPattern{}
	notes := []map[string]any{}
	limit := len(calls)
	if limit > discoveryLoopMaxTools {
		limit = discoveryLoopMaxTools
	}
	for i := 0; i < limit; i++ {
		call := calls[i]
		args := map[string]any{}
		if strings.TrimSpace(call.Function.Arguments) != "" {
			_ = json.Unmarshal([]byte(call.Function.Arguments), &args)
		}
		args = mergeDiscoveryToolArgs(args, records, keys, measure, req)
		raw, err := f.callDiscoveryRegistryTool(call.Function.Name, args)
		note := map[string]any{"tool": call.Function.Name, "ok": err == nil}
		if err != nil {
			note["error"] = err.Error()
			notes = append(notes, note)
			continue
		}
		note["result"] = summarizeToolResult(raw)
		notes = append(notes, note)
		found = append(found, findingsFromToolResult(call.Function.Name, raw, DiscoveryQueryPlan{SliceKeys: keys, Measure: measure, Mechanism: "slice_difference"})...)
		found = append(found, findingsFromForecastResult(call.Function.Name, raw, records, keys, measure)...)
	}
	return found, notes
}

func defaultDiscoveryToolArgs(tool registeredTool, records []map[string]any, keys []string, measure string, req InvestigationRequest) map[string]any {
	props := schemaProperties(tool.InputSchema)
	if len(props) == 0 {
		return mergeDiscoveryToolArgs(map[string]any{}, records, keys, measure, req)
	}
	args := map[string]any{}
	if _, ok := props["records"]; ok {
		args["records"] = records
	}
	if _, ok := props["group_by"]; ok {
		if len(keys) == 0 {
			return nil
		}
		args["group_by"] = keys
	}
	if _, ok := props["outcome"]; ok {
		args["outcome"] = measure
	}
	if _, ok := props["measure"]; ok {
		args["measure"] = measure
	}
	if _, ok := props["values"]; ok {
		values := seriesFromRecords(records, measure)
		if len(values) == 0 {
			return nil
		}
		args["values"] = values
	}
	if _, ok := props["history"]; ok {
		values := seriesFromRecords(records, measure)
		if len(values) == 0 {
			return nil
		}
		args["history"] = values
	}
	if _, ok := props["sales"]; ok {
		sales := seriesFromRecords(records, firstPresentMeasure(records, "sales_qty", measure))
		inventory := seriesFromRecords(records, firstPresentMeasure(records, "on_hand", "inventory"))
		if len(sales) == 0 || len(inventory) == 0 {
			return nil
		}
		args["sales"] = sales
		args["inventory"] = inventory
	}
	if _, ok := props["rows"]; ok {
		args["rows"] = records
	}
	if _, ok := props["logs"]; ok {
		logs, metrics, traces := splitTelemetry(records)
		if len(logs)+len(metrics)+len(traces) == 0 {
			return nil
		}
		args["logs"] = logs
		args["metrics"] = metrics
		args["traces"] = traces
	}
	for _, key := range stringSlice(tool.InputSchema["required"]) {
		if _, ok := args[key]; !ok {
			return nil
		}
	}
	if len(args) == 0 {
		return nil
	}
	return args
}

func mergeDiscoveryToolArgs(args map[string]any, records []map[string]any, keys []string, measure string, req InvestigationRequest) map[string]any {
	if args == nil {
		args = map[string]any{}
	}
	if _, ok := args["records"]; !ok {
		args["records"] = records
	}
	if _, ok := args["group_by"]; !ok && len(keys) > 0 {
		args["group_by"] = keys
	}
	if _, ok := args["outcome"]; !ok && measure != "" {
		args["outcome"] = measure
	}
	if _, ok := args["measure"]; !ok && measure != "" {
		args["measure"] = measure
	}
	if _, ok := args["values"]; !ok {
		if values := seriesFromRecords(records, measure); len(values) > 0 {
			args["values"] = values
		}
	}
	if _, ok := args["history"]; !ok {
		if values := seriesFromRecords(records, measure); len(values) > 0 {
			args["history"] = values
		}
	}
	_ = req
	return args
}

func schemaProperties(schema map[string]any) map[string]any {
	if schema == nil {
		return nil
	}
	props, _ := schema["properties"].(map[string]any)
	return props
}

func skipDiscoveryForecastScan(name string) bool {
	switch name {
	case "detect_regime_shifts", "residual_regime_critic":
		return false
	case "forecast_series", "backtest_forecast", "select_forecast_model", "forecast_tsfm",
		"classify_demand_pattern", "forecast_intermittent", "impute_stockouts", "reconcile_hierarchy",
		"calibrate_intervals", "forecast_global_panel":
		return true
	default:
		return false
	}
}

func firstPresentMeasure(records []map[string]any, names ...string) string {
	for _, name := range names {
		if name == "" {
			continue
		}
		for _, rec := range records {
			if _, ok := measureValue(rec, name); ok {
				return name
			}
		}
	}
	return ""
}

func findingsFromForecastResult(tool string, raw any, records []map[string]any, keys []string, measure string) []detectedPattern {
	payload, _ := raw.(map[string]any)
	if payload == nil {
		encoded, err := json.Marshal(raw)
		if err != nil {
			return nil
		}
		_ = json.Unmarshal(encoded, &payload)
	}
	if payload == nil {
		return nil
	}
	slice := forecastSeriesSlice(records, keys, measure)
	if !sliceHasValues(slice) {
		return nil
	}
	var indexes []int
	switch tool {
	case "residual_regime_critic":
		if confirmed, _ := payload["confirmed"].(bool); confirmed {
			indexes = append(indexes, int(asFloatVal(payload["index"])))
		}
	case "detect_regime_shifts":
		for _, row := range findingsFromAny(payload["regimes"]) {
			indexes = append(indexes, int(asFloatVal(row["index"])))
		}
	}
	values := seriesFromRecords(records, measure)
	best := detectedPattern{PValue: 1}
	for _, idx := range indexes {
		p, effect := levelShiftTest(values, idx)
		if p >= best.PValue {
			continue
		}
		best = detectedPattern{
			Mechanism: "regime_shift", Slice: slice, Support: len(values), PValue: p, Effect: effect,
			Onset: seriesStampAt(records, measure, idx), Measure: measure,
			SliceKeys: append([]string{}, keys...), QueryKind: "tool", Query: tool, Path: discoveryPathToolScan, LevelShift: true,
		}
	}
	if best.PValue > learning.DefaultAlpha {
		return nil
	}
	return []detectedPattern{best}
}

// levelShiftTest compares one series before and after a change point. A regime
// claim is about time, so a slice-versus-rest test does not apply to it. Block
// means absorb lag-1 autocorrelation, and the p-value is multiplied by the
// number of positions the change-point search could have picked.
func levelShiftTest(values []float64, index int) (float64, float64) {
	if index < 2 || index > len(values)-2 {
		return 1, 0
	}
	before, after := values[:index], values[index:]
	left, right := meanOf(before), meanOf(after)
	effect := right - left
	if !learning.PassesEffectSize(before, after, learning.DefaultEffectD, learning.DefaultCliff) {
		return 1, effect
	}
	cross, total := 0.0, 0.0
	for _, segment := range []struct {
		values []float64
		mean   float64
	}{{before, left}, {after, right}} {
		for i, v := range segment.values {
			total += (v - segment.mean) * (v - segment.mean)
			if i > 0 {
				cross += (v - segment.mean) * (segment.values[i-1] - segment.mean)
			}
		}
	}
	block := 1
	if total > 0 {
		r := math.Min(math.Max(cross/total, 0), 0.95)
		block = int(math.Ceil((1+r)/(1-r) - 1e-9))
	}
	p := learning.WelchTTest(blockMeans(before, block), blockMeans(after, block))
	// Zero means "not computed" to the callers, so an exact separation keeps a
	// tiny positive value.
	return math.Min(1, math.Max(p*float64(len(values)-1), 1e-300)), effect
}

func meanOf(values []float64) float64 {
	sum := 0.0
	for _, v := range values {
		sum += v
	}
	return sum / float64(len(values))
}

func blockMeans(values []float64, size int) []float64 {
	out := make([]float64, 0, len(values)/size)
	for i := 0; i+size <= len(values); i += size {
		out = append(out, meanOf(values[i:i+size]))
	}
	return out
}

func seriesStampAt(records []map[string]any, measure string, index int) string {
	for _, rec := range records {
		if _, ok := measureValue(rec, measure); !ok {
			continue
		}
		if index == 0 {
			return stampOf(rec, []string{"ts", "timestamp"})
		}
		index--
	}
	return ""
}

// forecastSeriesSlice names the one series that carries the measure. Rows from
// other tables do not contribute values, so they cannot name the series.
func forecastSeriesSlice(records []map[string]any, keys []string, measure string) map[string]any {
	candidates := append([]string{"series_id"}, keys...)
	for _, key := range candidates {
		seen := map[string]bool{}
		var only string
		for _, rec := range records {
			if _, ok := measureValue(rec, measure); !ok {
				continue
			}
			val := strings.TrimSpace(asString(rec[key]))
			if val == "" {
				continue
			}
			if !seen[val] {
				seen[val] = true
				only = val
			}
			if len(seen) > 1 {
				break
			}
		}
		if len(seen) == 1 {
			return map[string]any{key: only}
		}
	}
	return nil
}

func seriesFromRecords(records []map[string]any, measure string) []float64 {
	out := make([]float64, 0, len(records))
	for _, rec := range records {
		if v, ok := measureValue(rec, measure); ok {
			out = append(out, v)
		}
	}
	return out
}

// measureValue returns the measure a row carries. A null, missing, or
// non-numeric cell is not an observation, and it is never a zero.
func measureValue(rec map[string]any, measure string) (float64, bool) {
	raw := rec[measure]
	if measure == "" || raw == nil {
		return 0, false
	}
	v, err := strconv.ParseFloat(asString(raw), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return v, true
}

func splitTelemetry(records []map[string]any) (logs, metrics, traces []map[string]any) {
	for _, rec := range records {
		switch strings.ToLower(asString(rec["table"])) {
		case "logs", "log":
			logs = append(logs, rec)
		case "metrics", "metric", "series":
			metrics = append(metrics, rec)
		case "traces", "trace":
			traces = append(traces, rec)
		}
	}
	return logs, metrics, traces
}

func findingsFromToolResult(tool string, raw any, plan DiscoveryQueryPlan) []detectedPattern {
	payload := raw
	if typed, ok := raw.(discoveryResult); ok {
		payload = typed
	}
	encoded, err := json.Marshal(raw)
	if err == nil {
		var decoded any
		if json.Unmarshal(encoded, &decoded) == nil {
			payload = decoded
		}
	}
	rows := extractToolRows(payload)
	out := make([]detectedPattern, 0, len(rows))
	for _, row := range rows {
		slice := sliceFromToolRow(row, plan.SliceKeys)
		if !sliceHasValues(slice) {
			continue
		}
		effect := asFloatVal(row["effect"])
		if effect == 0 {
			effect = asFloatVal(row["effect_size"])
		}
		p := asFloatVal(row["p_value"])
		if p == 0 {
			p = asFloatVal(row["p_adjusted"])
		}
		support := int(asFloatVal(row["support"]))
		if support == 0 {
			support = int(asFloatVal(row["n"]))
		}
		mech := asString(row["mechanism"])
		if mech == "" {
			mech = first(plan.Mechanism, "slice_difference")
		}
		if sig, ok := row["significant"].(bool); ok && !sig && p > learning.DefaultAlpha {
			continue
		}
		if p > 0 && p > learning.DefaultAlpha && abs(effect) == 0 {
			continue
		}
		out = append(out, detectedPattern{
			Mechanism: mech, Slice: slice, Support: support, PValue: p, Effect: effect,
			QueryKind: "tool", Query: tool, Measure: plan.Measure, SliceKeys: append([]string{}, plan.SliceKeys...),
			Path: discoveryPathToolScan,
		})
	}
	_ = tool
	return out
}

type discoveryResult interface{}

func extractToolRows(raw any) []map[string]any {
	switch typed := raw.(type) {
	case []map[string]any:
		return typed
	case []any:
		out := []map[string]any{}
		for _, item := range typed {
			if row, ok := item.(map[string]any); ok {
				out = append(out, row)
			}
		}
		return out
	case map[string]any:
		for _, key := range []string{"slices", "candidates", "findings", "result"} {
			if nested, ok := typed[key]; ok {
				if rows := extractToolRows(nested); len(rows) > 0 {
					return rows
				}
			}
		}
		if _, ok := typed["slice"]; ok {
			return []map[string]any{typed}
		}
	}
	return nil
}

func sliceFromToolRow(row map[string]any, keys []string) map[string]any {
	slice := map[string]any{}
	switch typed := row["slice"].(type) {
	case map[string]any:
		if dims, ok := typed["dimensions"].(map[string]any); ok {
			for k, v := range dims {
				slice[k] = v
			}
		} else {
			for k, v := range typed {
				if k == "label" || k == "dimensions" {
					continue
				}
				slice[k] = v
			}
		}
	}
	if len(slice) == 0 {
		for _, key := range keys {
			if v, ok := row[key]; ok {
				slice[key] = v
			}
		}
	}
	return slice
}

func filterDiscoveryFindings(found []detectedPattern, records []map[string]any, plan DiscoveryQueryPlan) []detectedPattern {
	scored := scoreDiscoveryFindings(found, records, plan)
	kept := make([]detectedPattern, 0, len(scored))
	seen := map[string]bool{}
	for _, hit := range scored {
		if !sliceHasValues(hit.Slice) {
			continue
		}
		key := hit.Mechanism + "|" + fmt.Sprint(hit.Slice)
		if seen[key] {
			continue
		}
		seen[key] = true
		kept = append(kept, hit)
	}
	return capDiscoveryFindings(kept)
}

func capDiscoveryFindings(found []detectedPattern) []detectedPattern {
	sort.SliceStable(found, func(i, j int) bool {
		si, sj := len(found[i].Slice), len(found[j].Slice)
		if si != sj {
			return si > sj
		}
		if abs(found[i].Effect) == abs(found[j].Effect) {
			return found[i].Mechanism < found[j].Mechanism
		}
		return abs(found[i].Effect) > abs(found[j].Effect)
	})
	perMech := map[string]int{}
	out := make([]detectedPattern, 0, len(found))
	for _, hit := range found {
		limit := discoveryFindingCap
		if len(hit.Slice) <= 1 {
			limit = discoveryGenericCap
		}
		if perMech[hit.Mechanism] >= limit {
			continue
		}
		perMech[hit.Mechanism]++
		out = append(out, hit)
	}
	return out
}

// verifyDiscoveryFindings keeps a finding only when Benjamini-Yekutieli and
// e-BH both reject it and the slice clears the effect-size floor. An empty
// result is a valid answer: nothing survived.
func verifyDiscoveryFindings(found []detectedPattern, records []map[string]any, plan DiscoveryQueryPlan) []detectedPattern {
	if len(found) == 0 {
		return found
	}
	found = scoreDiscoveryFindings(found, records, plan)
	raw := make([]float64, len(found))
	for i, hit := range found {
		raw[i] = learning.ClampPValue(hit.PValue)
	}
	adjusted := learning.AdjustPValues(raw, "benjamini_yekutieli")
	ebh := learning.EBHFromP(raw, learning.DefaultAlpha)
	out := make([]detectedPattern, 0, len(found))
	for i, hit := range found {
		if adjusted[i] > learning.DefaultAlpha || !ebh[i] {
			continue
		}
		if !discoveryEffectPasses(hit, records, first(hit.Measure, plan.Measure)) {
			continue
		}
		out = append(out, hit)
	}
	return capDiscoveryFindings(out)
}

// discoveryEffectPasses applies the effect-size floor to the slice against the
// rest. A level shift is a claim about time that levelShiftTest already gated,
// and a slice with no comparison rows has no contrast to measure.
func discoveryEffectPasses(hit detectedPattern, records []map[string]any, measure string) bool {
	if hit.LevelShift {
		return true
	}
	in, rest := splitMeasure(hit, records, measure)
	if len(in) < 2 || len(rest) < 2 {
		return true
	}
	return learning.PassesEffectSize(in, rest, learning.DefaultEffectD, learning.DefaultCliff)
}

func splitMeasure(hit detectedPattern, records []map[string]any, measure string) ([]float64, []float64) {
	in, rest := []float64{}, []float64{}
	for _, rec := range records {
		val, ok := measureValue(rec, measure)
		if !ok {
			continue
		}
		if sliceMatches(hit.Slice, rec) {
			in = append(in, val)
		} else {
			rest = append(rest, val)
		}
	}
	return in, rest
}

func (f *Factory) criticDiscoveryFindings(ctx context.Context, d model.Domain, req InvestigationRequest, found []detectedPattern, scanNotes []map[string]any) []detectedPattern {
	allowed := map[string]bool{}
	for _, mech := range d.PatternVocab.Mechanisms {
		allowed[mech] = true
	}
	for _, det := range d.PatternVocab.Detectors {
		if det.Mechanism != "" {
			allowed[det.Mechanism] = true
		}
	}
	kept := make([]detectedPattern, 0, len(found))
	for _, hit := range found {
		if !sliceHasValues(hit.Slice) {
			continue
		}
		if len(allowed) > 0 && hit.Mechanism != "" && !allowed[hit.Mechanism] && hit.Mechanism != "slice_difference" {
			continue
		}
		kept = append(kept, hit)
	}
	provider := f.Provider
	if provider == nil {
		provider = f.workerProvider()
	}
	if provider == nil || provider.Name() == "offline" || provider.Name() == "scripted-discovery" || provider.Name() == "retry-discovery" {
		return kept
	}
	resp, err := provider.Complete(ctx, providers.Request{
		Purpose:      discoveryCriticPurpose,
		Instructions: "Block unsupported mechanism claims. Return JSON {\"blocked\": [\"mechanism|slice\", ...]} for claims that lack a slice, a statistic, or scan support.",
		Snapshot:     map[string]any{"question": req.Question, "findings": patternsToCritic(kept), "scan": scanNotes, "mechanisms": d.PatternVocab.Mechanisms},
	})
	if err != nil || resp.Parsed == nil {
		return kept
	}
	blocked := map[string]bool{}
	for _, item := range stringSlice(resp.Parsed["blocked"]) {
		blocked[item] = true
	}
	if len(blocked) == 0 {
		return kept
	}
	out := make([]detectedPattern, 0, len(kept))
	for _, hit := range kept {
		key := hit.Mechanism + "|" + fmt.Sprint(hit.Slice)
		if blocked[key] || blocked[hit.Mechanism] {
			continue
		}
		out = append(out, hit)
	}
	return out
}

func patternsToCritic(found []detectedPattern) []map[string]any {
	out := make([]map[string]any, 0, len(found))
	for _, hit := range found {
		out = append(out, map[string]any{"mechanism": hit.Mechanism, "slice": hit.Slice, "p_value": hit.PValue, "effect": hit.Effect, "support": hit.Support, "path": hit.Path})
	}
	return out
}

func sliceHasValues(slice map[string]any) bool {
	if len(slice) == 0 {
		return false
	}
	for _, v := range slice {
		if strings.TrimSpace(asString(v)) == "" {
			return false
		}
	}
	return true
}

func hasSliceFindings(found []detectedPattern) bool {
	for _, hit := range found {
		if sliceHasValues(hit.Slice) {
			return true
		}
	}
	return false
}

func planHasQuery(plan DiscoveryQueryPlan) bool {
	return strings.TrimSpace(plan.Starlark) != "" || strings.TrimSpace(plan.SQL) != ""
}

func findingsFromModelResponse(resp providers.Response, plan DiscoveryQueryPlan) []detectedPattern {
	src := unwrapDiscoveryPlan(resp.Parsed)
	if src == nil && strings.TrimSpace(resp.Text) != "" {
		_ = json.Unmarshal([]byte(resp.Text), &src)
		src = unwrapDiscoveryPlan(src)
	}
	if src == nil {
		return nil
	}
	if nested, ok := src["findings"]; ok {
		return parseDiscoveryFindings(nested, plan)
	}
	return nil
}

func emptyPlanReason(resp providers.Response) string {
	if truncatedAnswer(resp) {
		return "truncated"
	}
	if strings.TrimSpace(resp.Text) == "" && resp.Parsed == nil {
		return "empty_response"
	}
	if resp.Parsed == nil {
		return "unparseable"
	}
	if _, ok := resp.Parsed["answer"]; ok && !planHasQuery(parseDiscoveryPlan(resp, DiscoveryQueryPlan{})) {
		return "nested_plan"
	}
	return "no_plan_fields"
}

func ledgerFromPattern(hit detectedPattern, status string, round int) discoveryLedgerEntry {
	return discoveryLedgerEntry{Hypothesis: hit.Mechanism + " " + fmt.Sprint(hit.Slice), Slice: hit.Slice, Mechanism: hit.Mechanism, Status: status, PValue: hit.PValue, Effect: hit.Effect, Support: hit.Support, Path: hit.Path, Round: round}
}

func ledgerMaps(ledger []discoveryLedgerEntry) []map[string]any {
	out := make([]map[string]any, 0, len(ledger))
	for _, row := range ledger {
		out = append(out, map[string]any{"hypothesis": row.Hypothesis, "slice": row.Slice, "mechanism": row.Mechanism, "status": row.Status, "p_value": row.PValue, "effect": row.Effect, "support": row.Support, "path": row.Path, "round": row.Round})
	}
	return out
}

func stampFindingPath(found []detectedPattern, path string) {
	for i := range found {
		if found[i].Path == "" {
			found[i].Path = path
		}
	}
}

func toolNames(tools []providers.ToolDef) []string {
	out := make([]string, 0, len(tools))
	for _, tool := range tools {
		out = append(out, tool.Function.Name)
	}
	return out
}

func summarizeToolResult(raw any) any {
	encoded, err := json.Marshal(raw)
	if err != nil {
		return fmt.Sprint(raw)
	}
	if len(encoded) > 4000 {
		return string(encoded[:4000])
	}
	var decoded any
	if json.Unmarshal(encoded, &decoded) == nil {
		return decoded
	}
	return string(encoded)
}
