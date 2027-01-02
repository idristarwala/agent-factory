// Package discovery compares record field values across a dataset and returns
// bounded, structured pattern candidates. Evaluation is deterministic and never
// coerces missing or mismatched values into zeros.
package discovery

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/predicate"
)

const (
	DefaultMaxDimensions  = 3
	DefaultMaxSlices      = 32
	DefaultMaxGroupValues = 24
	DefaultNumericBands   = 4
	DefaultTimeBucket     = "day"
	DefaultMinSupport     = 3
	DefaultExampleRecords = 5
	hardMaxDimensions     = 4
	hardMaxSlices         = 128
	hardMaxRecords        = 50000
)

// Record is one dataset row. ID is required for evidence references.
type Record struct {
	ID     string         `json:"id"`
	Fields map[string]any `json:"fields"`
}

// Options bounds a comparison search.
type Options struct {
	GroupBy       []string `json:"group_by,omitempty"`
	Measure       string   `json:"measure,omitempty"`
	Outcome       string   `json:"outcome,omitempty"`
	TimeField     string   `json:"time_field,omitempty"`
	TimeBucket    string   `json:"time_bucket,omitempty"`
	MaxDimensions int      `json:"max_dimensions,omitempty"`
	MaxSlices     int      `json:"max_slices,omitempty"`
	MinSupport    int      `json:"min_support,omitempty"`
	NumericBands  int      `json:"numeric_bands,omitempty"`
	AnomalyWhen   string   `json:"anomaly_when,omitempty"`
}

// Slice is one exact group definition.
type Slice struct {
	Dimensions map[string]any `json:"dimensions"`
	Label      string         `json:"label"`
}

// Candidate is one ranked comparison result.
type Candidate struct {
	Slice            Slice          `json:"slice"`
	Scope            map[string]any `json:"scope"`
	Support          int            `json:"support"`
	RestSupport      int            `json:"rest_support"`
	MeasureMean      *float64       `json:"measure_mean,omitempty"`
	RestMean         *float64       `json:"rest_mean,omitempty"`
	EffectSize       float64        `json:"effect_size"`
	Rate             *float64       `json:"rate,omitempty"`
	RestRate         *float64       `json:"rest_rate,omitempty"`
	PValue           float64        `json:"p_value"`
	Distribution     map[string]int `json:"distribution,omitempty"`
	RestDistribution map[string]int `json:"rest_distribution,omitempty"`
	SupportingIDs    []string       `json:"supporting_ids"`
	ContradictingIDs []string       `json:"contradicting_ids"`
	Missing          int            `json:"missing"`
	TypeMismatch     int            `json:"type_mismatch"`
	Mechanism        string         `json:"mechanism"`
	Trend            string         `json:"trend,omitempty"`
	Correlation      *float64       `json:"correlation,omitempty"`
}

// Quality reports values that were refused rather than coerced.
type Quality struct {
	Records      int            `json:"records"`
	Missing      map[string]int `json:"missing"`
	TypeMismatch map[string]int `json:"type_mismatch"`
	Empty        bool           `json:"empty"`
}

// Result is the comparison output.
type Result struct {
	Candidates []Candidate `json:"candidates"`
	Quality    Quality     `json:"quality"`
	Truncated  bool        `json:"truncated,omitempty"`
	Warning    string      `json:"warning,omitempty"`
	NoPattern  bool        `json:"no_pattern"`
}

func (o Options) withDefaults() Options {
	if o.MaxDimensions <= 0 {
		o.MaxDimensions = DefaultMaxDimensions
	}
	if o.MaxDimensions > hardMaxDimensions {
		o.MaxDimensions = hardMaxDimensions
	}
	if o.MaxSlices <= 0 {
		o.MaxSlices = DefaultMaxSlices
	}
	if o.MaxSlices > hardMaxSlices {
		o.MaxSlices = hardMaxSlices
	}
	if o.MinSupport <= 0 {
		o.MinSupport = DefaultMinSupport
	}
	if o.NumericBands <= 0 {
		o.NumericBands = DefaultNumericBands
	}
	if o.TimeBucket == "" {
		o.TimeBucket = DefaultTimeBucket
	}
	return o
}

// Compare groups records and ranks slices whose measure or outcome differs from the rest.
func Compare(records []Record, opt Options) (Result, error) {
	opt = opt.withDefaults()
	quality := Quality{Records: len(records), Missing: map[string]int{}, TypeMismatch: map[string]int{}}
	if len(records) == 0 {
		quality.Empty = true
		return Result{Quality: quality, NoPattern: true, Candidates: []Candidate{}}, nil
	}
	if len(records) > hardMaxRecords {
		records = records[:hardMaxRecords]
	}
	dims := append([]string{}, opt.GroupBy...)
	if len(dims) == 0 {
		dims = inferDimensions(records, opt)
	}
	if len(dims) > opt.MaxDimensions {
		dims = dims[:opt.MaxDimensions]
	}
	combos := dimensionCombos(dims, opt.MaxDimensions)
	var candidates []Candidate
	for _, combo := range combos {
		got, err := compareCombo(records, combo, opt, &quality)
		if err != nil {
			return Result{}, err
		}
		candidates = append(candidates, got...)
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		ai, aj := math.Abs(candidates[i].EffectSize), math.Abs(candidates[j].EffectSize)
		if ai != aj {
			return ai > aj
		}
		if candidates[i].Rate != nil && candidates[j].Rate != nil && *candidates[i].Rate != *candidates[j].Rate {
			return *candidates[i].Rate > *candidates[j].Rate
		}
		if candidates[i].MeasureMean != nil && candidates[j].MeasureMean != nil && *candidates[i].MeasureMean != *candidates[j].MeasureMean {
			return *candidates[i].MeasureMean > *candidates[j].MeasureMean
		}
		if candidates[i].Support != candidates[j].Support {
			return candidates[i].Support > candidates[j].Support
		}
		return candidates[i].Slice.Label < candidates[j].Slice.Label
	})
	if len(candidates) > opt.MaxSlices {
		candidates = candidates[:opt.MaxSlices]
	}
	out := Result{Candidates: candidates, Quality: quality, NoPattern: len(candidates) == 0}
	if len(records) >= hardMaxRecords {
		out.Truncated = true
		out.Warning = fmt.Sprintf("comparison capped at %d records", hardMaxRecords)
	}
	return out, nil
}

func inferDimensions(records []Record, opt Options) []string {
	counts := map[string]map[string]int{}
	numeric := map[string]int{}
	timed := map[string]int{}
	for _, rec := range records {
		for key, value := range rec.Fields {
			if key == opt.Measure || key == "id" {
				continue
			}
			if value == nil {
				continue
			}
			if _, ok := asTime(value); ok {
				timed[key]++
				continue
			}
			if _, ok := asFloat(value); ok {
				numeric[key]++
				continue
			}
			if counts[key] == nil {
				counts[key] = map[string]int{}
			}
			counts[key][fmt.Sprint(value)]++
		}
	}
	var dims []string
	for key, values := range counts {
		if len(values) >= 2 && len(values) <= DefaultMaxGroupValues {
			dims = append(dims, key)
		}
	}
	sort.Strings(dims)
	if opt.TimeField != "" {
		dims = append([]string{opt.TimeField}, dims...)
	} else {
		for key := range timed {
			dims = append(dims, key)
			break
		}
	}
	if len(dims) == 0 {
		for key := range numeric {
			dims = append(dims, key)
		}
		sort.Strings(dims)
	}
	return dims
}

func dimensionCombos(dims []string, max int) [][]string {
	if len(dims) == 0 {
		return nil
	}
	if max > len(dims) {
		max = len(dims)
	}
	var out [][]string
	var walk func(start int, cur []string)
	walk = func(start int, cur []string) {
		if len(cur) > 0 {
			out = append(out, append([]string{}, cur...))
		}
		if len(cur) == max {
			return
		}
		for i := start; i < len(dims); i++ {
			walk(i+1, append(cur, dims[i]))
		}
	}
	walk(0, nil)
	return out
}

func compareCombo(records []Record, dims []string, opt Options, quality *Quality) ([]Candidate, error) {
	groups := map[string][]Record{}
	labels := map[string]map[string]any{}
	for _, rec := range records {
		keyParts := make([]string, 0, len(dims))
		dimVals := map[string]any{}
		skip := false
		for _, dim := range dims {
			raw, ok := rec.Fields[dim]
			if !ok || raw == nil {
				quality.Missing[dim]++
				skip = true
				break
			}
			bucket, mismatch := bucketValue(raw, dim, opt, records)
			if mismatch {
				quality.TypeMismatch[dim]++
				skip = true
				break
			}
			dimVals[dim] = bucket
			keyParts = append(keyParts, dim+"="+fmt.Sprint(bucket))
		}
		if skip {
			continue
		}
		key := strings.Join(keyParts, "|")
		groups[key] = append(groups[key], rec)
		labels[key] = dimVals
	}
	if len(groups) > DefaultMaxGroupValues*DefaultMaxGroupValues {
		return nil, fmt.Errorf("grouping exceeded bounded dimension cardinality")
	}
	var out []Candidate
	for key, members := range groups {
		if len(members) < opt.MinSupport {
			continue
		}
		cand, ok := scoreGroup(key, labels[key], members, records, opt, quality)
		if !ok {
			continue
		}
		out = append(out, cand)
	}
	return out, nil
}

func scoreGroup(key string, dims map[string]any, members, all []Record, opt Options, quality *Quality) (Candidate, bool) {
	inSlice := map[string]bool{}
	for _, rec := range members {
		inSlice[rec.ID] = true
	}
	var rest []Record
	for _, rec := range all {
		if !inSlice[rec.ID] {
			rest = append(rest, rec)
		}
	}
	cand := Candidate{
		Slice:            Slice{Dimensions: dims, Label: key},
		Scope:            SliceScope(dims),
		Support:          len(members),
		RestSupport:      len(rest),
		SupportingIDs:    []string{},
		ContradictingIDs: []string{},
		PValue:           1,
	}
	measure := opt.Measure
	if measure == "" {
		measure = opt.Outcome
	}
	if measure != "" {
		inVals, inMiss, inBad := collectNumeric(members, measure)
		restVals, restMiss, restBad := collectNumeric(rest, measure)
		cand.Missing = inMiss + restMiss
		cand.TypeMismatch = inBad + restBad
		quality.Missing[measure] += inMiss
		quality.TypeMismatch[measure] += inBad
		if len(inVals) == 0 {
			return cand, false
		}
		inMean := mean(inVals)
		cand.MeasureMean = &inMean
		if len(restVals) > 0 {
			restMean := mean(restVals)
			cand.RestMean = &restMean
			pooled := stdev(append(append([]float64{}, inVals...), restVals...))
			if pooled == 0 {
				if inMean == restMean {
					cand.EffectSize = 0
				} else if inMean > restMean {
					cand.EffectSize = 1
				} else {
					cand.EffectSize = -1
				}
			} else {
				cand.EffectSize = (inMean - restMean) / pooled
			}
		}
		for _, rec := range members {
			raw, ok := rec.Fields[measure]
			if !ok || raw == nil {
				continue
			}
			v, ok := asFloat(raw)
			if !ok {
				continue
			}
			if cand.RestMean != nil && math.Abs(v-*cand.RestMean) < math.Abs(v-inMean) {
				cand.ContradictingIDs = appendID(cand.ContradictingIDs, rec.ID)
			} else {
				cand.SupportingIDs = appendID(cand.SupportingIDs, rec.ID)
			}
		}
		if opt.Outcome != "" && opt.Outcome != measure {
			rate, restRate, supportIDs, contraIDs, miss, bad := outcomeRates(members, rest, opt.Outcome)
			cand.Rate = &rate
			cand.RestRate = &restRate
			cand.Missing += miss
			cand.TypeMismatch += bad
			cand.SupportingIDs = supportIDs
			cand.ContradictingIDs = contraIDs
			cand.EffectSize = rate - restRate
		}
	} else if opt.Outcome != "" {
		rate, restRate, supportIDs, contraIDs, miss, bad := outcomeRates(members, rest, opt.Outcome)
		cand.Rate = &rate
		cand.RestRate = &restRate
		cand.Missing = miss
		cand.TypeMismatch = bad
		cand.SupportingIDs = supportIDs
		cand.ContradictingIDs = contraIDs
		cand.EffectSize = rate - restRate
		cand.Distribution = categoricalDist(members, opt.Outcome)
		cand.RestDistribution = categoricalDist(rest, opt.Outcome)
	} else {
		return cand, false
	}
	if opt.Outcome != "" && cand.Rate == nil {
		rate, restRate, supportIDs, contraIDs, miss, bad := outcomeRates(members, rest, opt.Outcome)
		cand.Rate = &rate
		cand.RestRate = &restRate
		cand.Missing += miss
		cand.TypeMismatch += bad
		cand.SupportingIDs = supportIDs
		cand.ContradictingIDs = contraIDs
		cand.EffectSize = rate - restRate
	}
	if len(cand.SupportingIDs) > DefaultExampleRecords {
		cand.SupportingIDs = cand.SupportingIDs[:DefaultExampleRecords]
	}
	if len(cand.ContradictingIDs) > DefaultExampleRecords {
		cand.ContradictingIDs = cand.ContradictingIDs[:DefaultExampleRecords]
	}
	if cand.Rate != nil && opt.Outcome != "" {
		sliceHits, sliceN := countOutcomeHits(members, opt.Outcome)
		restHits, restN := countOutcomeHits(rest, opt.Outcome)
		cand.PValue = learning.RateDifferencePValue(sliceHits, sliceN, restHits, restN)
	} else if measure != "" {
		inVals, _, _ := collectNumeric(members, measure)
		restVals, _, _ := collectNumeric(rest, measure)
		cand.PValue = learning.ContinuousTwoSamplePValue(inVals, restVals)
	}
	cand.Mechanism = mechanismText(cand, measure, opt)
	if opt.TimeField != "" {
		cand.Trend = trendLabel(members, opt.TimeField, measure)
	}
	if opt.Measure != "" && opt.Outcome != "" && opt.Measure != opt.Outcome {
		if corr, ok := pearsonFields(members, opt.Measure, opt.Outcome); ok {
			cand.Correlation = &corr
		}
	}
	if math.Abs(cand.EffectSize) < 0.15 && (cand.Rate == nil || math.Abs(*cand.Rate-*cand.RestRate) < 0.15) {
		return cand, false
	}
	return cand, true
}

func countOutcomeHits(records []Record, field string) (hits, n int) {
	for _, rec := range records {
		raw, ok := rec.Fields[field]
		if !ok || raw == nil {
			continue
		}
		hit, ok := truthy(raw)
		if !ok {
			continue
		}
		n++
		if hit {
			hits++
		}
	}
	return hits, n
}

func outcomeRates(members, rest []Record, field string) (rate, restRate float64, supporting, contradicting []string, missing, mismatch int) {
	pos, n := 0, 0
	for _, rec := range members {
		raw, ok := rec.Fields[field]
		if !ok || raw == nil {
			missing++
			continue
		}
		hit, ok := truthy(raw)
		if !ok {
			mismatch++
			continue
		}
		n++
		if hit {
			pos++
			supporting = appendID(supporting, rec.ID)
		} else {
			contradicting = appendID(contradicting, rec.ID)
		}
	}
	if n > 0 {
		rate = float64(pos) / float64(n)
	}
	rpos, rn := 0, 0
	for _, rec := range rest {
		raw, ok := rec.Fields[field]
		if !ok || raw == nil {
			missing++
			continue
		}
		hit, ok := truthy(raw)
		if !ok {
			mismatch++
			continue
		}
		rn++
		if hit {
			rpos++
		}
	}
	if rn > 0 {
		restRate = float64(rpos) / float64(rn)
	}
	return rate, restRate, supporting, contradicting, missing, mismatch
}

// SliceScope converts a slice definition into a lesson scope predicate.
func SliceScope(dims map[string]any) map[string]any {
	if len(dims) == 0 {
		return map[string]any{"kind": "all"}
	}
	keys := make([]string, 0, len(dims))
	for key := range dims {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]any, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, map[string]any{"field": key, "op": "eq", "value": dims[key]})
	}
	if len(parts) == 1 {
		return parts[0].(map[string]any)
	}
	return map[string]any{"all": parts}
}

// ScopeApplies reports whether a record matches a saved slice scope.
func ScopeApplies(scope map[string]any, rec Record) bool {
	expr, err := predicate.Parse(scope)
	if err != nil {
		return false
	}
	fields := map[string]any{}
	for k, v := range rec.Fields {
		fields[k] = v
	}
	got := predicate.Eval(expr, predicate.Context{Input: fields, Fields: fields, Record: fields, Compat: true})
	return got.OK
}

func bucketValue(raw any, dim string, opt Options, records []Record) (any, bool) {
	if dim == opt.TimeField || looksLikeTime(raw) {
		ts, ok := asTime(raw)
		if !ok {
			return nil, true
		}
		return timeBucket(ts, opt.TimeBucket), false
	}
	if n, ok := asFloat(raw); ok && !isCategoricalNumber(records, dim) {
		return numericBand(n, records, dim, opt.NumericBands), false
	}
	if _, ok := raw.(map[string]any); ok {
		return nil, true
	}
	if _, ok := raw.([]any); ok {
		return nil, true
	}
	return fmt.Sprint(raw), false
}

func isCategoricalNumber(records []Record, dim string) bool {
	seen := map[string]bool{}
	for _, rec := range records {
		raw, ok := rec.Fields[dim]
		if !ok || raw == nil {
			continue
		}
		if _, ok := asFloat(raw); !ok {
			return true
		}
		seen[fmt.Sprint(raw)] = true
		if len(seen) > DefaultNumericBands+2 {
			return false
		}
	}
	return len(seen) > 0 && len(seen) <= DefaultNumericBands
}

func numericBand(n float64, records []Record, dim string, bands int) string {
	vals, _, _ := collectNumeric(records, dim)
	if len(vals) == 0 {
		return "band:unknown"
	}
	sort.Float64s(vals)
	min, max := vals[0], vals[len(vals)-1]
	if min == max {
		return fmt.Sprintf("band:%g", min)
	}
	width := (max - min) / float64(bands)
	idx := int((n - min) / width)
	if idx >= bands {
		idx = bands - 1
	}
	if idx < 0 {
		idx = 0
	}
	lo := min + float64(idx)*width
	hi := lo + width
	return fmt.Sprintf("band:[%g,%g]", lo, hi)
}

func timeBucket(ts time.Time, bucket string) string {
	switch strings.ToLower(bucket) {
	case "hour":
		return ts.UTC().Format("2006-01-02T15")
	case "week":
		year, week := ts.UTC().ISOWeek()
		return fmt.Sprintf("%d-W%02d", year, week)
	case "month":
		return ts.UTC().Format("2006-01")
	default:
		return ts.UTC().Format("2006-01-02")
	}
}

func collectNumeric(records []Record, field string) (vals []float64, missing, mismatch int) {
	for _, rec := range records {
		raw, ok := rec.Fields[field]
		if !ok || raw == nil {
			missing++
			continue
		}
		n, ok := asFloat(raw)
		if !ok {
			mismatch++
			continue
		}
		vals = append(vals, n)
	}
	return vals, missing, mismatch
}

func categoricalDist(records []Record, field string) map[string]int {
	out := map[string]int{}
	for _, rec := range records {
		raw, ok := rec.Fields[field]
		if !ok || raw == nil {
			out["__missing__"]++
			continue
		}
		out[fmt.Sprint(raw)]++
	}
	return out
}

// sliceSentence starts every description that mechanismText writes.
const sliceSentence = "slice "

func mechanismText(cand Candidate, measure string, opt Options) string {
	parts := make([]string, 0, len(cand.Slice.Dimensions))
	keys := make([]string, 0, len(cand.Slice.Dimensions))
	for key := range cand.Slice.Dimensions {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		parts = append(parts, fmt.Sprintf("%s=%v", key, cand.Slice.Dimensions[key]))
	}
	slice := strings.Join(parts, ", ")
	if cand.Rate != nil && cand.RestRate != nil {
		return fmt.Sprintf(sliceSentence+"%s has %s rate %.3f versus %.3f elsewhere", slice, opt.Outcome, *cand.Rate, *cand.RestRate)
	}
	if cand.MeasureMean != nil && cand.RestMean != nil {
		return fmt.Sprintf(sliceSentence+"%s has mean %s %.3f versus %.3f elsewhere", slice, measure, *cand.MeasureMean, *cand.RestMean)
	}
	return sliceSentence + slice
}

func trendLabel(records []Record, timeField, measure string) string {
	type point struct {
		t time.Time
		v float64
	}
	var pts []point
	for _, rec := range records {
		ts, ok := asTime(rec.Fields[timeField])
		if !ok {
			continue
		}
		if measure == "" {
			pts = append(pts, point{t: ts, v: 1})
			continue
		}
		v, ok := asFloat(rec.Fields[measure])
		if !ok {
			continue
		}
		pts = append(pts, point{t: ts, v: v})
	}
	if len(pts) < 3 {
		return ""
	}
	sort.Slice(pts, func(i, j int) bool { return pts[i].t.Before(pts[j].t) })
	xs := make([]float64, len(pts))
	ys := make([]float64, len(pts))
	for i, p := range pts {
		xs[i] = float64(i)
		ys[i] = p.v
	}
	slope, _, ok := linearFit(xs, ys)
	if !ok {
		return ""
	}
	switch {
	case slope > 0.05:
		return "increasing"
	case slope < -0.05:
		return "decreasing"
	default:
		return "flat"
	}
}

func pearsonFields(records []Record, a, b string) (float64, bool) {
	var xs, ys []float64
	for _, rec := range records {
		x, xok := asFloat(rec.Fields[a])
		y, yok := asFloat(rec.Fields[b])
		if !xok || !yok {
			continue
		}
		xs = append(xs, x)
		ys = append(ys, y)
	}
	return pearson(xs, ys)
}

func appendID(ids []string, id string) []string {
	if id == "" {
		return ids
	}
	for _, existing := range ids {
		if existing == id {
			return ids
		}
	}
	return append(ids, id)
}

func truthy(v any) (bool, bool) {
	switch t := v.(type) {
	case bool:
		return t, true
	case string:
		switch strings.ToLower(strings.TrimSpace(t)) {
		case "true", "yes", "1", "late", "stockout", "anomaly":
			return true, true
		case "false", "no", "0", "ok", "normal":
			return false, true
		default:
			return false, false
		}
	default:
		n, ok := asFloat(v)
		if !ok {
			return false, false
		}
		return n != 0, true
	}
}

func looksLikeTime(v any) bool {
	_, ok := asTime(v)
	return ok
}

func asFloat(v any) (float64, bool) {
	switch t := v.(type) {
	case float64:
		if math.IsNaN(t) || math.IsInf(t, 0) {
			return 0, false
		}
		return t, true
	case float32:
		return asFloat(float64(t))
	case int:
		return float64(t), true
	case int64:
		return float64(t), true
	case jsonNumber:
		f, err := t.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(t), 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	default:
		return 0, false
	}
}

type jsonNumber interface {
	Float64() (float64, error)
}

func asTime(v any) (time.Time, bool) {
	switch t := v.(type) {
	case time.Time:
		return t, true
	case string:
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02", "2006-01-02T15:04:05Z"} {
			if parsed, err := time.Parse(layout, strings.TrimSpace(t)); err == nil {
				return parsed, true
			}
		}
	}
	return time.Time{}, false
}

func mean(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	s := 0.0
	for _, x := range xs {
		s += x
	}
	return s / float64(len(xs))
}

func stdev(xs []float64) float64 {
	if len(xs) < 2 {
		return 0
	}
	m := mean(xs)
	ss := 0.0
	for _, x := range xs {
		d := x - m
		ss += d * d
	}
	return math.Sqrt(ss / float64(len(xs)-1))
}

func pearson(xs, ys []float64) (float64, bool) {
	if len(xs) == 0 || len(xs) != len(ys) {
		return 0, false
	}
	mx, my := mean(xs), mean(ys)
	num, dx, dy := 0.0, 0.0, 0.0
	for i := range xs {
		a, b := xs[i]-mx, ys[i]-my
		num += a * b
		dx += a * a
		dy += b * b
	}
	if dx == 0 || dy == 0 {
		return 0, false
	}
	return num / math.Sqrt(dx*dy), true
}

func linearFit(xs, ys []float64) (slope, intercept float64, ok bool) {
	if len(xs) < 2 || len(xs) != len(ys) {
		return 0, 0, false
	}
	mx, my := mean(xs), mean(ys)
	num, den := 0.0, 0.0
	for i := range xs {
		dx := xs[i] - mx
		num += dx * (ys[i] - my)
		den += dx * dx
	}
	if den == 0 {
		return 0, 0, false
	}
	slope = num / den
	return slope, my - slope*mx, true
}
