package engine

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/learning"
)

const (
	toolDecomposeSeries  = "decompose_series"
	toolScoreAnomalies   = "score_anomalies"
	toolSliceDrilldown   = "slice_drilldown"
	toolCorrelateLogs    = "correlate_logs_traces"
	patternMaxPoints     = 4096
	patternMaxRecords    = 20000
	patternMaxOutputRows = 64
	patternDefaultPeriod = 24
	patternZThreshold    = 3.5
	patternSliceAlpha    = 0.05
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
		builtinTool(toolScoreAnomalies, "Score point, contextual, and collective anomalies with fixed robust-z, residual, and change-point thresholds.", map[string]any{
			"type": "object",
			"properties": map[string]any{
				"values":    map[string]any{"type": "array"},
				"period":    map[string]any{"type": "integer"},
				"threshold": map[string]any{"type": "number"},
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
	case toolSliceDrilldown:
		got, err := sliceDrilldown(args)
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
	period := intArg(args["period"], patternDefaultPeriod)
	decomp, err := decomposeSeries(map[string]any{"values": values, "period": period})
	if err != nil {
		return nil, err
	}
	residual := decomp["residual"].([]float64)
	med := median(values)
	mad := medianAbsDev(values, med)
	if mad == 0 {
		mad = 1
	}
	points := make([]map[string]any, 0)
	collective := make([]map[string]any, 0)
	runStart := -1
	for i, value := range values {
		z := math.Abs(value-med) / (1.4826 * mad)
		residZ := math.Abs(residual[i]) / (1.4826 * mad)
		score := math.Max(z, residZ)
		kind := ""
		if z >= threshold {
			kind = "point"
		} else if residZ >= threshold {
			kind = "contextual"
		}
		if kind != "" {
			points = append(points, map[string]any{"index": i, "score": round6(score), "kind": kind, "value": round6(value)})
			if runStart < 0 {
				runStart = i
			}
		} else if runStart >= 0 {
			if i-runStart >= 3 {
				collective = append(collective, map[string]any{"start": runStart, "end": i - 1, "kind": "collective"})
			}
			runStart = -1
		}
		if len(points) >= patternMaxOutputRows {
			break
		}
	}
	if runStart >= 0 && len(values)-runStart >= 3 {
		collective = append(collective, map[string]any{"start": runStart, "end": len(values) - 1, "kind": "collective"})
	}
	change := changePointIndex(values)
	return map[string]any{
		"threshold": threshold, "point": points, "collective": collective,
		"change_point": change, "n": len(values),
	}, nil
}

func sliceDrilldown(args map[string]any) (map[string]any, error) {
	records := rowsFromValue(args["records"])
	if len(records) > patternMaxRecords {
		return nil, fmt.Errorf("slice_drilldown refuses more than %d records", patternMaxRecords)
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
	for _, rec := range clean {
		n++
		_ = rec
	}
	n = 0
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
	if len(ranked) > patternMaxOutputRows {
		ranked = ranked[:patternMaxOutputRows]
	}
	sig := 0
	for _, row := range ranked {
		if row["significant"] == true {
			sig++
		}
	}
	return map[string]any{"slices": ranked, "n": n, "significant": sig, "alpha": patternSliceAlpha}, nil
}

func correlateLogsTraces(args map[string]any) (map[string]any, error) {
	logs := rowsFromValue(args["logs"])
	metrics := rowsFromValue(args["metrics"])
	traces := rowsFromValue(args["traces"])
	if len(logs)+len(metrics)+len(traces) > patternMaxRecords {
		return nil, fmt.Errorf("correlate_logs_traces refuses more than %d rows", patternMaxRecords)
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
		if counts["log"]+counts["metric"]+counts["trace"] < 3 {
			continue
		}
		if counts["log"] == 0 || (counts["metric"]+counts["trace"] == 0) {
			continue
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
		if len(bursts) >= patternMaxOutputRows {
			break
		}
		i = j - 1
	}
	return map[string]any{"bursts": bursts, "window_seconds": window, "aligned": true}, nil
}

func floatSeries(raw any) ([]float64, error) {
	if raw == nil {
		return nil, fmt.Errorf("values are required")
	}
	switch v := raw.(type) {
	case []float64:
		if len(v) > patternMaxPoints {
			return nil, fmt.Errorf("series longer than %d", patternMaxPoints)
		}
		return append([]float64{}, v...), nil
	case []any:
		if len(v) > patternMaxPoints {
			return nil, fmt.Errorf("series longer than %d", patternMaxPoints)
		}
		out := make([]float64, 0, len(v))
		for _, item := range v {
			f, err := toFloat(item)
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

func median(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	cp := append([]float64{}, values...)
	sort.Float64s(cp)
	mid := len(cp) / 2
	if len(cp)%2 == 0 {
		return (cp[mid-1] + cp[mid]) / 2
	}
	return cp[mid]
}

func medianAbsDev(values []float64, med float64) float64 {
	dev := make([]float64, len(values))
	for i, v := range values {
		dev[i] = math.Abs(v - med)
	}
	return median(dev)
}

func changePointIndex(values []float64) int {
	if len(values) < 8 {
		return -1
	}
	best, idx := 0.0, -1
	for i := 4; i < len(values)-4; i++ {
		left := patternMean(values[:i])
		right := patternMean(values[i:])
		delta := math.Abs(right - left)
		if delta > best {
			best, idx = delta, i
		}
	}
	return idx
}

func patternMean(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sum := 0.0
	for _, v := range values {
		sum += v
	}
	return sum / float64(len(values))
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
