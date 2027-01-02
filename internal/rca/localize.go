// Package rca localizes multi-dimensional KPI shifts to minimal root-cause cuboids.
package rca

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/idristarwala/agent-factory/internal/worklimit"
)

const (
	DefaultMaxDimensions = 5
	DefaultMaxCauses     = 8
	// MaxDimensions keeps the number of dimension combinations small.
	MaxDimensions     = 16
	hardMaxDimensions = 8
	explainTarget     = 0.85
)

// Record is one KPI observation with dimension fields.
type Record struct {
	ID     string         `json:"id"`
	Fields map[string]any `json:"fields"`
}

// Options configures localization.
type Options struct {
	Dimensions   []string `json:"dimensions"`
	KPI          string   `json:"kpi"`
	Numerator    string   `json:"numerator,omitempty"`
	Denominator  string   `json:"denominator,omitempty"`
	Baseline     string   `json:"baseline,omitempty"`
	Actual       string   `json:"actual,omitempty"`
	PeriodField  string   `json:"period_field,omitempty"`
	BaselineWhen string   `json:"baseline_when,omitempty"`
	ActualWhen   string   `json:"actual_when,omitempty"`
	MaxDims      int      `json:"max_dims,omitempty"`
	MaxCauses    int      `json:"max_causes,omitempty"`
}

// Cause is one minimal root-cause combination.
type Cause struct {
	Slice        map[string]string `json:"slice"`
	Dimensions   int               `json:"dimensions"`
	Contribution float64           `json:"contribution"`
	Explanatory  float64           `json:"explanatory_power"`
	Surprise     float64           `json:"surprise"`
	Baseline     float64           `json:"baseline"`
	Actual       float64           `json:"actual"`
	Support      int               `json:"support"`
	Label        string            `json:"label"`
}

// Result is the localization output.
type Result struct {
	Causes          []Cause `json:"causes"`
	TotalBaseline   float64 `json:"total_baseline"`
	TotalActual     float64 `json:"total_actual"`
	TotalDelta      float64 `json:"total_delta"`
	KPIKind         string  `json:"kpi_kind"`
	DuplicateParent int     `json:"duplicate_parents_removed"`
	NoPattern       bool    `json:"no_pattern"`
}

type cube struct {
	dims  map[string]string
	base  float64
	act   float64
	baseN float64
	actN  float64
	baseD float64
	actD  float64
	n     int
	label string
}

// Localize finds minimal non-redundant root causes using explanatory power and surprise.
func Localize(records []Record, opt Options) (Result, error) {
	if len(records) == 0 {
		return Result{NoPattern: true, Causes: []Cause{}}, nil
	}
	lim, err := worklimit.Load()
	if err != nil {
		return Result{}, err
	}
	if err := lim.CheckRecords("localization", len(records)); err != nil {
		return Result{}, err
	}
	if opt.MaxDims <= 0 {
		opt.MaxDims = DefaultMaxDimensions
	}
	if opt.MaxDims > hardMaxDimensions {
		opt.MaxDims = hardMaxDimensions
	}
	if opt.MaxCauses <= 0 {
		opt.MaxCauses = DefaultMaxCauses
	}
	dims := uniqueNonEmpty(opt.Dimensions)
	if len(dims) == 0 {
		return Result{}, fmt.Errorf("dimensions are required")
	}
	if len(dims) > MaxDimensions {
		return Result{}, fmt.Errorf("localization refuses more than %d dimensions", MaxDimensions)
	}
	if err := lim.CheckOperations("localization", worklimit.LocalizeOps(len(records), len(dims))); err != nil {
		return Result{}, err
	}
	kind := "additive"
	if opt.Numerator != "" && opt.Denominator != "" {
		kind = "ratio"
	} else if strings.TrimSpace(opt.KPI) == "" && opt.Actual == "" {
		return Result{}, fmt.Errorf("kpi or numerator/denominator is required")
	}
	baseRows, actRows := splitPeriods(records, opt)
	if len(baseRows) == 0 || len(actRows) == 0 {
		return Result{}, fmt.Errorf("baseline and actual observations are required")
	}
	needed := []string{kpiName(opt)}
	if kind == "ratio" {
		needed = []string{opt.Numerator, opt.Denominator}
	}
	for _, rows := range [][]Record{baseRows, actRows} {
		if err := requireNumbers(rows, needed); err != nil {
			return Result{}, err
		}
	}
	var totals cube
	for _, rec := range baseRows {
		totals.baseN += asFloat(rec.Fields[opt.Numerator])
		totals.baseD += asFloat(rec.Fields[opt.Denominator])
	}
	for _, rec := range actRows {
		totals.actD += asFloat(rec.Fields[opt.Denominator])
	}
	if kind == "ratio" && (totals.baseD == 0 || totals.actD == 0) {
		return Result{}, fmt.Errorf("%s adds up to zero, so the ratio is undefined", opt.Denominator)
	}
	totalBase := kpiTotal(baseRows, opt, kind)
	totalAct := kpiTotal(actRows, opt, kind)
	delta := totalAct - totalBase
	if math.Abs(delta) < 1e-9 {
		return Result{TotalBaseline: round6(totalBase), TotalActual: round6(totalAct), KPIKind: kind, NoPattern: true, Causes: []Cause{}}, nil
	}
	combos := dimensionCombos(dims, min(3, opt.MaxDims, len(dims)))
	var candidates []Cause
	for _, combo := range combos {
		cubes := aggregate(baseRows, actRows, combo, opt, kind)
		surprises := surpriseOf(cubes, kind)
		for _, c := range cubes {
			deltaE := contribution(c, totals, kind)
			ep := 0.0
			if delta != 0 {
				ep = deltaE / delta
			}
			surprise := surprises[c.label]
			if ep <= 0.05 {
				continue
			}
			candidates = append(candidates, Cause{
				Slice: c.dims, Dimensions: len(combo), Contribution: round6(deltaE),
				Explanatory: round6(ep), Surprise: round6(surprise),
				Baseline: round6(elementKPI(c, kind, true)), Actual: round6(elementKPI(c, kind, false)),
				Support: c.n, Label: c.label,
			})
		}
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		si := candidates[i].Explanatory * (0.5 + candidates[i].Surprise)
		sj := candidates[j].Explanatory * (0.5 + candidates[j].Surprise)
		if si != sj {
			return si > sj
		}
		if candidates[i].Dimensions != candidates[j].Dimensions {
			return candidates[i].Dimensions > candidates[j].Dimensions
		}
		return candidates[i].Label < candidates[j].Label
	})
	selected, removed := selectMinimal(candidates, opt.MaxCauses)
	return Result{
		Causes: selected, TotalBaseline: round6(totalBase), TotalActual: round6(totalAct),
		TotalDelta: round6(delta), KPIKind: kind, DuplicateParent: removed, NoPattern: len(selected) == 0,
	}, nil
}

func splitPeriods(records []Record, opt Options) (base, act []Record) {
	baseField := opt.Baseline
	actField := opt.Actual
	if baseField == "" {
		baseField = "baseline"
	}
	if actField == "" {
		actField = "actual"
	}
	columns := []pairedColumn{{kpiName(opt), baseField, actField}}
	if opt.Numerator != "" && opt.Denominator != "" {
		columns = []pairedColumn{
			{opt.Numerator, opt.Numerator + "_baseline", opt.Numerator + "_actual"},
			{opt.Denominator, opt.Denominator + "_baseline", opt.Denominator + "_actual"},
		}
	}
	if hasPairs(records, columns) {
		for _, rec := range records {
			b, a := cloneFields(rec), cloneFields(rec)
			for _, col := range columns {
				// A column that is missing stays nil and is refused later.
				b.Fields[col.name] = rec.Fields[col.base]
				a.Fields[col.name] = rec.Fields[col.actual]
			}
			base = append(base, b)
			act = append(act, a)
		}
		return base, act
	}
	period := opt.PeriodField
	if period == "" {
		period = "period"
	}
	baseWhen := opt.BaselineWhen
	if baseWhen == "" {
		baseWhen = "baseline"
	}
	actWhen := opt.ActualWhen
	if actWhen == "" {
		actWhen = "actual"
	}
	for _, rec := range records {
		got := strings.TrimSpace(fmt.Sprint(rec.Fields[period]))
		switch got {
		case baseWhen:
			base = append(base, rec)
		case actWhen:
			act = append(act, rec)
		}
	}
	return base, act
}

func kpiName(opt Options) string {
	if opt.KPI != "" {
		return opt.KPI
	}
	return "kpi"
}

func cloneFields(rec Record) Record {
	fields := map[string]any{}
	for k, v := range rec.Fields {
		fields[k] = v
	}
	return Record{ID: rec.ID, Fields: fields}
}

func kpiTotal(rows []Record, opt Options, kind string) float64 {
	if kind == "ratio" {
		num, den := 0.0, 0.0
		for _, rec := range rows {
			num += asFloat(rec.Fields[opt.Numerator])
			den += asFloat(rec.Fields[opt.Denominator])
		}
		if den == 0 {
			return 0
		}
		return num / den
	}
	sum := 0.0
	name := kpiName(opt)
	for _, rec := range rows {
		sum += asFloat(rec.Fields[name])
	}
	return sum
}

func aggregate(baseRows, actRows []Record, dims []string, opt Options, kind string) []cube {
	groups := map[string]*cube{}
	add := func(rows []Record, actual bool) {
		for _, rec := range rows {
			parts := make([]string, 0, len(dims))
			slice := map[string]string{}
			missing := false
			for _, dim := range dims {
				val := strings.TrimSpace(fmt.Sprint(rec.Fields[dim]))
				if val == "" || val == "<nil>" {
					missing = true
					break
				}
				slice[dim] = val
				parts = append(parts, dim+"="+val)
			}
			if missing {
				continue
			}
			label := strings.Join(parts, "|")
			c := groups[label]
			if c == nil {
				c = &cube{dims: slice, label: label}
				groups[label] = c
			}
			c.n++
			if kind == "ratio" {
				if actual {
					c.actN += asFloat(rec.Fields[opt.Numerator])
					c.actD += asFloat(rec.Fields[opt.Denominator])
				} else {
					c.baseN += asFloat(rec.Fields[opt.Numerator])
					c.baseD += asFloat(rec.Fields[opt.Denominator])
				}
			} else {
				v := asFloat(rec.Fields[kpiName(opt)])
				if actual {
					c.act += v
				} else {
					c.base += v
				}
			}
		}
	}
	add(baseRows, false)
	add(actRows, true)
	out := make([]cube, 0, len(groups))
	keys := make([]string, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		out = append(out, *groups[k])
	}
	return out
}

func elementKPI(c cube, kind string, baseline bool) float64 {
	if kind == "ratio" {
		if baseline {
			if c.baseD == 0 {
				return 0
			}
			return c.baseN / c.baseD
		}
		if c.actD == 0 {
			return 0
		}
		return c.actN / c.actD
	}
	if baseline {
		return c.base
	}
	return c.act
}

// contribution is the part of the total KPI change that one element explains.
// For a ratio it is the exact share: the parts of any one split add up to the
// change of the overall ratio, so a tiny element cannot outweigh a large one.
func contribution(c, totals cube, kind string) float64 {
	if kind != "ratio" {
		return c.act - c.base
	}
	before := totals.baseN / totals.baseD
	return ((c.actN - c.baseN) - before*(c.actD-c.baseD)) / totals.actD
}

// surpriseOf measures how far each element's share moved. A ratio adds the
// movement of its numerator and its denominator.
func surpriseOf(cubes []cube, kind string) map[string]float64 {
	out := map[string]float64{}
	add := func(base, act func(cube) float64) {
		totalBase, totalAct := 0.0, 0.0
		for _, c := range cubes {
			totalBase += math.Abs(base(c))
			totalAct += math.Abs(act(c))
		}
		if totalBase == 0 {
			totalBase = 1
		}
		if totalAct == 0 {
			totalAct = 1
		}
		for _, c := range cubes {
			out[c.label] += jsElem(math.Abs(base(c))/totalBase, math.Abs(act(c))/totalAct)
		}
	}
	if kind == "ratio" {
		add(func(c cube) float64 { return c.baseN }, func(c cube) float64 { return c.actN })
		add(func(c cube) float64 { return c.baseD }, func(c cube) float64 { return c.actD })
		return out
	}
	add(func(c cube) float64 { return c.base }, func(c cube) float64 { return c.act })
	return out
}

func jsElem(p, q float64) float64 {
	if p < 0 {
		p = 0
	}
	if q < 0 {
		q = 0
	}
	m := 0.5 * (p + q)
	return 0.5*kl(p, m) + 0.5*kl(q, m)
}

func kl(a, b float64) float64 {
	if a <= 0 {
		return 0
	}
	if b <= 0 {
		b = 1e-12
	}
	return a * math.Log(a/b)
}

func selectMinimal(candidates []Cause, maxCauses int) ([]Cause, int) {
	removed := 0
	var selected []Cause
	covered := 0.0
	for _, cand := range candidates {
		if len(selected) >= maxCauses || covered >= explainTarget {
			break
		}
		if redundant(cand, selected) {
			removed++
			continue
		}
		// Drop previously selected parents if this child is more specific with similar EP.
		kept := selected[:0]
		for _, prev := range selected {
			if parentOf(prev, cand) && cand.Explanatory >= 0.7*prev.Explanatory {
				removed++
				covered -= prev.Explanatory
				continue
			}
			kept = append(kept, prev)
		}
		selected = kept
		selected = append(selected, cand)
		covered += cand.Explanatory
	}
	sort.SliceStable(selected, func(i, j int) bool {
		if selected[i].Explanatory != selected[j].Explanatory {
			return selected[i].Explanatory > selected[j].Explanatory
		}
		return selected[i].Label < selected[j].Label
	})
	return selected, removed
}

func redundant(cand Cause, selected []Cause) bool {
	for _, prev := range selected {
		if parentOf(cand, prev) && prev.Explanatory >= 0.7*cand.Explanatory {
			return true
		}
		if cand.Label == prev.Label {
			return true
		}
	}
	return false
}

func parentOf(parent, child Cause) bool {
	if parent.Dimensions >= child.Dimensions {
		return false
	}
	for k, v := range parent.Slice {
		if child.Slice[k] != v {
			return false
		}
	}
	return true
}

func dimensionCombos(dims []string, max int) [][]string {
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

func uniqueNonEmpty(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

type pairedColumn struct{ name, base, actual string }

func hasPairs(records []Record, columns []pairedColumn) bool {
	for _, rec := range records {
		complete := true
		for _, col := range columns {
			_, hasBase := rec.Fields[col.base]
			_, hasActual := rec.Fields[col.actual]
			complete = complete && hasBase && hasActual
		}
		if complete {
			return true
		}
	}
	return false
}

// requireNumbers refuses records whose KPI is missing, unknown, or not finite.
// Counting them as zero would look like a real drop.
func requireNumbers(rows []Record, fields []string) error {
	for _, rec := range rows {
		for _, field := range fields {
			if _, ok := toNumber(rec.Fields[field]); !ok {
				return fmt.Errorf("record %s has no numeric %s", rec.ID, field)
			}
		}
	}
	return nil
}

func asFloat(v any) float64 {
	f, _ := toNumber(v)
	return f
}

func toNumber(v any) (float64, bool) {
	var f float64
	var err error
	switch n := v.(type) {
	case float64:
		f = n
	case float32:
		f = float64(n)
	case int:
		f = float64(n)
	case int64:
		f = float64(n)
	case json.Number:
		f, err = n.Float64()
	case string:
		f, err = strconv.ParseFloat(strings.TrimSpace(n), 64)
	default:
		return 0, false
	}
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

func round6(v float64) float64 { return math.Round(v*1e6) / 1e6 }

func min(vals ...int) int {
	m := vals[0]
	for _, v := range vals[1:] {
		if v < m {
			m = v
		}
	}
	return m
}

// ResultMap converts a localization result into a JSON-friendly map.
func (r Result) ResultMap() map[string]any {
	causes := make([]map[string]any, 0, len(r.Causes))
	for _, c := range r.Causes {
		causes = append(causes, map[string]any{
			"slice": c.Slice, "dimensions": c.Dimensions, "contribution": c.Contribution,
			"explanatory_power": c.Explanatory, "surprise": c.Surprise, "baseline": c.Baseline,
			"actual": c.Actual, "support": c.Support, "label": c.Label,
		})
	}
	return map[string]any{
		"causes": causes, "total_baseline": r.TotalBaseline, "total_actual": r.TotalActual,
		"total_delta": r.TotalDelta, "kpi_kind": r.KPIKind, "duplicate_parents_removed": r.DuplicateParent,
		"no_pattern": r.NoPattern,
	}
}
