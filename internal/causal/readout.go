package causal

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/idristarwala/agent-factory/internal/regress"
)

// Verdicts of a readout. An invalid one failed its own check, and an unchecked one
// had too little history to run it.
const (
	Raised       = "raised"
	Lowered      = "lowered"
	Inconclusive = "inconclusive"
	Invalid      = "invalid"
)

// ReadoutSpec says which rows belong to which arm, and when the test ran.
type ReadoutSpec struct {
	Kind    string `json:"kind"`
	Outcome string `json:"outcome"`
	Unit    string `json:"unit"`
	Time    string `json:"time"`
	// Group is a column that says treatment or control. For a switchback it says so
	// for each period. Treated lists the treated units instead.
	Group   string   `json:"group,omitempty"`
	Treated []string `json:"treated,omitempty"`
	// Pair is the column of the matched pair, when the design had pairs.
	Pair string `json:"pair,omitempty"`
	// Region reads whole regions as units, for geo_split.
	Region string `json:"region,omitempty"`
	// Start and End are the first and last periods of the test.
	Start   string `json:"start"`
	End     string `json:"end"`
	Washout int    `json:"washout,omitempty"`
}

// Readout is the measured lift with its interval.
type Readout struct {
	Kind string       `json:"kind"`
	Lift regress.Coef `json:"lift"`
	// Percent is the lift as a share of Counterfactual, which is what the treated
	// units would have shown without the treatment.
	Percent        *float64 `json:"lift_percent,omitempty"`
	PercentLow     *float64 `json:"lift_percent_low,omitempty"`
	PercentHigh    *float64 `json:"lift_percent_high,omitempty"`
	Counterfactual float64  `json:"counterfactual"`
	TreatedPre     *float64 `json:"treated_before,omitempty"`
	TreatedPost    float64  `json:"treated_during"`
	ControlPre     *float64 `json:"control_before,omitempty"`
	ControlPost    float64  `json:"control_during"`
	Treated        int      `json:"treated_units"`
	Control        int      `json:"control_units"`
	PeriodsBefore  int      `json:"periods_before,omitempty"`
	PeriodsDuring  int      `json:"periods_during"`
	// Before compares the two groups before the test, when nothing should differ.
	Before  *Refutation `json:"before_check,omitempty"`
	Start   string      `json:"start"`
	End     string      `json:"end"`
	Left    []string    `json:"left_out,omitempty"`
	Verdict string      `json:"verdict"`
	Notes   []string    `json:"notes"`
}

// Conclusive reports whether the lift can stand as a measured outcome.
func (r Readout) Conclusive() bool { return r.Verdict == Raised || r.Verdict == Lowered }

// ReadExperiment measures the lift of a finished test by difference in differences:
// the change of the treated units less the change of the control units.
func ReadExperiment(ctx context.Context, rows []map[string]any, spec ReadoutSpec) (Readout, error) {
	switch {
	case spec.Start == "" || spec.End == "" || Earlier(spec.End, spec.Start):
		return Readout{}, fmt.Errorf("start and end must be the first and last periods of the test")
	case (spec.Group == "") == (len(spec.Treated) == 0):
		return Readout{}, fmt.Errorf("give the group column or the list of treated units")
	}
	var (
		out Readout
		err error
	)
	switch spec.Kind {
	case MatchedPairs, GeoSplit:
		out, err = readParallel(rows, spec)
	case Switchback:
		out, err = readSwitchback(ctx, rows, spec)
	default:
		return Readout{}, fmt.Errorf("unknown kind %q: use %s, %s, or %s", spec.Kind, MatchedPairs, GeoSplit, Switchback)
	}
	if err != nil {
		return Readout{}, err
	}
	out.Kind, out.Start, out.End = spec.Kind, spec.Start, spec.End
	out.Counterfactual = out.TreatedPost - out.Lift.Estimate
	if base := math.Abs(out.Counterfactual); base > 0 {
		share := func(v float64) *float64 { v = round6(100 * v / base); return &v }
		out.Percent, out.PercentLow, out.PercentHigh = share(out.Lift.Estimate), share(out.Lift.Low), share(out.Lift.High)
	}
	switch {
	case out.Before != nil && !out.Before.Passed:
		out.Verdict = Invalid
	case out.Lift.Low > 0:
		out.Verdict = Raised
	case out.Lift.High < 0:
		out.Verdict = Lowered
	default:
		out.Verdict = Inconclusive
	}
	return out, nil
}

func armOf(v any) (string, error) {
	switch strings.ToLower(text(v)) {
	case "treatment", "treated", "test", "1", "true":
		return treatmentGroup, nil
	case "control", "holdout", "0", "false":
		return controlGroup, nil
	}
	return "", fmt.Errorf("the group %q is neither treatment nor control", text(v))
}

// armsOf gives every unit its one arm.
func armsOf(rows []map[string]any, unit string, spec ReadoutSpec) (map[string]string, error) {
	out, listed := map[string]string{}, map[string]bool{}
	for _, u := range spec.Treated {
		listed[u] = true
	}
	for _, row := range rows {
		u := text(row[unit])
		if u == "" {
			continue
		}
		arm := controlGroup
		if spec.Group != "" {
			var err error
			if arm, err = armOf(row[spec.Group]); err != nil {
				return nil, err
			}
		} else if listed[u] {
			arm = treatmentGroup
		}
		if old, known := out[u]; known && old != arm {
			return nil, fmt.Errorf("%s is in both groups", u)
		}
		out[u] = arm
	}
	for u := range listed {
		if out[u] == "" {
			return nil, fmt.Errorf("the treated unit %q has no rows", u)
		}
	}
	return out, nil
}

func readParallel(rows []map[string]any, spec ReadoutSpec) (Readout, error) {
	unit := spec.Unit
	region := ""
	if spec.Kind == GeoSplit {
		if spec.Region == "" {
			return Readout{}, fmt.Errorf("geo_split needs the region column")
		}
		unit, region = spec.Region, spec.Region
	}
	arms, err := armsOf(rows, unit, spec)
	if err != nil {
		return Readout{}, err
	}
	p, err := readPanel(rows, spec.Outcome, spec.Unit, spec.Time, region)
	if err != nil {
		return Readout{}, err
	}
	// Periods after the test say nothing about it.
	first, last := len(p.periods), 0
	for i, t := range p.periods {
		if !Earlier(t, spec.Start) && i < first {
			first = i
		}
		if !Earlier(spec.End, t) {
			last = i + 1
		}
	}
	if first == 0 || first >= last {
		return Readout{}, fmt.Errorf("the rows need periods before %s and from then to %s", spec.Start, spec.End)
	}
	if last == len(p.periods) && p.periods[last-1] != spec.End {
		return Readout{}, fmt.Errorf("the rows stop at %s, before the test ends at %s", p.periods[last-1], spec.End)
	}
	p.periods = p.periods[:last]
	for i := range p.value {
		p.value[i] = p.value[i][:last]
	}
	p, left := p.complete()
	if spec.Kind == GeoSplit {
		p = p.byRegion()
	}
	out := Readout{PeriodsBefore: first, PeriodsDuring: last - first, Left: left, Notes: []string{}}
	if len(left) > 0 {
		out.Notes = append(out.Notes, fmt.Sprintf("%d units lack some periods and were left out; if the treatment is why they are missing, the lift is wrong", len(left)))
	}
	pairs, err := pairsOf(rows, unit, spec.Pair)
	if err != nil {
		return Readout{}, err
	}
	treated, control := p.change(arms, 0, first, last)
	if out.Lift, err = difference(treated, control, pairs, spec.Pair != ""); err != nil {
		return Readout{}, err
	}
	out.Treated, out.Control = len(treated), len(control)
	var before, during [2][]float64
	for i, u := range p.units {
		k := 0
		if arms[u] == treatmentGroup {
			k = 1
		}
		before[k], during[k] = append(before[k], mean(p.value[i][:first])), append(during[k], mean(p.value[i][first:]))
	}
	treatedPre, controlPre := mean(before[1]), mean(before[0])
	out.TreatedPre, out.ControlPre, out.TreatedPost, out.ControlPost = &treatedPre, &controlPre, mean(during[1]), mean(during[0])
	if first < 2 {
		out.Notes = append(out.Notes, "one period before the test cannot show whether the groups already moved apart")
		return out, nil
	}
	check, err := p.before(arms, pairs, spec.Pair != "", first)
	if err != nil {
		return Readout{}, err
	}
	out.Before = &check
	return out, nil
}

// BeforeTest checks on the history alone whether two groups moved alike, so that a
// plan can draw its groups again before anything is changed.
func BeforeTest(rows []map[string]any, spec ReadoutSpec) (Refutation, error) {
	arms, err := armsOf(rows, spec.Unit, spec)
	if err != nil {
		return Refutation{}, err
	}
	p, err := readPanel(rows, spec.Outcome, spec.Unit, spec.Time, "")
	if err != nil {
		return Refutation{}, err
	}
	p, _ = p.complete()
	pairs, err := pairsOf(rows, spec.Unit, spec.Pair)
	if err != nil {
		return Refutation{}, err
	}
	if len(p.periods) < 2 {
		return Refutation{}, fmt.Errorf("one period cannot show whether the groups moved alike")
	}
	return p.before(arms, pairs, spec.Pair != "", len(p.periods))
}

func (p panel) before(arms, pairs map[string]string, paired bool, periods int) (Refutation, error) {
	treated, control := p.change(arms, 0, periods/2, periods)
	gap, err := difference(treated, control, pairs, paired)
	if err != nil {
		return Refutation{}, err
	}
	out := Refutation{Kind: "before_the_test", Estimate: gap.Estimate, Passed: gap.PValue > DefaultAlpha, Detail: "the groups moved alike before the test"}
	if !out.Passed {
		out.Detail = "the groups already moved apart before the test, so the lift is not the treatment alone"
	}
	return out, nil
}

// change is how much each unit moved from periods a to b to periods b to c.
func (p panel) change(arms map[string]string, a, b, c int) (treated, control map[string]float64) {
	treated, control = map[string]float64{}, map[string]float64{}
	for i, u := range p.units {
		v := mean(p.value[i][b:c]) - mean(p.value[i][a:b])
		if arms[u] == treatmentGroup {
			treated[u] = v
		} else {
			control[u] = v
		}
	}
	return treated, control
}

func pairsOf(rows []map[string]any, unit, column string) (map[string]string, error) {
	out := map[string]string{}
	if column == "" {
		return out, nil
	}
	for _, row := range rows {
		u, name := text(row[unit]), text(row[column])
		if old, known := out[u]; known && old != name {
			return nil, fmt.Errorf("%s is in two pairs", u)
		}
		out[u] = name
	}
	return out, nil
}

// difference compares changes: within pairs when there are pairs, and otherwise
// with Welch's interval, which lets the groups differ in spread.
func difference(treated, control map[string]float64, pairs map[string]string, paired bool) (regress.Coef, error) {
	var estimate, se, df float64
	if paired {
		byPair, halves := map[string]float64{}, map[string]int{}
		for u, v := range treated {
			byPair[pairs[u]] += v
			halves[pairs[u]] += 1
		}
		for u, v := range control {
			byPair[pairs[u]] -= v
			halves[pairs[u]] += 100
		}
		var gaps []float64
		for name, v := range byPair {
			if name == "" || halves[name]%100 > 1 || halves[name] > 101 {
				return regress.Coef{}, fmt.Errorf("the pair %q does not have one unit of each group", name)
			}
			if halves[name] == 101 { // a pair that lost one unit says nothing
				gaps = append(gaps, v)
			}
		}
		if len(gaps) < 2 {
			return regress.Coef{}, fmt.Errorf("%d complete pairs are too few for an interval", len(gaps))
		}
		sort.Float64s(gaps)
		estimate, se, df = mean(gaps), math.Sqrt(variance(gaps)/float64(len(gaps))), float64(len(gaps)-1)
	} else {
		a, b := valuesOf(treated), valuesOf(control)
		if len(a) < 2 || len(b) < 2 {
			return regress.Coef{}, fmt.Errorf("%d treated and %d control units are too few for an interval", len(a), len(b))
		}
		va, vb := variance(a)/float64(len(a)), variance(b)/float64(len(b))
		estimate, se = mean(a)-mean(b), math.Sqrt(va+vb)
		df = float64(len(a) + len(b) - 2)
		if va+vb > 0 {
			df = (va + vb) * (va + vb) / (va*va/float64(len(a)-1) + vb*vb/float64(len(b)-1))
		}
	}
	wide := regress.TQuantile(0.975, df) * se
	out := regress.Coef{Name: "lift", Estimate: estimate, SE: se, Low: estimate - wide, High: estimate + wide, PValue: 1}
	if se > 0 {
		out.PValue = regress.TTwoSided(estimate/se, df)
	} else if estimate != 0 {
		out.PValue = 0
	}
	return out, nil
}

func valuesOf(m map[string]float64) []float64 {
	out := make([]float64, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	sort.Float64s(out)
	return out
}

func readSwitchback(ctx context.Context, rows []map[string]any, spec ReadoutSpec) (Readout, error) {
	if spec.Group == "" {
		return Readout{}, fmt.Errorf("a switchback needs the group column, with the arm of each period")
	}
	type cell struct {
		when string
		y    float64
		arm  string
	}
	by, ends := map[string][]cell{}, false
	for _, row := range rows {
		y, ok := number(row[spec.Outcome])
		u, t := text(row[spec.Unit]), text(row[spec.Time])
		if !ok || u == "" || t == "" || Earlier(t, spec.Start) || Earlier(spec.End, t) {
			continue
		}
		arm, err := armOf(row[spec.Group])
		if err != nil {
			return Readout{}, err
		}
		ends = ends || t == spec.End
		by[u] = append(by[u], cell{t, y, arm})
	}
	if !ends {
		return Readout{}, fmt.Errorf("no row reaches the end of the test at %s", spec.End)
	}
	var (
		data                 regress.Data
		units, times         []int
		runs                 []int
		unitCode, timeCode   = map[string]int{}, map[string]int{}
		run, treated         int
		sumTreated, sumOther float64
	)
	names := make([]string, 0, len(by))
	for u := range by {
		names = append(names, u)
	}
	sort.Strings(names)
	for _, u := range names {
		cells := by[u]
		sort.SliceStable(cells, func(i, j int) bool { return Earlier(cells[i].when, cells[j].when) })
		since := 0
		for i, c := range cells {
			switch {
			case i > 0 && cells[i-1].when == c.when:
				if cells[i-1].arm != c.arm {
					return Readout{}, fmt.Errorf("%s has both arms in %s", u, c.when)
				}
			case i == 0 || cells[i-1].arm != c.arm:
				run++
				since = 0
			default:
				since++
			}
			if since < spec.Washout {
				continue
			}
			x := 0.0
			if c.arm == treatmentGroup {
				x = 1
				treated++
				sumTreated += c.y
			} else {
				sumOther += c.y
			}
			data.X, data.Y = append(data.X, []float64{x}), append(data.Y, c.y)
			units, times, runs = append(units, codeOf(unitCode, u)), append(times, codeOf(timeCode, c.when)), append(runs, run)
		}
	}
	if treated == 0 || treated == len(data.Y) {
		return Readout{}, fmt.Errorf("both arms need periods that count")
	}
	data.Names, data.Fixed = []string{"lift"}, [][]int{units}
	out := Readout{Treated: len(unitCode), Control: len(unitCode), PeriodsDuring: len(timeCode), Notes: []string{}}
	if len(unitCode) >= 4 {
		data.Fixed = append(data.Fixed, times)
	} else {
		out.Notes = append(out.Notes, "with so few units, what moves every unit at once is not taken out")
	}
	// Rows of one block are one decision, so they count together.
	data.Cluster = runs
	if len(unitCode) >= 10 {
		data.Cluster = units
	}
	fit, err := regress.Run(ctx, data, regress.Options{})
	if err != nil {
		return Readout{}, err
	}
	lift, ok := fit.Coef("lift")
	if !ok || fit.FreeRows < 2 || distinct(data.Cluster) < 4 {
		return Readout{}, fmt.Errorf("the arms switch too rarely to measure a lift")
	}
	out.Lift = lift
	out.TreatedPost, out.ControlPost = sumTreated/float64(treated), sumOther/float64(len(data.Y)-treated)
	if spec.Washout == 0 {
		out.Notes = append(out.Notes, "no washout was set, so an effect that outlasts its block is understated")
	}
	return out, nil
}
