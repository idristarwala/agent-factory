package causal

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"sort"

	"github.com/idristarwala/agent-factory/internal/regress"
)

// Verdicts of a treatment estimate. An estimate whose main check could not run is
// untested, and never supported.
const (
	Supported   = "supported"
	Refuted     = "refuted"
	Unclear     = "not_significant"
	NotTestable = "untested"
)

const (
	treatmentMethod = "double_machine_learning"
	foldCount       = 5
	minTreatRows    = 40
	maxLevels       = 50
	maxFeatures     = 200
	maxSegments     = 40
	minSegmentRows  = 20
	// minLeft is the least share of the treatment that the confounders may leave.
	// Below it there is no like-for-like comparison to make.
	minLeft = 0.01
)

// TreatmentSpec names the columns. Confounders are columns that move both the
// treatment and the outcome, such as holidays, promotions, season, and store tier.
type TreatmentSpec struct {
	Outcome     string   `json:"outcome"`
	Treatment   string   `json:"treatment"`
	Confounders []string `json:"confounders"`
	// Hold lists columns whose every level is held constant, such as the store, so
	// that only changes within a level count.
	Hold []string `json:"hold,omitempty"`
	// Segments are columns to estimate the effect for separately.
	Segments []string `json:"segments,omitempty"`
	Unit     string   `json:"unit,omitempty"`
	Time     string   `json:"time,omitempty"`
}

// SegmentEffect is the effect for one part of the data.
type SegmentEffect struct {
	Segment  string  `json:"segment"`
	Value    string  `json:"value"`
	Rows     int     `json:"rows"`
	Estimate float64 `json:"estimate"`
	Low      float64 `json:"low"`
	High     float64 `json:"high"`
	// Difference compares this part with all the others.
	Difference float64 `json:"difference_from_rest"`
	// AdjustedP accounts for every part that was compared.
	AdjustedP float64 `json:"adjusted_p_value"`
	Differs   bool    `json:"differs"`
}

// HiddenBias says how strong a confounder that nobody measured would have to be.
// Strengths are shares of the variation left in the treatment and in the outcome.
type HiddenBias struct {
	// ToRemove is the strength that would bring the estimate to zero, and
	// ToDoubt the strength that would make it not significant.
	ToRemove float64 `json:"strength_to_remove"`
	ToDoubt  float64 `json:"strength_to_doubt"`
	// Strongest is the measured confounder that matters most. A hidden one of the
	// same strength would leave an estimate of at least WithAnother.
	Strongest   string   `json:"strongest_measured,omitempty"`
	WithAnother *float64 `json:"estimate_with_another_like_it,omitempty"`
	// Fragile marks an estimate that a hidden cause of 5% of both would put in doubt.
	Fragile bool `json:"fragile"`
}

// TreatmentEffect is an adjusted effect with its checks.
type TreatmentEffect struct {
	Treatment string       `json:"treatment"`
	Outcome   string       `json:"outcome"`
	Method    string       `json:"method"`
	Effect    regress.Coef `json:"effect"`
	// Unadjusted is the plain slope, which shows how much the confounders matter.
	Unadjusted float64         `json:"unadjusted"`
	Segments   []SegmentEffect `json:"segments,omitempty"`
	Checks     []Refutation    `json:"checks"`
	Hidden     HiddenBias      `json:"hidden_bias"`
	// TreatmentLeft is the share of the treatment the confounders do not explain.
	TreatmentLeft float64  `json:"treatment_left"`
	Rows          int      `json:"rows"`
	Skipped       int      `json:"skipped_rows,omitempty"`
	Clusters      int      `json:"clusters"`
	Verdict       string   `json:"verdict"`
	Notes         []string `json:"notes"`
}

// feature is a column of the nuisance models and the confounder it comes from.
type feature struct {
	from  string
	value []float64
}

type treatmentData struct {
	y, t     []float64
	features []feature
	hold     [][]int
	unit     []string
	when     []string
	kept     []map[string]any
	skipped  int
}

// EstimateTreatment estimates what one more unit of a treatment does to an
// outcome. It predicts both from the confounders on rows it did not fit, and
// relates what is left. It then tries to refute the answer.
func EstimateTreatment(ctx context.Context, rows []map[string]any, spec TreatmentSpec) (TreatmentEffect, error) {
	d, err := readTreatment(rows, spec)
	if err != nil {
		return TreatmentEffect{}, err
	}
	out := TreatmentEffect{Treatment: spec.Treatment, Outcome: spec.Outcome, Method: treatmentMethod, Rows: len(d.y), Skipped: d.skipped, Notes: []string{}, Checks: []Refutation{}}
	out.Unadjusted = slopeOf(centered(d.t), centered(d.y))
	// The rows of one unit stay together, so that no fold is predicted from its own unit.
	folds := foldsFor(d.unit, len(d.y))
	cols := [][]float64{d.y, d.t}
	for _, f := range d.features {
		cols = append(cols, f.value)
	}
	spread := sumSquares(centered(d.t))
	if err := regress.HoldConstant(ctx, cols, d.hold); err != nil {
		return TreatmentEffect{}, err
	}
	if sumSquares(d.t) < minLeft*spread {
		return TreatmentEffect{}, fmt.Errorf("%s does not vary once %v is held constant, so its effect cannot be seen", spec.Treatment, spec.Hold)
	}
	ry, rt, err := residuals(ctx, d, folds, "")
	if err != nil {
		return TreatmentEffect{}, err
	}
	out.TreatmentLeft = round6(math.Min(1, sumSquares(rt)/sumSquares(d.t)))
	if out.TreatmentLeft < minLeft {
		return TreatmentEffect{}, fmt.Errorf("the confounders explain nearly all of %s, so there is nothing to compare", spec.Treatment)
	}
	levels := 1
	for _, codes := range d.hold {
		levels += distinct(codes) - 1
	}
	s := stage{y: ry, clusters: clustersFor(rt, d, &out.Notes), lost: levels}
	fit, err := s.slopes(ctx, []string{spec.Treatment}, [][]float64{rt})
	if err != nil {
		return TreatmentEffect{}, err
	}
	out.Effect, out.Clusters = fit[0], distinct(s.clusters)
	if len(spec.Confounders) == 0 && len(spec.Hold) == 0 {
		out.Notes = append(out.Notes, "no confounder was given, so this is a plain comparison")
	}
	if out.Segments, err = segmentEffects(ctx, d, s, rt, spec.Segments, &out.Notes); err != nil {
		return TreatmentEffect{}, err
	}
	if out.Hidden, err = hiddenBias(ctx, d, folds, ry, rt, out.Effect, levels); err != nil {
		return TreatmentEffect{}, err
	}
	timed, err := refute(ctx, d, s, rt, spec.Segments, &out)
	if err != nil {
		return TreatmentEffect{}, err
	}
	out.Verdict = verdict(out, timed)
	return out, nil
}

func verdict(out TreatmentEffect, timed bool) string {
	for _, c := range out.Checks {
		if !c.Passed && c.Kind != "shuffled_placebo" {
			return Refuted
		}
	}
	for _, c := range out.Checks {
		if !c.Passed {
			return Unclear
		}
	}
	switch {
	case out.Effect.PValue > DefaultAlpha:
		return Unclear
	case !timed:
		return NotTestable
	}
	return Supported
}

func readTreatment(rows []map[string]any, spec TreatmentSpec) (treatmentData, error) {
	var d treatmentData
	if spec.Outcome == "" || spec.Treatment == "" || spec.Outcome == spec.Treatment {
		return d, fmt.Errorf("outcome and treatment must name two columns")
	}
	used := map[string]bool{spec.Outcome: true, spec.Treatment: true}
	for _, name := range append(append([]string{}, spec.Confounders...), spec.Hold...) {
		if name == "" || used[name] {
			return d, fmt.Errorf("%q is used twice or has no name: a confounder must be another column", name)
		}
		used[name] = true
	}
	for _, row := range rows {
		y, okY := number(row[spec.Outcome])
		t, okT := number(row[spec.Treatment])
		whole := okY && okT
		for name := range used {
			whole = whole && text(row[name]) != ""
		}
		if spec.Unit != "" {
			whole = whole && text(row[spec.Unit]) != ""
		}
		if spec.Time != "" {
			whole = whole && text(row[spec.Time]) != ""
		}
		if !whole {
			d.skipped++
			continue
		}
		d.y, d.t, d.kept = append(d.y, y), append(d.t, t), append(d.kept, row)
		if spec.Unit != "" {
			d.unit = append(d.unit, text(row[spec.Unit]))
		}
		if spec.Time != "" {
			d.when = append(d.when, text(row[spec.Time]))
		}
	}
	switch n := len(d.y); {
	case n < minTreatRows:
		return d, fmt.Errorf("%d usable rows are too few: at least %d are needed", n, minTreatRows)
	case n > regress.MaxRows/5:
		return d, fmt.Errorf("%d rows are over the limit of %d: aggregate them first", n, regress.MaxRows/5)
	}
	if sumSquares(centered(d.t)) == 0 || sumSquares(centered(d.y)) == 0 {
		return d, fmt.Errorf("the treatment and the outcome must both vary")
	}
	for _, name := range spec.Hold {
		codes, seen := make([]int, len(d.kept)), map[string]int{}
		for i, row := range d.kept {
			codes[i] = codeOf(seen, text(row[name]))
		}
		d.hold = append(d.hold, codes)
	}
	return d, d.expand(spec.Confounders)
}

// expand gives the nuisance models room for curves and joint effects: bends at the
// quartiles of each number, products of numbers, and a column for each category.
func (d *treatmentData) expand(confounders []string) error {
	var numeric []feature
	for _, name := range confounders {
		values, isNumber := make([]float64, len(d.kept)), true
		levels := map[string]int{}
		for i, row := range d.kept {
			v, ok := number(row[name])
			values[i], isNumber = v, isNumber && ok
			if len(levels) <= maxLevels {
				codeOf(levels, text(row[name]))
			}
		}
		// A number with few levels, such as a month, need not act in a straight line.
		if !isNumber && len(levels) > maxLevels {
			return fmt.Errorf("%s has more than %d categories: pass it in hold", name, maxLevels)
		}
		if len(levels) < 2 {
			return fmt.Errorf("the confounder %s does not vary", name)
		}
		if !isNumber || len(levels) <= 12 {
			first := true
			for _, level := range sortedKeys(levels) {
				if first { // the first level is the baseline
					first = false
					continue
				}
				col := make([]float64, len(d.kept))
				for i, row := range d.kept {
					if text(row[name]) == level {
						col[i] = 1
					}
				}
				d.features = append(d.features, feature{name, col})
			}
			if !isNumber {
				continue
			}
		}
		z := standardized(values)
		if len(levels) > 12 {
			d.features = append(d.features, feature{name, z})
			sorted := append([]float64{}, z...)
			sort.Float64s(sorted)
			for _, q := range []float64{0.25, 0.5, 0.75} {
				knot, col := sorted[int(q*float64(len(sorted)-1))], make([]float64, len(z))
				for i, v := range z {
					col[i] = math.Max(0, v-knot)
				}
				d.features = append(d.features, feature{name, col})
			}
		}
		numeric = append(numeric, feature{name, z})
	}
	for a := range numeric {
		for b := a + 1; b < len(numeric) && len(numeric) <= 8; b++ {
			col := make([]float64, len(d.kept))
			for i := range col {
				col[i] = numeric[a].value[i] * numeric[b].value[i]
			}
			// The product belongs to both, so leaving either one out removes it.
			d.features = append(d.features, feature{numeric[a].from + "\x00" + numeric[b].from, col})
		}
	}
	if len(d.features) > maxFeatures {
		return fmt.Errorf("the confounders need %d columns and the limit is %d: pass the larger ones in hold", len(d.features), maxFeatures)
	}
	if len(d.features)*4 > len(d.y) {
		return fmt.Errorf("%d rows are too few for these confounders", len(d.y))
	}
	return nil
}

// residuals predicts the outcome and the treatment in each fold from the other
// folds, and returns what is left. Without leaves one confounder out.
func residuals(ctx context.Context, d treatmentData, folds []int, without string) (ry, rt []float64, err error) {
	var cols [][]float64
	for _, f := range d.features {
		if without == "" || !comesFrom(f.from, without) {
			cols = append(cols, f.value)
		}
	}
	p := len(cols) + 1
	type sums struct {
		xx     [][]float64
		xy, xt []float64
	}
	blank := func() sums {
		s := sums{xy: make([]float64, p), xt: make([]float64, p)}
		for i := 0; i < p; i++ {
			s.xx = append(s.xx, make([]float64, p))
		}
		return s
	}
	all, parts := blank(), make([]sums, foldCount)
	for k := range parts {
		parts[k] = blank()
	}
	line := make([]float64, p)
	read := func(i int) {
		line[0] = 1
		for j, c := range cols {
			line[j+1] = c[i]
		}
	}
	for i := range d.y {
		if i%1024 == 0 && ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		read(i)
		s := parts[folds[i]]
		for a := 0; a < p; a++ {
			for b := a; b < p; b++ {
				s.xx[a][b] += line[a] * line[b]
			}
			s.xy[a] += line[a] * d.y[i]
			s.xt[a] += line[a] * d.t[i]
		}
	}
	for _, s := range parts {
		for a := 0; a < p; a++ {
			for b := a; b < p; b++ {
				all.xx[a][b] += s.xx[a][b]
			}
			all.xy[a] += s.xy[a]
			all.xt[a] += s.xt[a]
		}
	}
	ry, rt = make([]float64, len(d.y)), make([]float64, len(d.y))
	for k, s := range parts {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		m := blank()
		for a := 0; a < p; a++ {
			for b := a; b < p; b++ {
				m.xx[a][b] = all.xx[a][b] - s.xx[a][b]
				m.xx[b][a] = m.xx[a][b]
			}
			m.xy[a], m.xt[a] = all.xy[a]-s.xy[a], all.xt[a]-s.xt[a]
		}
		for a := 1; a < p; a++ {
			// A touch of ridge keeps repeated columns from blowing up.
			m.xx[a][a] += 1e-6*m.xx[a][a] + 1e-9
		}
		by, bt := solve(m.xx, m.xy), solve(m.xx, m.xt)
		for i := range d.y {
			if folds[i] != k {
				continue
			}
			read(i)
			ry[i], rt[i] = d.y[i], d.t[i]
			for a, v := range line {
				ry[i] -= by[a] * v
				rt[i] -= bt[a] * v
			}
		}
	}
	return ry, rt, nil
}

func comesFrom(from, name string) bool {
	for start, i := 0, 0; i <= len(from); i++ {
		if i == len(from) || from[i] == 0 {
			if from[start:i] == name {
				return true
			}
			start = i + 1
		}
	}
	return false
}

// stage relates residuals with errors that are robust within clusters.
type stage struct {
	y        []float64
	clusters []int
	lost     int // degrees of freedom already spent on the held levels
}

func (s stage) slopes(ctx context.Context, names []string, cols [][]float64) ([]regress.Coef, error) {
	x := make([][]float64, len(s.y))
	for i := range x {
		x[i] = make([]float64, len(cols))
		for j, c := range cols {
			x[i][j] = c[i]
		}
	}
	n := float64(len(s.y))
	free := n - float64(s.lost+len(cols))
	if free < 10 {
		return nil, fmt.Errorf("too few rows are left after the held columns")
	}
	fit, err := regress.Run(ctx, regress.Data{Names: names, X: x, Y: s.y, Cluster: s.clusters}, regress.Options{})
	if err != nil {
		return nil, err
	}
	df := free
	if s.clusters != nil {
		df = math.Min(df, float64(fit.Clusters-1))
	}
	out := make([]regress.Coef, 0, len(names))
	for _, name := range names {
		c, ok := fit.Coef(name)
		if !ok {
			return nil, fmt.Errorf("%s cannot be told apart from the other columns", name)
		}
		c.SE *= math.Sqrt(n / free)
		wide := regress.TQuantile(0.975, df) * c.SE
		c.Low, c.High = c.Estimate-wide, c.Estimate+wide
		c.PValue = 1
		if c.SE > 0 {
			c.PValue = regress.TTwoSided(c.Estimate/c.SE, df)
		}
		out = append(out, c)
	}
	return out, nil
}

// clustersFor groups rows by the level at which the treatment was given. A
// promotion that starts everywhere in one week is one event for that week, however
// many stores take part.
func clustersFor(rt []float64, d treatmentData, notes *[]string) []int {
	units, periods := codes(d.unit), codes(d.when)
	shared := 0.0
	if periods != nil {
		sum, n := map[int]float64{}, map[int]float64{}
		for i, v := range rt {
			sum[periods[i]] += v
			n[periods[i]]++
		}
		between := 0.0
		for k := range sum {
			between += sum[k] * sum[k] / n[k]
		}
		shared = between / sumSquares(rt)
	}
	pick, name := units, "units"
	if shared > 0.5 && float64(distinct(periods)) < 0.5*float64(len(rt)) {
		pick, name = periods, "periods"
		*notes = append(*notes, "the treatment moves mostly by period, so each period counts as one observation")
	}
	if pick != nil && distinct(pick) < 2 {
		pick = nil
	}
	switch {
	case pick == nil:
		*notes = append(*notes, "no unit with repeated rows was given, so the interval takes the rows as unrelated")
	case distinct(pick) < 10:
		*notes = append(*notes, fmt.Sprintf("there are only %d %s, so the interval is rough", distinct(pick), name))
	}
	if pick == nil {
		pick = make([]int, len(rt))
		for i := range pick {
			pick[i] = i
		}
	}
	return pick
}

func segmentEffects(ctx context.Context, d treatmentData, s stage, rt []float64, segments []string, notes *[]string) ([]SegmentEffect, error) {
	var out []SegmentEffect
	for _, name := range segments {
		labels := segmentLabels(d.kept, name)
		levels := map[string]int{}
		for _, l := range labels {
			levels[l]++
		}
		delete(levels, "")
		if len(levels) < 2 || len(levels) > maxSegments {
			return nil, fmt.Errorf("the segment %s needs 2 to %d values and has %d", name, maxSegments, len(levels))
		}
		for _, level := range sortedKeys(levels) {
			in, rest := make([]float64, len(rt)), make([]float64, len(rt))
			inside := 0.0
			for i, v := range rt {
				if labels[i] == level {
					in[i] = v
					inside += v * v
				} else {
					rest[i] = v
				}
			}
			if levels[level] < minSegmentRows || inside < 1e-6*sumSquares(rt) || inside > (1-1e-6)*sumSquares(rt) {
				*notes = append(*notes, fmt.Sprintf("%s %s has too little data for an effect of its own", name, level))
				continue
			}
			own, err := s.slopes(ctx, []string{"in", "rest"}, [][]float64{in, rest})
			if err != nil {
				return nil, err
			}
			apart, err := s.slopes(ctx, []string{"all", "difference"}, [][]float64{rt, in})
			if err != nil {
				return nil, err
			}
			out = append(out, SegmentEffect{Segment: name, Value: level, Rows: levels[level], Estimate: own[0].Estimate, Low: own[0].Low, High: own[0].High, Difference: apart[1].Estimate, AdjustedP: apart[1].PValue})
		}
	}
	raw := make([]float64, len(out))
	for i, e := range out {
		raw[i] = e.AdjustedP
	}
	for i, p := range holm(raw) {
		out[i].AdjustedP, out[i].Differs = p, p <= DefaultAlpha
	}
	return out, nil
}

// segmentLabels groups a number with many values into low, middle, and high.
func segmentLabels(rows []map[string]any, name string) []string {
	out, values, seen, isNumber := make([]string, len(rows)), []float64{}, map[string]bool{}, true
	for i, row := range rows {
		out[i] = text(row[name])
		if out[i] == "" {
			continue
		}
		seen[out[i]] = true
		v, ok := number(row[name])
		isNumber = isNumber && ok
		values = append(values, v)
	}
	if !isNumber || len(seen) <= 12 {
		return out
	}
	sort.Float64s(values)
	low, high := values[len(values)/3], values[2*len(values)/3]
	for i, row := range rows {
		v, ok := number(row[name])
		switch {
		case !ok:
			out[i] = ""
		case v < low:
			out[i] = fmt.Sprintf("below %g", low)
		case v < high:
			out[i] = fmt.Sprintf("%g to %g", low, high)
		default:
			out[i] = fmt.Sprintf("%g and above", high)
		}
	}
	return out
}

// holm adjusts p-values for the number of comparisons.
func holm(p []float64) []float64 {
	order := make([]int, len(p))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool { return p[order[a]] < p[order[b]] })
	out, worst := make([]float64, len(p)), 0.0
	for rank, i := range order {
		worst = math.Max(worst, math.Min(1, p[i]*float64(len(p)-rank)))
		out[i] = worst
	}
	return out
}

// foldsFor deals whole units into folds, or rows when there are too few units.
func foldsFor(units []string, n int) []int {
	out, at := make([]int, n), codes(units)
	if at == nil || distinct(at) < foldCount {
		at = make([]int, n)
		for i := range at {
			at[i] = i
		}
	}
	deal := rand.New(rand.NewSource(1)).Perm(distinct(at))
	for i, k := range at {
		out[i] = deal[k] % foldCount
	}
	return out
}

func codes(labels []string) []int {
	if labels == nil {
		return nil
	}
	out, seen := make([]int, len(labels)), map[string]int{}
	for i, l := range labels {
		out[i] = codeOf(seen, l)
	}
	return out
}

func codeOf(seen map[string]int, name string) int {
	at, ok := seen[name]
	if !ok {
		at = len(seen)
		seen[name] = at
	}
	return at
}

func distinct(codes []int) int {
	seen := map[int]bool{}
	for _, c := range codes {
		seen[c] = true
	}
	return len(seen)
}

func sortedKeys(m map[string]int) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func standardized(v []float64) []float64 {
	out := centered(v)
	if sd := math.Sqrt(sumSquares(out) / float64(len(v))); sd > 0 {
		for i := range out {
			out[i] /= sd
		}
	}
	return out
}

func sumSquares(v []float64) float64 {
	sum := 0.0
	for _, x := range v {
		sum += x * x
	}
	return sum
}

func slopeOf(x, y []float64) float64 {
	sum := 0.0
	for i := range x {
		sum += x[i] * y[i]
	}
	if total := sumSquares(x); total > 0 {
		return sum / total
	}
	return 0
}

func clip(v, low, high float64) float64 {
	if math.IsNaN(v) {
		return low
	}
	return math.Min(high, math.Max(low, v))
}
