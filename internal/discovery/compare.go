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

	"github.com/idristarwala/agent-factory/internal/economics"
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
	// maxCompareColumns and maxCompareCombos bound how many columns, and how many
	// combinations of them, one comparison searches. maxCompareWork bounds the
	// rows read for the combinations.
	maxCompareColumns = 32
	maxCompareCombos  = 256
	maxCompareWork    = 100_000_000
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
	// Valuer ranks the slices by the money at stake before MaxSlices applies.
	Valuer *economics.Valuer `json:"-"`
}

// Slice is one exact group definition.
type Slice struct {
	Dimensions map[string]any `json:"dimensions"`
	Label      string         `json:"label"`
}

// Candidate is one ranked comparison result.
type Candidate struct {
	Slice       Slice          `json:"slice"`
	Scope       map[string]any `json:"scope"`
	Support     int            `json:"support"`
	RestSupport int            `json:"rest_support"`
	MeasureMean *float64       `json:"measure_mean,omitempty"`
	RestMean    *float64       `json:"rest_mean,omitempty"`
	EffectSize  float64        `json:"effect_size"`
	Rate        *float64       `json:"rate,omitempty"`
	RestRate    *float64       `json:"rest_rate,omitempty"`
	PValue      float64        `json:"p_value"`
	// OutcomeLevel is the value the rates count when the outcome is not yes or no.
	OutcomeLevel     string            `json:"outcome_level,omitempty"`
	Distribution     map[string]int    `json:"distribution,omitempty"`
	RestDistribution map[string]int    `json:"rest_distribution,omitempty"`
	SupportingIDs    []string          `json:"supporting_ids"`
	ContradictingIDs []string          `json:"contradicting_ids"`
	Missing          int               `json:"missing"`
	TypeMismatch     int               `json:"type_mismatch"`
	Mechanism        string            `json:"mechanism"`
	Trend            string            `json:"trend,omitempty"`
	Correlation      *float64          `json:"correlation,omitempty"`
	Impact           *economics.Impact `json:"impact,omitempty"`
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
	var warnings []string
	dims := uniqueNonEmpty(opt.GroupBy)
	if len(dims) == 0 {
		dims = inferDimensions(records, opt)
	}
	if len(dims) > maxCompareColumns {
		warnings = append(warnings, fmt.Sprintf("%d of %d columns were not compared", len(dims)-maxCompareColumns, len(dims)))
		dims = dims[:maxCompareColumns]
	}
	combos, all := dimensionCombos(dims, opt.MaxDimensions)
	cmp := newComparison(records, dims, opt, &quality)
	var candidates []Candidate
	tried, tooMany := 0, []string{}
	for _, combo := range combos {
		if cmp.work > maxCompareWork {
			break
		}
		tried++
		got, ok := cmp.combo(combo)
		if !ok {
			tooMany = append(tooMany, strings.Join(combo, "+"))
			continue
		}
		candidates = append(candidates, got...)
	}
	if tried < all {
		warnings = append(warnings, fmt.Sprintf("%d of %d column combinations were compared", tried, all))
	}
	if len(tooMany) > 0 {
		if len(tooMany) == len(combos) {
			return Result{}, fmt.Errorf("grouping exceeded bounded dimension cardinality")
		}
		warnings = append(warnings, "too many distinct values to compare: "+strings.Join(tooMany, ", "))
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if by := economics.Compare(candidates[i].Impact, candidates[j].Impact); by != 0 {
			return by < 0
		}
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
		warnings = append([]string{fmt.Sprintf("comparison capped at %d records", hardMaxRecords)}, warnings...)
	}
	out.Truncated = len(records) >= hardMaxRecords || tried < all || len(opt.GroupBy) > maxCompareColumns
	out.Warning = strings.Join(warnings, "; ")
	return out, nil
}

func inferDimensions(records []Record, opt Options) []string {
	counts := map[string]map[string]int{}
	numeric := map[string]int{}
	timed := map[string]int{}
	for _, rec := range records {
		for key, value := range rec.Fields {
			if key == opt.Measure || key == opt.Outcome || key == "id" {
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
	} else if len(timed) > 0 {
		// The fullest time column, and the first by name when several are full.
		best := ""
		for key, n := range timed {
			if best == "" || n > timed[best] || n == timed[best] && key < best {
				best = key
			}
		}
		dims = append(dims, best)
	}
	if len(dims) == 0 {
		for key := range numeric {
			dims = append(dims, key)
		}
		sort.Strings(dims)
	}
	return dims
}

// dimensionCombos lists the column combinations to compare, every single column
// first, then pairs, and so on. It also returns how many there are in full.
func dimensionCombos(dims []string, most int) ([][]string, int) {
	var out [][]string
	all := 0
	for size := 1; size <= min(most, len(dims)); size++ {
		count := 1
		for i := 0; i < size; i++ {
			count = count * (len(dims) - i) / (i + 1)
		}
		all += count
		var walk func(start int, cur []string)
		walk = func(start int, cur []string) {
			if len(out) >= maxCompareCombos {
				return
			}
			if len(cur) == size {
				out = append(out, append([]string{}, cur...))
				return
			}
			for i := start; i < len(dims); i++ {
				walk(i+1, append(cur, dims[i]))
			}
		}
		walk(0, nil)
	}
	return out, all
}

// comparison holds each column read once, so that a search over many slices does
// not parse the same cells again for every slice.
type comparison struct {
	records []Record
	opt     Options
	quality *Quality
	buckets map[string][]bucket
	measure column
	outcome column
	// levels are the values of an outcome that is not yes or no.
	levels []string
	work   int
	// rows are the fields of the records, for the valuer.
	rows []map[string]any
}

type bucket struct {
	value any
	label string
	state cellState
}

type cellState int8

const (
	cellRead cellState = iota
	cellMissing
	cellMismatch
)

// column is one numeric or yes-or-no column, by record.
type column struct {
	name   string
	values []float64
	states []cellState
	text   []string
}

func newComparison(records []Record, dims []string, opt Options, quality *Quality) *comparison {
	c := &comparison{records: records, opt: opt, quality: quality, buckets: map[string][]bucket{}}
	for _, dim := range dims {
		c.buckets[dim] = bucketColumn(records, dim, opt)
	}
	if opt.Measure != "" {
		c.measure = readColumn(records, opt.Measure, asFloat)
	}
	if opt.Outcome == "" {
		return c
	}
	yes, numeric, seen := true, true, map[string]bool{}
	for _, rec := range records {
		raw := rec.Fields[opt.Outcome]
		if raw == nil {
			continue
		}
		text := strings.TrimSpace(fmt.Sprint(raw))
		if len(seen) <= DefaultMaxGroupValues {
			seen[text] = true
		}
		if _, ok := truthy(raw); !ok {
			yes = false
		}
		if n, ok := asFloat(raw); ok {
			yes = yes && (n == 0 || n == 1)
		} else {
			numeric = false
		}
	}
	switch {
	case yes || len(seen) == 0:
		c.outcome = readColumn(records, opt.Outcome, func(v any) (float64, bool) {
			hit, ok := truthy(v)
			if hit {
				return 1, ok
			}
			return 0, ok
		})
	case numeric || len(seen) > DefaultMaxGroupValues:
		// An amount is not a rate. Compare its average.
		if c.measure.name == "" {
			c.measure = readColumn(records, opt.Outcome, asFloat)
		}
	default:
		c.outcome = readColumn(records, opt.Outcome, func(any) (float64, bool) { return 0, true })
		for level := range seen {
			c.levels = append(c.levels, level)
		}
		sort.Strings(c.levels)
	}
	return c
}

func readColumn(records []Record, name string, read func(any) (float64, bool)) column {
	c := column{name: name, values: make([]float64, len(records)), states: make([]cellState, len(records)), text: make([]string, len(records))}
	for i, rec := range records {
		raw, ok := rec.Fields[name]
		if !ok || raw == nil {
			c.states[i] = cellMissing
			continue
		}
		c.text[i] = strings.TrimSpace(fmt.Sprint(raw))
		if c.values[i], ok = read(raw); !ok {
			c.states[i] = cellMismatch
		}
	}
	return c
}

// combo scores every group of one column combination. It is not ok when the
// columns have too many distinct values to compare.
func (c *comparison) combo(dims []string) ([]Candidate, bool) {
	groups, labels, order := map[string][]int{}, map[string]map[string]any{}, []string{}
	missing, mismatch := map[string]int{}, map[string]int{}
rows:
	for i := range c.records {
		parts := make([]string, 0, len(dims))
		for _, dim := range dims {
			cell := c.buckets[dim][i]
			switch cell.state {
			case cellMissing:
				missing[dim]++
				continue rows
			case cellMismatch:
				mismatch[dim]++
				continue rows
			}
			parts = append(parts, cell.label)
		}
		key := strings.Join(parts, "|")
		if groups[key] == nil {
			order = append(order, key)
			if len(order) > DefaultMaxGroupValues*DefaultMaxGroupValues {
				return nil, false
			}
			labels[key] = map[string]any{}
			for _, dim := range dims {
				labels[key][dim] = c.buckets[dim][i].value
			}
		}
		groups[key] = append(groups[key], i)
	}
	for dim, n := range missing {
		c.quality.Missing[dim] += n
	}
	for dim, n := range mismatch {
		c.quality.TypeMismatch[dim] += n
	}
	var out []Candidate
	for _, key := range order {
		if len(groups[key]) < c.opt.MinSupport {
			continue
		}
		c.work += len(c.records)
		if cand, ok := c.score(key, labels[key], groups[key]); ok {
			out = append(out, cand)
		}
	}
	return out, true
}

func (c *comparison) score(key string, dims map[string]any, members []int) (Candidate, bool) {
	inside := make([]bool, len(c.records))
	for _, i := range members {
		inside[i] = true
	}
	cand := Candidate{
		Slice:            Slice{Dimensions: dims, Label: key},
		Scope:            SliceScope(dims),
		Support:          len(members),
		RestSupport:      len(c.records) - len(members),
		SupportingIDs:    []string{},
		ContradictingIDs: []string{},
		PValue:           1,
	}
	if c.measure.name != "" && !c.scoreMeasure(&cand, members, inside) && c.outcome.name == "" {
		return cand, false
	}
	if c.outcome.name != "" {
		c.scoreOutcome(&cand, members, inside)
	}
	if c.measure.name == "" && c.outcome.name == "" {
		return cand, false
	}
	cand.Mechanism = mechanismText(cand, c.measure.name, c.opt)
	cand.Impact = c.weigh(dims, inside)
	if c.opt.TimeField != "" {
		rows := make([]Record, 0, len(members))
		for _, i := range members {
			rows = append(rows, c.records[i])
		}
		cand.Trend = trendLabel(rows, c.opt.TimeField, c.measure.name)
	}
	if c.measure.name != "" && c.outcome.name != "" && len(c.levels) == 0 {
		var xs, ys []float64
		for _, i := range members {
			if c.measure.states[i] == cellRead && c.outcome.states[i] == cellRead {
				xs, ys = append(xs, c.measure.values[i]), append(ys, c.outcome.values[i])
			}
		}
		if corr, ok := pearson(xs, ys); ok {
			cand.Correlation = &corr
		}
	}
	return cand, math.Abs(cand.EffectSize) >= 0.15
}

// weigh says what the difference between a slice and the rest is worth.
func (c *comparison) weigh(dims map[string]any, inside []bool) *economics.Impact {
	if c.opt.Valuer == nil {
		return nil
	}
	if c.rows == nil {
		c.rows = make([]map[string]any, len(c.records))
		for i, rec := range c.records {
			c.rows[i] = rec.Fields
		}
	}
	return c.opt.Valuer.Estimate(c.rows, first(c.measure.name, c.opt.Outcome), dims, func(i int) economics.Side {
		if inside[i] {
			return economics.SideAffected
		}
		return economics.SideBaseline
	})
}

// scoreMeasure compares averages. It is not ok when the slice has no readings.
func (c *comparison) scoreMeasure(cand *Candidate, members []int, inside []bool) bool {
	in, rest := []float64{}, []float64{}
	for i, state := range c.measure.states {
		switch {
		case state == cellMissing:
			cand.Missing++
			if inside[i] {
				c.quality.Missing[c.measure.name]++
			}
		case state == cellMismatch:
			cand.TypeMismatch++
			if inside[i] {
				c.quality.TypeMismatch[c.measure.name]++
			}
		case inside[i]:
			in = append(in, c.measure.values[i])
		default:
			rest = append(rest, c.measure.values[i])
		}
	}
	if len(in) == 0 {
		return false
	}
	inMean := mean(in)
	cand.MeasureMean = &inMean
	if len(rest) > 0 {
		restMean := mean(rest)
		cand.RestMean = &restMean
		pooled := stdev(append(append([]float64{}, in...), rest...))
		switch {
		case pooled != 0:
			cand.EffectSize = (inMean - restMean) / pooled
		case inMean > restMean:
			cand.EffectSize = 1
		case inMean < restMean:
			cand.EffectSize = -1
		}
	}
	for _, i := range members {
		if c.measure.states[i] != cellRead {
			continue
		}
		v := c.measure.values[i]
		if cand.RestMean != nil && math.Abs(v-*cand.RestMean) < math.Abs(v-inMean) {
			cand.ContradictingIDs = appendID(cand.ContradictingIDs, c.records[i].ID)
		} else {
			cand.SupportingIDs = appendID(cand.SupportingIDs, c.records[i].ID)
		}
	}
	cand.PValue = learning.ContinuousTwoSamplePValue(in, rest)
	return true
}

// scoreOutcome compares how often the outcome happens. For an outcome with
// several values it picks the value whose share differs most clearly, and the
// p-value pays for having tried them all.
func (c *comparison) scoreOutcome(cand *Candidate, members []int, inside []bool) {
	inN, restN := 0, 0
	for i, state := range c.outcome.states {
		switch {
		case state == cellMissing:
			cand.Missing++
		case state == cellMismatch:
			cand.TypeMismatch++
		case inside[i]:
			inN++
		default:
			restN++
		}
	}
	hit := func(i int, level string) bool {
		if len(c.levels) == 0 {
			return c.outcome.values[i] != 0
		}
		return c.outcome.text[i] == level
	}
	levels := c.levels
	if len(levels) == 0 {
		levels = []string{""}
	}
	picked := false
	for _, level := range levels {
		inHits, restHits := 0, 0
		for i, state := range c.outcome.states {
			if state != cellRead || !hit(i, level) {
				continue
			}
			if inside[i] {
				inHits++
			} else {
				restHits++
			}
		}
		p := math.Min(1, learning.RateDifferencePValue(inHits, inN, restHits, restN)*float64(len(levels)))
		if picked && p >= cand.PValue {
			continue
		}
		picked = true
		rate, restRate := share(inHits, inN), share(restHits, restN)
		cand.PValue, cand.OutcomeLevel = p, level
		cand.Rate, cand.RestRate, cand.EffectSize = &rate, &restRate, rate-restRate
	}
	cand.SupportingIDs, cand.ContradictingIDs = []string{}, []string{}
	for _, i := range members {
		if c.outcome.states[i] != cellRead {
			continue
		}
		if hit(i, cand.OutcomeLevel) {
			cand.SupportingIDs = appendID(cand.SupportingIDs, c.records[i].ID)
		} else {
			cand.ContradictingIDs = appendID(cand.ContradictingIDs, c.records[i].ID)
		}
	}
	if c.measure.name == "" {
		cand.Distribution, cand.RestDistribution = map[string]int{}, map[string]int{}
		for i, state := range c.outcome.states {
			text := c.outcome.text[i]
			if state == cellMissing {
				text = "__missing__"
			}
			if inside[i] {
				cand.Distribution[text]++
			} else {
				cand.RestDistribution[text]++
			}
		}
	}
}

func share(hits, n int) float64 {
	if n == 0 {
		return 0
	}
	return float64(hits) / float64(n)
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

// bucketColumn names the group each record falls in for one column. Numbers with
// many values are split into equal bands.
func bucketColumn(records []Record, dim string, opt Options) []bucket {
	lo, hi := math.Inf(1), math.Inf(-1)
	distinct, categorical := map[string]bool{}, false
	for _, rec := range records {
		raw := rec.Fields[dim]
		if raw == nil {
			continue
		}
		n, ok := asFloat(raw)
		if !ok {
			categorical = true
			continue
		}
		lo, hi = math.Min(lo, n), math.Max(hi, n)
		if len(distinct) <= DefaultNumericBands {
			distinct[fmt.Sprint(raw)] = true
		}
	}
	categorical = categorical || len(distinct) <= DefaultNumericBands
	out := make([]bucket, len(records))
	for i, rec := range records {
		raw, ok := rec.Fields[dim]
		if !ok || raw == nil {
			out[i].state = cellMissing
			continue
		}
		value := any(fmt.Sprint(raw))
		if at, isTime := asTime(raw); isTime {
			value = timeBucket(at, opt.TimeBucket)
		} else if _, nested := raw.(map[string]any); nested || dim == opt.TimeField {
			out[i].state = cellMismatch
			continue
		} else if _, list := raw.([]any); list {
			out[i].state = cellMismatch
			continue
		} else if n, number := asFloat(raw); number && !categorical {
			value = numericBand(n, lo, hi, opt.NumericBands)
		}
		out[i].value, out[i].label = value, dim+"="+fmt.Sprint(value)
	}
	return out
}

func numericBand(n, lo, hi float64, bands int) string {
	width := (hi - lo) / float64(bands)
	idx := min(max(int((n-lo)/width), 0), bands-1)
	from := lo + float64(idx)*width
	return fmt.Sprintf("band:[%g,%g]", from, from+width)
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
		name := opt.Outcome
		if cand.OutcomeLevel != "" {
			name += "=" + cand.OutcomeLevel
		}
		return fmt.Sprintf(sliceSentence+"%s has %s rate %.3f versus %.3f elsewhere", slice, name, *cand.Rate, *cand.RestRate)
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

func appendID(ids []string, id string) []string {
	if id == "" || len(ids) >= DefaultExampleRecords {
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
