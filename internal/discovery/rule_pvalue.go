package discovery

import (
	"math"
	"sort"
	"strings"

	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
)

// detectorPValue is the chance of what a declared rule found when nothing is
// going on. Each rule has its own test, because a run, a count, and a shift are
// different kinds of surprise. When there is nothing to compare with, it is 1.
func detectorPValue(det model.PatternDetector, metric, key string, grouped map[string][]map[string]any, hit *ruleHit) float64 {
	own := ruleValues(grouped[key], metric)
	others := [][]float64{}
	names := make([]string, 0, len(grouped))
	for name := range grouped {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if name != key {
			others = append(others, ruleValues(grouped[name], metric))
		}
	}
	p := 1.0
	switch det.Rule {
	case "zero_run":
		p = runPValue(own, others, func(v float64) bool { return v == 0 })
	case "threshold_cross":
		over := func(v float64) bool { return v >= det.Threshold }
		rest, restHits := 0, 0
		for _, values := range others {
			rest += len(values)
			restHits += atLeast(values, det.Threshold)
		}
		p = 2 * runPValue(own, others, over)
		if rest > 0 {
			hits := atLeast(own, det.Threshold)
			p = math.Min(p, 2*learning.FisherExactTwoSided(hits, len(own)-hits, restHits, rest-restHits))
		}
	case "mean_shift":
		p, _ = levelShiftTest(own, hit.at)
	case "cluster_count":
		total := 0
		for _, rows := range grouped {
			total += len(rows)
		}
		if len(grouped) > 1 {
			p = binomialUpperTail(len(grouped[key]), total, 1/float64(len(grouped)))
		}
	case "residual_bias":
		p = zeroMeanPValue(own)
	default:
		if kind, ok := strings.CutPrefix(det.Rule, "pelt_"); ok {
			values, at := changeSeries(own, hit.at, kind)
			p, _ = levelShiftTest(values, at)
		}
	}
	return math.Min(1, math.Max(p, 1e-300))
}

func ruleValues(rows []map[string]any, metric string) []float64 {
	out := make([]float64, 0, len(rows))
	for _, row := range rows {
		if v, ok := measureValue(row, metric); ok {
			out = append(out, v)
		}
	}
	return out
}

// runPValue bounds the chance of the longest unbroken run. How often a marked
// reading follows another one is measured outside the run, so a series whose
// marked readings usually come together does not look surprising.
func runPValue(own []float64, others [][]float64, marked func(float64) bool) float64 {
	from, length, run := 0, 0, 0
	for i, v := range own {
		if !marked(v) {
			run = 0
			continue
		}
		if run++; run > length {
			length, from = run, i-run+1
		}
	}
	if length == 0 {
		return 1
	}
	n, hits, after, again := 0.0, 0.0, 0.0, 0.0
	for _, values := range append([][]float64{own[:from], own[from+length:]}, others...) {
		for i, v := range values {
			n++
			if marked(v) {
				hits++
			}
			if i > 0 && marked(values[i-1]) {
				after++
				if marked(v) {
					again++
				}
			}
		}
	}
	rate := (hits + 1) / (n + 2)
	stay := math.Max(rate, (again+1)/(after+2))
	return math.Min(1, float64(len(own)-length+1)*rate*math.Pow(stay, float64(length-1)))
}

// binomialUpperTail is the chance of at least k of n when each has chance p.
func binomialUpperTail(k, n int, p float64) float64 {
	if k <= 0 || p >= 1 {
		return 1
	}
	if p <= 0 || k > n {
		return 0
	}
	whole, _ := math.Lgamma(float64(n + 1))
	total := 0.0
	for i := k; i <= n; i++ {
		a, _ := math.Lgamma(float64(i + 1))
		b, _ := math.Lgamma(float64(n - i + 1))
		total += math.Exp(whole - a - b + float64(i)*math.Log(p) + float64(n-i)*math.Log1p(-p))
	}
	return math.Min(1, total)
}

// zeroMeanPValue is a one-sample t-test against zero, with related readings
// counted at their worth.
func zeroMeanPValue(values []float64) float64 {
	n := len(values)
	if n < 3 {
		return 1
	}
	line := &seriesPanel{values: values, series: make([]int, n), place: make([]int, n)}
	for i := range values {
		line.place[i] = i
	}
	r, _ := line.lagOne(values, make([]bool, n), false)
	worth := independentReadings(line.series, line.place, r)
	if worth < 2 {
		return 1
	}
	mean, spread := meanOf(values), seriesSpread(values)
	if spread == 0 {
		if mean == 0 {
			return 1
		}
		return 0
	}
	return learning.StudentTTwoSided(mean/(spread/math.Sqrt(worth)), worth-1)
}

// changeSeries turns a change that is not in the level into one that is, so the
// same before-and-after test can judge it.
func changeSeries(values []float64, at int, kind string) ([]float64, int) {
	if kind == "level" || at <= 0 || at >= len(values) {
		return values, at
	}
	before, after := meanOf(values[:at]), meanOf(values[at:])
	lag := 0
	switch kind {
	case "slope":
		lag = 1
	case "seasonality":
		lag = 7
	}
	out := make([]float64, 0, len(values))
	for i := lag; i < len(values); i++ {
		switch kind {
		case "variance":
			mean := before
			if i >= at {
				mean = after
			}
			out = append(out, math.Abs(values[i]-mean))
		case "intermittency":
			zero := 0.0
			if values[i] == 0 {
				zero = 1
			}
			out = append(out, zero)
		case "slope":
			out = append(out, values[i]-values[i-1])
		case "seasonality":
			out = append(out, math.Abs(values[i]-values[i-lag]))
		}
	}
	return out, at - lag
}
