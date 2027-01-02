package causal

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"sort"

	"github.com/idristarwala/agent-factory/internal/regress"
)

// Kinds of experiment.
const (
	MatchedPairs = "matched_pairs"
	GeoSplit     = "geo_split"
	Switchback   = "switchback"
)

const (
	treatmentGroup = "treatment"
	controlGroup   = "control"
	defaultPower   = 0.8
	maxDesignUnits = 1000
	maxPairsNeeded = 10000
)

// DesignSpec describes the history to plan from and the effect worth finding.
type DesignSpec struct {
	// Kind is matched_pairs, geo_split, or switchback.
	Kind    string `json:"kind"`
	Outcome string `json:"outcome"`
	Unit    string `json:"unit"`
	Time    string `json:"time"`
	// Region groups units that must share a treatment, for geo_split.
	Region string `json:"region,omitempty"`
	// Periods is how long the test runs, in periods of the history.
	Periods int `json:"periods"`
	// MinEffect is the smallest effect worth finding, in percent of the average.
	MinEffect float64 `json:"min_effect_percent"`
	Power     float64 `json:"power,omitempty"`
	// Pairs limits how many pairs take part. Zero means all of them.
	Pairs int `json:"pairs,omitempty"`
	// Block is how long a switchback keeps one arm, and Washout how many periods at
	// the start of each block are not counted.
	Block   int   `json:"block,omitempty"`
	Washout int   `json:"washout,omitempty"`
	Seed    int64 `json:"seed,omitempty"`
}

// Assignment is what one unit gets. A switchback has a schedule with one arm for
// each block.
type Assignment struct {
	Unit     string   `json:"unit"`
	Group    string   `json:"group,omitempty"`
	Pair     int      `json:"pair,omitempty"`
	Schedule []string `json:"schedule,omitempty"`
}

// Design is a plan with its power. Nothing is carried out.
type Design struct {
	Kind        string       `json:"kind"`
	Assignments []Assignment `json:"assignments"`
	// Comparisons is how many independent differences the test gives.
	Comparisons int     `json:"comparisons"`
	Baseline    float64 `json:"baseline"`
	// Detectable is the smallest effect that the test finds with the wanted power.
	Detectable float64 `json:"detectable_percent"`
	MinEffect  float64 `json:"min_effect_percent"`
	Power      float64 `json:"power"`
	WantPower  float64 `json:"wanted_power"`
	Powered    bool    `json:"powered"`
	// Needed is how many comparisons would be enough. Zero means more than the
	// largest number that was tried.
	Needed int      `json:"comparisons_needed"`
	Left   []string `json:"left_out,omitempty"`
	Notes  []string `json:"notes"`
}

// DesignExperiment plans a test on the history of the outcome. The noise comes from
// the same differences the test will use, measured when nothing was changed.
func DesignExperiment(ctx context.Context, rows []map[string]any, spec DesignSpec) (Design, error) {
	if spec.Power == 0 {
		spec.Power = defaultPower
	}
	switch {
	case spec.Periods < 1:
		return Design{}, fmt.Errorf("periods must say how long the test runs")
	case !(spec.MinEffect > 0) || spec.MinEffect > 1000:
		return Design{}, fmt.Errorf("min_effect_percent must be the smallest effect worth finding, above 0")
	case !(spec.Power >= 0.5 && spec.Power < 1):
		return Design{}, fmt.Errorf("power must be at least 0.5 and below 1")
	case spec.Kind == GeoSplit && spec.Region == "":
		return Design{}, fmt.Errorf("geo_split needs the region column")
	}
	region := ""
	if spec.Kind == GeoSplit {
		region = spec.Region
	}
	p, err := readPanel(rows, spec.Outcome, spec.Unit, spec.Time, region)
	if err != nil {
		return Design{}, err
	}
	p, left := p.complete()
	out := Design{Kind: spec.Kind, MinEffect: spec.MinEffect, WantPower: spec.Power, Left: left, Notes: []string{}}
	if len(left) > 0 {
		out.Notes = append(out.Notes, fmt.Sprintf("%d units lack some periods and were left out", len(left)))
	}
	if spec.Kind == GeoSplit {
		p = p.byRegion()
	}
	if len(p.units) > maxDesignUnits {
		return Design{}, fmt.Errorf("%d units are over the limit of %d: choose the ones that could take part", len(p.units), maxDesignUnits)
	}
	total := 0.0
	for _, line := range p.value {
		total += mean(line)
	}
	if len(p.units) > 0 {
		out.Baseline = total / float64(len(p.units))
	}
	if out.Baseline == 0 {
		return Design{}, fmt.Errorf("the outcome has no average to take a percentage of")
	}
	var noise float64
	switch spec.Kind {
	case MatchedPairs, GeoSplit:
		noise, err = designPairs(ctx, p, spec, &out)
	case Switchback:
		noise, err = designSwitchback(p, spec, &out)
	default:
		return Design{}, fmt.Errorf("unknown kind %q: use %s, %s, or %s", spec.Kind, MatchedPairs, GeoSplit, Switchback)
	}
	if err != nil {
		return Design{}, err
	}
	out.judge(noise)
	return out, nil
}

// judge turns the noise of one comparison into power.
func (d *Design) judge(noise float64) {
	effect := d.MinEffect / 100 * math.Abs(d.Baseline)
	d.Power = round6(powerOf(effect, noise, d.Comparisons))
	d.Powered = d.Power >= d.WantPower
	df := float64(d.Comparisons - 1)
	d.Detectable = round6(100 * (regress.TQuantile(0.975, df) + regress.TQuantile(d.WantPower, df)) * noise / math.Sqrt(float64(d.Comparisons)) / math.Abs(d.Baseline))
	for k := 2; k <= maxPairsNeeded; k++ {
		if powerOf(effect, noise, k) >= d.WantPower {
			d.Needed = k
			break
		}
	}
	if d.Powered {
		return
	}
	need := fmt.Sprintf("about %d comparisons would be enough", d.Needed)
	if d.Needed == 0 {
		need = fmt.Sprintf("even %d comparisons would not be enough", maxPairsNeeded)
	}
	d.Notes = append(d.Notes, fmt.Sprintf("underpowered: with %d comparisons the test finds an effect of %g%% only %.0f%% of the time; %s, or look for an effect of %.3g%%", d.Comparisons, d.MinEffect, 100*d.Power, need, d.Detectable))
}

// powerOf is the chance that a two-sided test at 5% finds an effect.
func powerOf(effect, noise float64, n int) float64 {
	if n < 2 {
		return 0
	}
	if noise == 0 {
		return 1
	}
	df := float64(n - 1)
	shift := effect / (noise / math.Sqrt(float64(n)))
	at := regress.TQuantile(0.975, df) - shift
	tail := regress.TTwoSided(at, df) / 2
	if at < 0 {
		return 1 - tail
	}
	return tail
}

func (p panel) byRegion() panel {
	out := panel{periods: p.periods}
	at := map[string]int{}
	var count []float64
	for i, line := range p.value {
		r := p.region[i]
		k, ok := at[r]
		if !ok {
			k = len(out.units)
			at[r] = k
			out.units, out.value = append(out.units, r), append(out.value, make([]float64, len(line)))
			out.region, count = append(out.region, r), append(count, 0)
		}
		count[k]++
		for j, v := range line {
			out.value[k][j] += v
		}
	}
	for k := range out.value {
		for j := range out.value[k] {
			out.value[k][j] /= count[k]
		}
	}
	return out
}

type pair struct{ a, b int }

// match joins the units whose outcomes moved most alike, closest first. A lasting
// gap in level matters less, because the readout compares changes.
func match(ctx context.Context, value [][]float64, from, to int) ([]pair, error) {
	type candidate struct {
		pair
		gap float64
	}
	var all []candidate
	for a := range value {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		for b := a + 1; b < len(value); b++ {
			sum, squares, n := 0.0, 0.0, float64(to-from)
			for t := from; t < to; t++ {
				gap := value[a][t] - value[b][t]
				sum, squares = sum+gap, squares+gap*gap
			}
			level := sum / n
			all = append(all, candidate{pair{a, b}, squares/n - 0.9*level*level})
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].gap < all[j].gap })
	taken := make([]bool, len(value))
	var out []pair
	for _, c := range all {
		if !taken[c.a] && !taken[c.b] {
			taken[c.a], taken[c.b] = true, true
			out = append(out, c.pair)
		}
	}
	return out, nil
}

func designPairs(ctx context.Context, p panel, spec DesignSpec, out *Design) (float64, error) {
	n, test := len(p.periods), spec.Periods
	half := n / 2
	if n-half < 2*test {
		return 0, fmt.Errorf("the history has %d periods, and a test of %d needs at least %d", n, test, 4*test-1)
	}
	if len(p.units) < 4 {
		return 0, fmt.Errorf("%d units are too few: pairs need at least 4", len(p.units))
	}
	// Pairs that were chosen because they moved alike look more alike than they will
	// be, so the noise comes from pairs matched on the earlier half and measured on
	// the later one.
	trial, err := match(ctx, p.value, 0, half)
	if err != nil {
		return 0, err
	}
	pairs, err := match(ctx, p.value, 0, n)
	if err != nil {
		return 0, err
	}
	if spec.Pairs > 0 {
		if spec.Pairs < 2 || spec.Pairs > len(pairs) {
			return 0, fmt.Errorf("pairs must be from 2 to %d", len(pairs))
		}
		pairs, trial = pairs[:spec.Pairs], trial[:spec.Pairs]
	}
	squares, count := 0.0, 0
	for end := n; end-2*test >= half; end -= test {
		for _, c := range trial {
			gap := 0.0
			for t := half; t < end-test; t++ {
				gap -= (p.value[c.a][t] - p.value[c.b][t]) / float64(end-test-half)
			}
			for t := end - test; t < end; t++ {
				gap += (p.value[c.a][t] - p.value[c.b][t]) / float64(test)
			}
			squares, count = squares+gap*gap, count+1
		}
	}
	rng := rand.New(rand.NewSource(spec.Seed))
	for i, c := range pairs {
		if rng.Intn(2) == 0 {
			c.a, c.b = c.b, c.a
		}
		out.Assignments = append(out.Assignments, Assignment{Unit: p.units[c.a], Group: treatmentGroup, Pair: i + 1}, Assignment{Unit: p.units[c.b], Group: controlGroup, Pair: i + 1})
	}
	out.Comparisons = len(pairs)
	out.Notes = append(out.Notes, "a coin flip decides which unit of each pair is treated")
	return math.Sqrt(squares / float64(count)), nil
}

func designSwitchback(p panel, spec DesignSpec, out *Design) (float64, error) {
	if spec.Block == 0 {
		spec.Block = 1
	}
	if spec.Block < 1 || spec.Washout < 0 || spec.Washout >= spec.Block {
		return 0, fmt.Errorf("the washout must be shorter than the block")
	}
	blocks := spec.Periods / spec.Block / 2 * 2
	if blocks < 2 {
		return 0, fmt.Errorf("%d periods do not hold two blocks of %d", spec.Periods, spec.Block)
	}
	if len(p.units) == 0 || len(p.periods) < 4*spec.Block {
		return 0, fmt.Errorf("the history needs at least %d periods", 4*spec.Block)
	}
	value := p.value
	if len(p.units) >= 4 {
		// What moves every unit at once cancels out, because their schedules differ.
		value = make([][]float64, len(p.value))
		for i := range value {
			value[i] = append([]float64{}, p.value[i]...)
		}
		for t := range p.periods {
			level := 0.0
			for i := range value {
				level += value[i][t] / float64(len(value))
			}
			for i := range value {
				value[i][t] -= level
			}
		}
	}
	squares, count := 0.0, 0
	for _, line := range value {
		for t := 0; t+2*spec.Block <= len(line); t += 2 * spec.Block {
			first, second := line[t+spec.Washout:t+spec.Block], line[t+spec.Block+spec.Washout:t+2*spec.Block]
			gap := mean(first) - mean(second)
			squares, count = squares+gap*gap, count+1
		}
	}
	rng := rand.New(rand.NewSource(spec.Seed))
	for _, u := range p.units {
		a := Assignment{Unit: u}
		for k := 0; k < blocks; k += 2 {
			if rng.Intn(2) == 0 {
				a.Schedule = append(a.Schedule, treatmentGroup, controlGroup)
			} else {
				a.Schedule = append(a.Schedule, controlGroup, treatmentGroup)
			}
		}
		out.Assignments = append(out.Assignments, a)
	}
	out.Comparisons = len(p.units) * blocks / 2
	out.Notes = append(out.Notes, fmt.Sprintf("each block lasts %d periods, and each pair of blocks has both arms in random order", spec.Block))
	if spec.Washout == 0 {
		out.Notes = append(out.Notes, "without a washout, an effect that outlasts its block is understated")
	}
	return math.Sqrt(squares / float64(count)), nil
}
