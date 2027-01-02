package engine

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/causal"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/rca"
	"github.com/idristarwala/agent-factory/internal/source"
	"github.com/idristarwala/agent-factory/internal/timeseries"
	"github.com/idristarwala/agent-factory/internal/worklimit"
)

const (
	toolDecomposeSeries   = "decompose_series"
	toolScoreAnomalies    = "score_anomalies"
	toolSliceDrilldown    = "slice_drilldown"
	toolCorrelateLogs     = "correlate_logs_traces"
	toolDetectChangepoint = "detect_changepoints"
	toolScoreSubsequence  = "score_subsequences"
	toolLocalizeRCA       = "localize_multidim_rca"
	toolDiscoverCausal    = "discover_causal_graph"
	toolEstimateCausal    = "estimate_causal_effect"
	patternDefaultPeriod  = 24
	patternZThreshold     = 3.5
	patternSliceAlpha     = 0.05
)

var forbiddenPatternKeys = map[string]bool{
	"mechanism": true, "planted": true, "ground_truth": true, "gold_label": true,
	"injection": true, "failure_mode": true, "root_cause_label": true, "is_anomaly_label": true,
	"label": true, "labels": true,
}

func (f *Factory) patternBuiltinTools() []registeredTool {
	return []registeredTool{
		builtinTool(toolDecomposeSeries, "Decompose a numeric series into trend, seasonal, and residual components with detected period and strength.", map[string]any{
			"type": "object",
			"properties": map[string]any{
				"values": map[string]any{"type": "array"},
				"period": map[string]any{"type": "integer"},
			},
			"required": []any{"values"},
		}),
		builtinTool(toolScoreAnomalies, "Score the full series on MSTL residuals with rolling residual MAD. Reports VUS-ready point scores and PELT/BOCPD change points.", map[string]any{
			"type": "object",
			"properties": map[string]any{
				"values":    map[string]any{"type": "array"},
				"period":    map[string]any{"type": "integer"},
				"periods":   map[string]any{"type": "array"},
				"threshold": map[string]any{"type": "number"},
			},
			"required": []any{"values"},
		}),
		builtinTool(toolDetectChangepoint, "Detect multiple change points with PELT offline and BOCPD online. Shared with forecasting regime tools.", map[string]any{
			"type": "object",
			"properties": map[string]any{
				"values":  map[string]any{"type": "array"},
				"method":  map[string]any{"type": "string"},
				"penalty": map[string]any{"type": "number"},
			},
			"required": []any{"values"},
		}),
		builtinTool(toolScoreSubsequence, "Score subsequence anomalies with Matrix Profile discords and Sub-PCA reconstruction error.", map[string]any{
			"type": "object",
			"properties": map[string]any{
				"values": map[string]any{"type": "array"},
				"window": map[string]any{"type": "integer"},
			},
			"required": []any{"values"},
		}),
		builtinTool(toolSliceDrilldown, "Group records by dimension columns and return ranked slices with rates, effect sizes, and Benjamini-Hochberg significance versus the rest.", map[string]any{
			"type": "object",
			"properties": map[string]any{
				"records":  map[string]any{"type": "array"},
				"group_by": map[string]any{"type": "array"},
				"outcome":  map[string]any{"type": "string"},
				"positive": map[string]any{"type": "string"},
			},
			"required": []any{"records", "group_by", "outcome"},
		}),
		builtinTool(toolLocalizeRCA, "Localize additive or ratio KPI shifts to minimal multi-dimensional root causes with explanatory power, surprise, and contribution share.", map[string]any{
			"type": "object",
			"properties": map[string]any{
				"records":     map[string]any{"type": "array"},
				"dimensions":  map[string]any{"type": "array"},
				"kpi":         map[string]any{"type": "string"},
				"numerator":   map[string]any{"type": "string"},
				"denominator": map[string]any{"type": "string"},
			},
			"required": []any{"records", "dimensions"},
		}),
		builtinTool(toolDiscoverCausal, "Discover a lagged causal graph with partial correlations, returning directed edges, lags, and p-values adjusted for every pair tested.", map[string]any{
			"type": "object",
			"properties": map[string]any{
				"series":  map[string]any{"type": "object"},
				"records": map[string]any{"type": "array"},
				"columns": map[string]any{"type": "array"},
				"max_lag": map[string]any{"type": "integer"},
				"alpha":   map[string]any{"type": "number"},
				"target":  map[string]any{"type": "string"},
			},
		}),
		builtinTool(toolEstimateCausal, "Estimate a causal effect and run placebo, random-common-cause, and data-subset refutations.", map[string]any{
			"type": "object",
			"properties": map[string]any{
				"series":    map[string]any{"type": "object"},
				"records":   map[string]any{"type": "array"},
				"treatment": map[string]any{"type": "string"},
				"outcome":   map[string]any{"type": "string"},
				"controls":  map[string]any{"type": "array"},
				"lag":       map[string]any{"type": "integer"},
			},
			"required": []any{"treatment", "outcome"},
		}),
		builtinTool(toolCorrelateLogs, "Align logs, metrics, and traces by time window and entity, applying explicit time-zone offsets.", map[string]any{
			"type": "object",
			"properties": map[string]any{
				"logs":               map[string]any{"type": "array"},
				"metrics":            map[string]any{"type": "array"},
				"traces":             map[string]any{"type": "array"},
				"window_seconds":     map[string]any{"type": "integer"},
				"log_offset_hours":   map[string]any{"type": "number"},
				"trace_offset_hours": map[string]any{"type": "number"},
				"entity_field":       map[string]any{"type": "string"},
			},
		}),
	}
}

func (f *Factory) handlePatternTool(name string, args map[string]any) (any, bool, error) {
	switch name {
	case toolDecomposeSeries:
		got, err := decomposeSeries(args)
		return got, true, err
	case toolScoreAnomalies:
		got, err := scoreAnomalies(args)
		return got, true, err
	case toolDetectChangepoint:
		got, err := detectChangepointsTool(args)
		return got, true, err
	case toolScoreSubsequence:
		got, err := scoreSubsequencesTool(args)
		return got, true, err
	case toolSliceDrilldown:
		got, err := sliceDrilldown(args)
		return got, true, err
	case toolLocalizeRCA:
		got, err := localizeMultidimRCA(args)
		return got, true, err
	case toolDiscoverCausal:
		got, err := discoverCausalGraph(args)
		return got, true, err
	case toolEstimateCausal:
		got, err := estimateCausalEffect(args)
		return got, true, err
	case toolCorrelateLogs:
		got, err := correlateLogsTraces(args)
		return got, true, err
	default:
		return nil, false, nil
	}
}

func patternMCPTools() []map[string]any {
	out := make([]map[string]any, 0, 4)
	for _, tool := range (&Factory{}).patternBuiltinTools() {
		out = append(out, map[string]any{
			"name": tool.Name, "description": tool.Description, "inputSchema": tool.InputSchema,
		})
	}
	return out
}

func (f *Factory) callPatternMCP(name string, args map[string]any) (any, error) {
	got, handled, err := f.handlePatternTool(name, args)
	if !handled {
		return nil, fmt.Errorf("unknown tool %s", name)
	}
	if err != nil {
		return nil, err
	}
	body, _ := json.Marshal(got)
	return map[string]any{"content": []map[string]any{{"type": "text", "text": string(body)}}}, nil
}

func decomposeSeries(args map[string]any) (map[string]any, error) {
	values, err := floatSeries(args["values"])
	if err != nil {
		return nil, err
	}
	if len(values) == 0 {
		return map[string]any{"trend": []float64{}, "seasonal": []float64{}, "residual": []float64{}, "period": 0, "strength": 0.0, "n": 0}, nil
	}
	period := intArg(args["period"], patternDefaultPeriod)
	if period < 2 {
		period = 2
	}
	if period > len(values) {
		period = max(2, len(values)/2)
	}
	trend := movingAverage(values, period)
	detrended := make([]float64, len(values))
	for i := range values {
		detrended[i] = values[i] - trend[i]
	}
	seasonal := seasonalMeans(detrended, period)
	residual := make([]float64, len(values))
	for i := range values {
		residual[i] = round6(values[i] - trend[i] - seasonal[i])
		trend[i] = round6(trend[i])
		seasonal[i] = round6(seasonal[i])
	}
	strength := seasonalStrength(detrended, residual)
	return map[string]any{
		"trend": trend, "seasonal": seasonal, "residual": residual,
		"period": period, "strength": round6(strength), "n": len(values),
	}, nil
}

func scoreAnomalies(args map[string]any) (map[string]any, error) {
	values, err := floatSeries(args["values"])
	if err != nil {
		return nil, err
	}
	threshold := floatArg(args["threshold"], patternZThreshold)
	periods := intSlice(args["periods"])
	if len(periods) == 0 {
		period := intArg(args["period"], 0)
		if period >= 2 {
			periods = []int{period}
		}
	}
	if err := checkPatternWork(toolScoreAnomalies, worklimit.ChangepointOps(len(values))); err != nil {
		return nil, err
	}
	return timeseries.ScoreAnomalies(values, periods, threshold).ScoreMap(), nil
}

func detectChangepointsTool(args map[string]any) (map[string]any, error) {
	values, err := floatSeries(args["values"])
	if err != nil {
		return nil, err
	}
	method := strings.TrimSpace(fmt.Sprint(args["method"]))
	if method == "" || method == "<nil>" {
		method = "both"
	}
	if err := checkPatternWork(toolDetectChangepoint, worklimit.ChangepointOps(len(values))); err != nil {
		return nil, err
	}
	cps := timeseries.DetectChangepoints(values, method, floatArg(args["penalty"], 0))
	rows := make([]map[string]any, 0, len(cps))
	for _, cp := range cps {
		rows = append(rows, map[string]any{"index": cp.Index, "score": cp.Score, "kind": cp.Kind, "method": cp.Method})
	}
	return map[string]any{"change_points": rows, "method": method, "n": len(values)}, nil
}

func scoreSubsequencesTool(args map[string]any) (map[string]any, error) {
	values, err := floatSeries(args["values"])
	if err != nil {
		return nil, err
	}
	window := intArg(args["window"], 0)
	if err := checkPatternWork(toolScoreSubsequence, worklimit.SubsequenceOps(len(values), window)); err != nil {
		return nil, err
	}
	got := timeseries.ScoreSubsequences(values, window)
	return map[string]any{
		"window": got.Window, "matrix_profile": got.MatrixProfile, "sub_pca": got.SubPCA,
		"scores": got.Scores, "discords": got.Discords, "method": got.Method, "n": got.N,
	}, nil
}

func localizeMultidimRCA(args map[string]any) (map[string]any, error) {
	rows, err := boundedToolRecords(toolLocalizeRCA, args)
	if err != nil {
		return nil, err
	}
	records := rcaRecords(rows)
	got, err := rca.Localize(records, rca.Options{
		Dimensions:  stringSlice(args["dimensions"]),
		KPI:         cleanArg(args["kpi"]),
		Numerator:   cleanArg(args["numerator"]),
		Denominator: cleanArg(args["denominator"]),
		Baseline:    cleanArg(args["baseline"]),
		Actual:      cleanArg(args["actual"]),
	})
	if err != nil {
		return nil, err
	}
	return got.ResultMap(), nil
}

func discoverCausalGraph(args map[string]any) (map[string]any, error) {
	series, err := seriesMap(args)
	if err != nil {
		return nil, err
	}
	got, err := causal.DiscoverGraph(series, intArg(args["max_lag"], causal.DefaultMaxLag), floatArg(args["alpha"], causal.DefaultAlpha))
	if err != nil {
		return nil, err
	}
	out := got.GraphMap()
	target := strings.TrimSpace(fmt.Sprint(args["target"]))
	if target != "" && target != "<nil>" {
		out["ranked_causes"] = causal.RankRootCauses(series, got, target)
		out["correlation_baseline"] = causal.CorrelationBaseline(series, target)
	}
	return out, nil
}

func estimateCausalEffect(args map[string]any) (map[string]any, error) {
	series, err := seriesMap(args)
	if err != nil {
		return nil, err
	}
	treatment := strings.TrimSpace(fmt.Sprint(args["treatment"]))
	outcome := strings.TrimSpace(fmt.Sprint(args["outcome"]))
	lag := intArg(args["lag"], -1)
	got, err := causal.EstimateEffectLag(series, treatment, outcome, stringSlice(args["controls"]), lag)
	if err != nil {
		return nil, err
	}
	return got.EffectMap(), nil
}

func sliceDrilldown(args map[string]any) (map[string]any, error) {
	lim, err := worklimit.Load()
	if err != nil {
		return nil, err
	}
	records, err := boundedToolRecords(toolSliceDrilldown, args)
	if err != nil {
		return nil, err
	}
	groupBy := stringSlice(args["group_by"])
	outcome := strings.TrimSpace(fmt.Sprint(args["outcome"]))
	positive := strings.TrimSpace(fmt.Sprint(args["positive"]))
	if outcome == "" || outcome == "<nil>" {
		return nil, fmt.Errorf("outcome is required")
	}
	if positive == "<nil>" {
		positive = ""
	}
	if len(groupBy) == 0 {
		return nil, fmt.Errorf("group_by is required")
	}
	clean := make([]map[string]any, 0, len(records))
	for _, rec := range records {
		clean = append(clean, stripForbidden(rec))
	}
	type bucket struct {
		key   string
		slice map[string]string
		n     int
		hits  int
	}
	groups := map[string]*bucket{}
	totalHits := 0
	for _, rec := range clean {
		parts := make([]string, 0, len(groupBy))
		slice := map[string]string{}
		missing := false
		for _, key := range groupBy {
			val := strings.TrimSpace(fmt.Sprint(rec[key]))
			if val == "" || val == "<nil>" {
				missing = true
				break
			}
			slice[key] = val
			parts = append(parts, key+"="+val)
		}
		if missing {
			continue
		}
		id := strings.Join(parts, "|")
		b := groups[id]
		if b == nil {
			b = &bucket{key: id, slice: slice}
			groups[id] = b
		}
		b.n++
		if isPositive(rec[outcome], positive) {
			b.hits++
			totalHits++
		}
	}
	keys := make([]string, 0, len(groups))
	for key := range groups {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	rawP := make([]float64, 0, len(keys))
	rows := make([]map[string]any, 0, len(keys))
	n := 0
	for _, b := range groups {
		n += b.n
	}
	for _, key := range keys {
		b := groups[key]
		restN := n - b.n
		restHits := totalHits - b.hits
		rate := 0.0
		if b.n > 0 {
			rate = float64(b.hits) / float64(b.n)
		}
		restRate := 0.0
		if restN > 0 {
			restRate = float64(restHits) / float64(restN)
		}
		p := learning.RateDifferencePValue(b.hits, b.n, restHits, restN)
		rawP = append(rawP, p)
		rows = append(rows, map[string]any{
			"slice": b.slice, "n": b.n, "hits": b.hits, "rate": round6(rate),
			"rest_rate": round6(restRate), "effect_size": round6(rate - restRate),
			"p_value": round6(p),
		})
	}
	adj := learning.AdjustPValues(rawP, "benjamini_hochberg")
	ranked := make([]map[string]any, len(rows))
	for i, row := range rows {
		row["p_adjusted"] = round6(adj[i])
		row["significant"] = adj[i] <= patternSliceAlpha && math.Abs(row["effect_size"].(float64)) > 0
		ranked[i] = row
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		ei := math.Abs(ranked[i]["effect_size"].(float64))
		ej := math.Abs(ranked[j]["effect_size"].(float64))
		if ei == ej {
			return fmt.Sprint(ranked[i]["slice"]) < fmt.Sprint(ranked[j]["slice"])
		}
		return ei > ej
	})
	sig, total := 0, len(ranked)
	for _, row := range ranked {
		if row["significant"] == true {
			sig++
		}
	}
	out := map[string]any{"slices": ranked, "n": n, "significant": sig, "alpha": patternSliceAlpha, "total_slices": total}
	if total > lim.OutputRows {
		out["slices"], out["truncated"] = ranked[:lim.OutputRows], true
	}
	return out, nil
}

func correlateLogsTraces(args map[string]any) (map[string]any, error) {
	logs := rowsFromValue(args["logs"])
	metrics := rowsFromValue(args["metrics"])
	traces := rowsFromValue(args["traces"])
	lim, err := worklimit.Load()
	if err != nil {
		return nil, err
	}
	if err := lim.CheckRecords(toolCorrelateLogs, len(logs)+len(metrics)+len(traces)); err != nil {
		return nil, err
	}
	window := intArg(args["window_seconds"], 300)
	if window <= 0 {
		window = 300
	}
	logOff := floatArg(args["log_offset_hours"], 0)
	traceOff := floatArg(args["trace_offset_hours"], 0)
	entityField := strings.TrimSpace(fmt.Sprint(args["entity_field"]))
	if entityField == "" || entityField == "<nil>" {
		entityField = "service_node"
	}
	type event struct {
		ts     time.Time
		entity string
		kind   string
	}
	parse := func(rows []map[string]any, kind string, offsetHours float64) []event {
		out := make([]event, 0, len(rows))
		for _, row := range rows {
			row = stripForbidden(row)
			stamp := firstStamp(row)
			if stamp.IsZero() {
				continue
			}
			stamp = stamp.Add(time.Duration(offsetHours * float64(time.Hour)))
			entity := strings.TrimSpace(fmt.Sprint(row[entityField]))
			if entity == "<nil>" {
				entity = ""
			}
			out = append(out, event{ts: stamp.UTC(), entity: entity, kind: kind})
		}
		sort.Slice(out, func(i, j int) bool {
			if out[i].ts.Equal(out[j].ts) {
				return out[i].entity < out[j].entity
			}
			return out[i].ts.Before(out[j].ts)
		})
		return out
	}
	all := append(append(parse(logs, "log", logOff), parse(metrics, "metric", 0)...), parse(traces, "trace", traceOff)...)
	sort.Slice(all, func(i, j int) bool {
		if all[i].ts.Equal(all[j].ts) {
			if all[i].entity == all[j].entity {
				return all[i].kind < all[j].kind
			}
			return all[i].entity < all[j].entity
		}
		return all[i].ts.Before(all[j].ts)
	})
	bursts := make([]map[string]any, 0)
	truncated, work := false, 0
	for i := 0; i < len(all); i++ {
		counts := map[string]int{}
		entities := map[string]int{}
		end := all[i].ts.Add(time.Duration(window) * time.Second)
		j := i
		for j < len(all) && !all[j].ts.After(end) {
			counts[all[j].kind]++
			if all[j].entity != "" {
				entities[all[j].entity]++
			}
			j++
		}
		// Each event costs a few map updates.
		work += (j - i) * 64
		if err := lim.CheckOperations(toolCorrelateLogs, work); err != nil {
			return nil, err
		}
		if counts["log"]+counts["metric"]+counts["trace"] < 3 {
			continue
		}
		if counts["log"] == 0 || (counts["metric"]+counts["trace"] == 0) {
			continue
		}
		if len(bursts) == lim.OutputRows {
			truncated = true
			break
		}
		top := ""
		topN := 0
		names := make([]string, 0, len(entities))
		for name := range entities {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			if entities[name] > topN {
				topN = entities[name]
				top = name
			}
		}
		bursts = append(bursts, map[string]any{
			"start": all[i].ts.Format(time.RFC3339), "end": end.UTC().Format(time.RFC3339),
			"logs": counts["log"], "metrics": counts["metric"], "traces": counts["trace"],
			"candidate_upstream": top, "entity_field": entityField,
			"log_offset_hours": logOff, "trace_offset_hours": traceOff,
		})
		i = j - 1
	}
	out := map[string]any{"bursts": bursts, "window_seconds": window, "aligned": true}
	if truncated {
		out["truncated"] = true
	}
	return out, nil
}

func checkPatternWork(tool string, ops int) error {
	lim, err := worklimit.Load()
	if err != nil {
		return err
	}
	return lim.CheckOperations(tool, ops)
}

// boundedToolRecords counts the rows before it copies and types them.
func boundedToolRecords(tool string, args map[string]any) ([]map[string]any, error) {
	lim, err := worklimit.Load()
	if err != nil {
		return nil, err
	}
	n := len(rowsFromValue(args["records"]))
	if tables, ok := args["tables"].(map[string]any); ok {
		for _, rows := range tables {
			n += len(rowsFromValue(rows))
		}
	}
	if err := lim.CheckRecords(tool, n); err != nil {
		return nil, err
	}
	return typedToolRecords(args), nil
}

func floatSeries(raw any) ([]float64, error) {
	if raw == nil {
		return nil, fmt.Errorf("values are required")
	}
	lim, err := worklimit.Load()
	if err != nil {
		return nil, err
	}
	switch v := raw.(type) {
	case []float64:
		if err := lim.CheckPoints(len(v)); err != nil {
			return nil, err
		}
		for _, item := range v {
			if _, err := finiteFloat(item); err != nil {
				return nil, err
			}
		}
		return append([]float64{}, v...), nil
	case []any:
		if err := lim.CheckPoints(len(v)); err != nil {
			return nil, err
		}
		out := make([]float64, 0, len(v))
		for _, item := range v {
			f, err := finiteFloat(item)
			if err != nil {
				return nil, err
			}
			out = append(out, f)
		}
		return out, nil
	default:
		return nil, fmt.Errorf("values must be an array")
	}
}

func toFloat(v any) (float64, error) {
	switch n := v.(type) {
	case float64:
		return n, nil
	case float32:
		return float64(n), nil
	case int:
		return float64(n), nil
	case int64:
		return float64(n), nil
	case json.Number:
		return n.Float64()
	case string:
		return strconv.ParseFloat(n, 64)
	default:
		return 0, fmt.Errorf("non-numeric value")
	}
}

// finiteFloat refuses missing, non-numeric, NaN, and infinite values. None of
// them is a measurement, so none of them may become a number.
func finiteFloat(v any) (float64, error) {
	f, err := toFloat(v)
	if err != nil {
		return 0, err
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, fmt.Errorf("NaN and infinite values are refused")
	}
	return f, nil
}

func movingAverage(values []float64, period int) []float64 {
	out := make([]float64, len(values))
	half := period / 2
	for i := range values {
		start := i - half
		end := i + half
		if start < 0 {
			start = 0
		}
		if end >= len(values) {
			end = len(values) - 1
		}
		sum := 0.0
		for j := start; j <= end; j++ {
			sum += values[j]
		}
		out[i] = sum / float64(end-start+1)
	}
	return out
}

func seasonalMeans(detrended []float64, period int) []float64 {
	means := make([]float64, period)
	counts := make([]int, period)
	for i, v := range detrended {
		means[i%period] += v
		counts[i%period]++
	}
	for i := range means {
		if counts[i] > 0 {
			means[i] /= float64(counts[i])
		}
	}
	out := make([]float64, len(detrended))
	for i := range detrended {
		out[i] = means[i%period]
	}
	return out
}

func seasonalStrength(detrended, residual []float64) float64 {
	var vr, vd float64
	for i := range residual {
		vr += residual[i] * residual[i]
		vd += detrended[i] * detrended[i]
	}
	if vd == 0 {
		return 0
	}
	s := 1 - vr/vd
	if s < 0 {
		return 0
	}
	return s
}

func stripForbidden(rec map[string]any) map[string]any {
	out := make(map[string]any, len(rec))
	for k, v := range rec {
		if forbiddenPatternKeys[strings.ToLower(k)] {
			continue
		}
		out[k] = v
	}
	return out
}

func isPositive(value any, positive string) bool {
	text := strings.TrimSpace(fmt.Sprint(value))
	if positive != "" {
		return text == positive
	}
	switch strings.ToLower(text) {
	case "1", "true", "yes", "late", "fail", "failed":
		return true
	}
	f, err := toFloat(value)
	return err == nil && f > 0
}

func firstStamp(row map[string]any) time.Time {
	for _, key := range []string{"ts", "timestamp", "time", "opened_at"} {
		if raw, ok := row[key]; ok {
			if ts, err := parseFlexibleTime(fmt.Sprint(raw)); err == nil {
				return ts
			}
		}
	}
	return time.Time{}
}

func parseFlexibleTime(raw string) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05Z", "2006-01-02 15:04:05", "2006-01-02T15:04:05"} {
		if ts, err := time.Parse(layout, raw); err == nil {
			return ts, nil
		}
	}
	return time.Time{}, fmt.Errorf("unparsed time")
}

func intArg(v any, fallback int) int {
	if v == nil {
		return fallback
	}
	switch n := v.(type) {
	case int:
		return n
	case float64:
		return int(n)
	case json.Number:
		i, _ := n.Int64()
		return int(i)
	case string:
		i, err := strconv.Atoi(n)
		if err == nil {
			return i
		}
	}
	return fallback
}

func floatArg(v any, fallback float64) float64 {
	if v == nil {
		return fallback
	}
	f, err := toFloat(v)
	if err != nil {
		return fallback
	}
	return f
}

func round6(v float64) float64 {
	return math.Round(v*1e6) / 1e6
}

func cleanArg(v any) string {
	text := strings.TrimSpace(fmt.Sprint(v))
	if text == "<nil>" {
		return ""
	}
	return text
}

func intSlice(raw any) []int {
	switch v := raw.(type) {
	case []int:
		return append([]int{}, v...)
	case []any:
		out := make([]int, 0, len(v))
		for _, item := range v {
			out = append(out, intArg(item, 0))
		}
		return out
	default:
		return nil
	}
}

func rcaRecords(raw any) []rca.Record {
	rows := rowsFromValue(raw)
	out := make([]rca.Record, 0, len(rows))
	for i, row := range rows {
		clean := stripForbidden(row)
		id := strings.TrimSpace(fmt.Sprint(clean["id"]))
		if id == "" || id == "<nil>" {
			id = fmt.Sprintf("r%d", i+1)
		}
		out = append(out, rca.Record{ID: id, Fields: clean})
	}
	return out
}

func seriesMap(args map[string]any) (map[string][]float64, error) {
	out := map[string][]float64{}
	if raw, ok := args["series"].(map[string]any); ok && len(raw) > 0 {
		clean := stripForbidden(raw)
		if err := checkSeriesCount(len(clean)); err != nil {
			return nil, err
		}
		for name, vals := range clean {
			series, err := floatSeries(vals)
			if err != nil {
				return nil, fmt.Errorf("series %s: %w", name, err)
			}
			out[name] = series
		}
		return out, nil
	}
	rows, err := boundedToolRecords("causal tools", args)
	if err != nil {
		return nil, err
	}
	var cols []string
	for _, col := range stringSlice(args["columns"]) {
		if _, ok := stripForbidden(map[string]any{col: true})[col]; ok {
			cols = append(cols, col)
		}
	}
	if len(rows) == 0 || len(cols) == 0 {
		return nil, fmt.Errorf("series or records+columns are required")
	}
	if err := checkSeriesCount(len(cols)); err != nil {
		return nil, err
	}
	for _, col := range cols {
		series := make([]float64, 0, len(rows))
		for i, row := range rows {
			f, err := finiteFloat(row[col])
			if err != nil {
				// Dropping the row would shift every lag after it.
				return nil, fmt.Errorf("record %d has no usable %s: %w", i+1, col, err)
			}
			series = append(series, f)
		}
		out[col] = series
	}
	return out, nil
}

func typedToolRecords(args map[string]any) []map[string]any {
	rows := rowsFromValue(args["records"])
	if tables, ok := args["tables"].(map[string]any); ok {
		for name, raw := range tables {
			for _, row := range rowsFromValue(raw) {
				copied := map[string]any{}
				for k, v := range row {
					copied[k] = v
				}
				if strings.TrimSpace(fmt.Sprint(copied["table"])) == "" || fmt.Sprint(copied["table"]) == "<nil>" {
					copied["table"] = name
				}
				rows = append(rows, copied)
			}
		}
	}
	catalog, err := source.InferCatalog(rows, nil)
	if err != nil {
		return rows
	}
	types := map[string]map[string]string{}
	for _, table := range catalog.Tables {
		colTypes := map[string]string{}
		for _, col := range table.Columns {
			colTypes[strings.ToLower(col.Name)] = col.Type
		}
		types[table.Name] = colTypes
	}
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		copied := map[string]any{}
		table := "records"
		if name := strings.TrimSpace(fmt.Sprint(row["table"])); name != "" && name != "<nil>" {
			table = name
		}
		colTypes := types[table]
		for key, value := range row {
			if typ := colTypes[strings.ToLower(key)]; typ != "" {
				if converted, ok := source.ConvertTypedValue(value, typ); ok {
					copied[key] = converted
					continue
				}
			}
			copied[key] = value
		}
		out = append(out, copied)
	}
	return out
}

func checkSeriesCount(n int) error {
	if n == 0 {
		return fmt.Errorf("no usable series were given")
	}
	if n > causal.MaxVars {
		return fmt.Errorf("causal tools refuse more than %d series", causal.MaxVars)
	}
	return nil
}
