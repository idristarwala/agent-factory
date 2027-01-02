package discovery

import (
	"fmt"
	"sort"
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
)

// DiscoveryQueryPlan is the bounded query a specialist emits for one partition.
type DiscoveryQueryPlan struct {
	Kind          string   `json:"kind"`
	Starlark      string   `json:"starlark,omitempty"`
	SQL           string   `json:"sql,omitempty"`
	Measure       string   `json:"measure,omitempty"`
	SliceKeys     []string `json:"slice_keys,omitempty"`
	Mechanism     string   `json:"mechanism,omitempty"`
	Recovered     bool     `json:"recovered,omitempty"`
	Recovery      string   `json:"recovery,omitempty"`
	OriginalError string   `json:"original_error,omitempty"`
	Path          string   `json:"path,omitempty"`
	Fallback      string   `json:"fallback_reason,omitempty"`
	Turns         int      `json:"turns,omitempty"`
	// TimeFields are the time columns the pack declares, for tests over time.
	TimeFields []string `json:"-"`
	// SQLSchema is the discovery SQL layout. Holdout runs reuse it so an alias
	// chosen during discovery still exists when a later partition omits a column.
	SQLSchema SQLSchema `json:"-"`
	// StopReason says why the loop ended. See the Stop constants.
	StopReason string `json:"stop_reason,omitempty"`
	// HypothesesTested counts every comparison the run made or could have picked
	// its findings from. False-discovery control uses it.
	HypothesesTested int               `json:"hypotheses_tested,omitempty"`
	CostUSD          float64           `json:"cost_usd,omitempty"`
	TokensUsed       int               `json:"tokens_used,omitempty"`
	Traces           []HypothesisTrace `json:"traces,omitempty"`
	// Rejected are the ideas the engine's checks dropped, and Repeated the ones the
	// team had already settled.
	Rejected []RejectedFinding `json:"-"`
	Repeated []RepeatedIdea    `json:"-"`
}

const discoveryStarlarkTemplate = `
def abs(v):
    return v if v >= 0 else -v

def as_float(v):
    out = 0.0
    if v != None:
        t = type(v)
        if t == "int" or t == "float":
            out = float(v)
        else:
            s = str(v)
            if s != "" and s != "None":
                out = float(s)
    return out

def stamp_of(rec):
    out = ""
    for field in time_fields:
        if out == "" and field in rec and rec[field] != None and str(rec[field]) != "":
            out = str(rec[field])
    return out

def group_key(rec, keys):
    parts = []
    for field in keys:
        if field in rec:
            parts.append(str(rec[field]))
        else:
            parts.append("")
    return "|".join(parts)

def slice_of(key, keys):
    parts = key.split("|")
    out = {}
    for i, field in enumerate(keys):
        if i < len(parts) and parts[i] != "":
            out[field] = parts[i]
    return out

def apply_rule(rule, items, metric, threshold, min_run):
    rows = []
    for item in items:
        if metric != "" and metric in item:
            rows.append({"row": item, "value": as_float(item[metric])})
    if min_run <= 0:
        min_run = 3
    hit = None
    if rule == "zero_run":
        run = 0
        onset = ""
        saw = False
        for item in rows:
            if item["value"] == 0:
                if saw:
                    if run == 0:
                        onset = stamp_of(item["row"])
                    run += 1
                    if run >= min_run and hit == None:
                        hit = {"onset": onset, "support": run, "effect": float(run)}
            else:
                saw = True
                run = 0
    elif rule == "threshold_cross":
        hits = 0
        onset = ""
        for item in rows:
            if item["value"] >= threshold:
                if hits == 0:
                    onset = stamp_of(item["row"])
                hits += 1
        if hits >= min_run:
            hit = {"onset": onset, "support": hits, "effect": float(hits)}
    elif rule == "mean_shift":
        need = threshold
        if need <= 0:
            need = 1.0
        if len(rows) >= max(min_run * 2, 4):
            split = len(rows) // 2
            first = 0.0
            last = 0.0
            for item in rows[:split]:
                first += item["value"]
            for item in rows[split:]:
                last += item["value"]
            first /= float(split)
            last /= float(len(rows) - split)
            delta = last - first
            if abs(delta) >= need:
                # The level seldom moves in the middle, so look for where it did.
                total = first * split + last * (len(rows) - split)
                left = 0.0
                best = -1.0
                for i in range(1, len(rows)):
                    left += rows[i - 1]["value"]
                    if i < 4 or len(rows) - i < 4:
                        continue
                    gap = (total - left) / float(len(rows) - i) - left / float(i)
                    score = gap * gap * i * (len(rows) - i)
                    if score > best:
                        best = score
                        split = i
                        delta = gap
                hit = {"onset": stamp_of(rows[split]["row"]), "support": len(rows), "effect": delta}
    elif rule == "cluster_count":
        need = min_run
        if threshold > 0:
            need = int(threshold)
        if len(items) >= need:
            hit = {"onset": stamp_of(items[0]), "support": len(items), "effect": float(len(items))}
    elif rule == "residual_bias":
        if len(rows) >= max(min_run, 3):
            total = 0.0
            for item in rows:
                total += item["value"]
            mean = total / float(len(rows))
            if abs(mean) >= threshold:
                hit = {"onset": stamp_of(rows[0]["row"]), "support": len(rows), "effect": mean}
    return hit

findings = []
if detectors:
    for det in detectors:
        group_by = det.get("group_by") or slice_keys
        metric = det.get("metric") or measure
        rule = det.get("rule") or ""
        mech = det.get("mechanism") or "slice_difference"
        threshold = as_float(det.get("threshold"))
        min_run = int(as_float(det.get("min_run")))
        grouped = {}
        for rec in records:
            key = group_key(rec, group_by)
            grouped.setdefault(key, []).append(rec)
        for key, items in grouped.items():
            items = sorted(items, key=stamp_of)
            hit = apply_rule(rule, items, metric, threshold, min_run)
            if hit == None:
                continue
            findings.append({
                "mechanism": mech,
                "slice": slice_of(key, group_by),
                "onset": hit["onset"],
                "support": hit["support"],
                "effect": hit["effect"],
                "measure": metric,
            })
else:
    keys = slice_keys
    if not keys:
        keys = group_by
    if len(keys) > 6:
        keys = keys[:6]
    metric = measure
    searches = []
    if keys:
        for key in keys:
            searches.append([key])
        if len(keys) >= 2:
            for other in keys[1:]:
                searches.append([keys[0], other])
    else:
        searches.append([])
    rest_sum = 0.0
    rest_n = 0
    for rec in records:
        if metric != "" and metric in rec:
            rest_sum += as_float(rec[metric])
            rest_n += 1
    rest_mean = rest_sum / float(rest_n) if rest_n else 0.0
    for group_fields in searches:
        grouped = {}
        for rec in records:
            key = group_key(rec, group_fields) if group_fields else "all"
            grouped.setdefault(key, []).append(rec)
        for key, items in grouped.items():
            vals = []
            zeros = 0
            for rec in items:
                if metric != "" and metric in rec:
                    value = as_float(rec[metric])
                    vals.append(value)
                    if value == 0:
                        zeros += 1
            if len(vals) < 2:
                continue
            total = 0.0
            for v in vals:
                total += v
            mean = total / float(len(vals))
            effect = mean - rest_mean
            if zeros >= 8:
                effect = float(zeros)
            if abs(effect) <= 0:
                continue
            findings.append({
                "mechanism": mechanism or "slice_difference",
                "slice": slice_of(key, group_fields) if group_fields else {},
                "onset": stamp_of(items[0]),
                "support": zeros if zeros >= 8 else len(vals),
                "effect": effect,
                "measure": metric,
            })
result = findings
return result
`

func discoverySliceKeys(d model.Domain, req Request, records []map[string]any) []string {
	// A pack can name columns that this data does not have.
	keys := presentColumns(d.PatternVocab.SliceKeys, records)
	if len(keys) == 0 {
		keys = presentColumns(req.GroupBy, records)
	}
	if len(keys) == 0 {
		keys = append(keys, req.PartitionBy...)
		keys = append(keys, InferCategoricalKeys(records)...)
		keys = uniqueNonEmpty(keys)
		if len(keys) > 6 {
			keys = keys[:6]
		}
		return keys
	}
	return uniqueNonEmpty(keys)
}

func presentColumns(names []string, records []map[string]any) []string {
	out := []string{}
	for _, name := range names {
		for _, rec := range records {
			if value, ok := recordField(rec, name); ok && value != nil {
				out = append(out, name)
				break
			}
		}
	}
	return out
}

// fitsData reports whether a pack's words are about this data. A list of retail
// mechanisms would only mislead an agent that looks at a hospital.
func fitsData(vocab model.PatternVocab, records []map[string]any) bool {
	return len(vocab.SliceKeys) == 0 || len(presentColumns(vocab.SliceKeys, records)) > 0
}

func InferCategoricalKeys(records []map[string]any) []string {
	skip := map[string]bool{"id": true, "table": true, "ts": true, "timestamp": true}
	counts := map[string]map[string]int{}
	numeric := map[string]int{}
	for _, rec := range records {
		for key, value := range rec {
			if skip[key] {
				continue
			}
			if _, err := parseMaybeFloat(value); err == nil && looksNumeric(value) {
				numeric[key]++
				continue
			}
			if counts[key] == nil {
				counts[key] = map[string]int{}
			}
			counts[key][asString(value)]++
		}
	}
	var keys []string
	for key, vals := range counts {
		if numeric[key] > 0 {
			continue
		}
		if len(vals) >= 1 && len(vals) <= 32 {
			keys = append(keys, key)
		}
	}
	keys = uniqueNonEmpty(keys)
	sort.Strings(keys)
	return keys
}

func inferMeasure(req Request, records []map[string]any, vocab model.PatternVocab) string {
	if m := reqMeasure(req); m != "" {
		return m
	}
	if vocab.DataMappings != nil {
		if v := vocab.DataMappings["value"]; v != "" {
			return v
		}
	}
	// Nobody named a measure, so take the one with the strongest signal, and
	// otherwise the first number in the largest table.
	tables := profileDiscoveryTables(records, vocab.TimeFields)
	if signals := scanDiscoverySignals(tables); len(signals) > 0 {
		return signals[0].Measure
	}
	for _, table := range tables {
		if len(table.Measures) > 0 {
			return table.Measures[0]
		}
	}
	return "value"
}

func detectorMaps(vocab model.PatternVocab) []map[string]any {
	out := make([]map[string]any, 0, len(vocab.Detectors))
	for _, det := range vocab.Detectors {
		out = append(out, map[string]any{
			"mechanism": det.Mechanism,
			"group_by":  append([]string{}, det.GroupBy...),
			"metric":    det.Metric,
			"rule":      det.Rule,
			"threshold": det.Threshold,
			"min_run":   det.MinRun,
		})
	}
	return out
}

func uniqueNonEmpty(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, item := range in {
		item = strings.TrimSpace(item)
		if item == "" || seen[item] {
			continue
		}
		seen[item] = true
		out = append(out, item)
	}
	return out
}

func defaultDiscoverySQL(keys []string, measure string) string {
	if measure == "" {
		measure = "value"
	}
	if !safeSQLIdent(measure) {
		measure = "value"
	}
	cols := []string{}
	for _, key := range keys {
		if safeSQLIdent(key) {
			cols = append(cols, key)
		}
	}
	selectCols := append([]string{}, cols...)
	selectCols = append(selectCols, fmt.Sprintf("AVG(CAST(%s AS REAL)) AS mean_value", measure), "COUNT(*) AS n")
	query := "SELECT " + strings.Join(selectCols, ", ") + " FROM records"
	if len(cols) > 0 {
		query += " GROUP BY " + strings.Join(cols, ", ")
	}
	return query
}

func packDiscoveryStarlark() string {
	return strings.TrimSpace(discoveryStarlarkTemplate)
}
