package discovery

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/idristarwala/agent-factory/internal/learning"
)

const (
	// seriesMinSide is how many readings a change needs before and after it. A few
	// equal readings in a row are common in noise.
	seriesMinSide = 12
	// seriesPeriodShare is how strongly readings one period apart must move together
	// before a change in swings is called seasonal instead of noisy.
	seriesPeriodShare = 0.5
)

// oneSeries is the rows of a single series: at most one reading at each time.
type oneSeries struct {
	slice map[string]any
	rows  []map[string]any
}

// poolsSeries reports whether rows that carry the measure share a time, so they
// cannot be one series. Rows that all name one series_id count as that series,
// unless another key tells them apart.
func poolsSeries(records []map[string]any, keys []string, measure string, timeFields ...string) bool {
	timeFields = append(append([]string{}, timeFields...), "ts", "timestamp")
	seen, names, shared := map[string]bool{}, map[string]bool{}, false
	for _, rec := range records {
		if _, ok := measureValue(rec, measure); !ok {
			continue
		}
		at := stampOf(rec, timeFields)
		shared = shared || (at != "" && seen[at])
		seen[at] = true
		names[strings.TrimSpace(asString(rec["series_id"]))] = true
	}
	return shared && (len(names) != 1 || names[""] || splitSeries(records, keys, measure, timeFields...) != nil)
}

// splitSeries separates pooled rows into single series. A change over time only
// makes sense inside one series: rows of several series interleave, and their
// standing differences look like jumps. It returns nil when the rows have no time
// or no column tells the series apart.
func splitSeries(records []map[string]any, keys []string, measure string, timeFields ...string) []oneSeries {
	timeFields = append(append([]string{}, timeFields...), "ts", "timestamp")
	rows := []map[string]any{}
	for _, rec := range records {
		if _, ok := measureValue(rec, measure); !ok {
			continue
		}
		if stampOf(rec, timeFields) == "" {
			return nil
		}
		rows = append(rows, rec)
	}
	sort.SliceStable(rows, func(i, j int) bool { return stampOf(rows[i], timeFields) < stampOf(rows[j], timeFields) })
	candidates := uniqueNonEmpty(append([]string{"series_id"}, keys...))
	groupings := [][]string{}
	for _, key := range candidates {
		groupings = append(groupings, []string{key})
	}
	for i, a := range candidates {
		for _, b := range candidates[i+1:] {
			groupings = append(groupings, []string{a, b})
		}
	}
	for _, grouping := range groupings {
		if out := groupSeries(rows, grouping, timeFields); len(out) > 0 {
			return out
		}
	}
	return nil
}

func groupSeries(rows []map[string]any, grouping, timeFields []string) []oneSeries {
	index, out := map[string]int{}, []oneSeries{}
	seen := map[string]bool{}
	for _, rec := range rows {
		slice := map[string]any{}
		for _, key := range grouping {
			value := strings.TrimSpace(asString(rec[key]))
			if value == "" {
				return nil
			}
			slice[key] = value
		}
		name := fmt.Sprint(slice)
		at := name + "|" + stampOf(rec, timeFields)
		if seen[at] {
			return nil
		}
		seen[at] = true
		if _, ok := index[name]; !ok {
			index[name] = len(out)
			out = append(out, oneSeries{slice: slice})
		}
		out[index[name]].rows = append(out[index[name]].rows, rec)
	}
	return out
}

// seriesChanges tests every series for one change over time and names it by what
// changed: its level, its slope, or its swings. Each p-value is multiplied by the
// number of series searched.
func seriesChanges(records []map[string]any, keys []string, measure string, timeFields ...string) []Pattern {
	out := []Pattern{}
	all := splitSeries(records, keys, measure, timeFields...)
	for _, series := range all {
		values := seriesFromRecords(series.rows, measure)
		mechanism, p, effect, at := namedChange(values)
		p = math.Min(1, p*float64(len(all)))
		if mechanism == "" || p > learning.DefaultAlpha {
			continue
		}
		out = append(out, Pattern{
			Mechanism: mechanism, Slice: series.slice, Support: len(values), PValue: p, Effect: effect,
			Onset: stampOf(series.rows[at], append(append([]string{}, timeFields...), "ts", "timestamp")), Measure: measure,
			SliceKeys: append([]string{}, keys...), QueryKind: "tool", Query: "detect_regime_shifts", Path: discoveryPathToolScan, LevelShift: true,
		})
	}
	return out
}

func namedChange(values []float64) (mechanism string, p, effect float64, at int) {
	p, effect, at = stepTest(values)
	if climb, rise, knee := rampTest(values, at); climb <= learning.DefaultAlpha {
		return "trend_shift", climb, rise, knee
	}
	if p <= learning.DefaultAlpha {
		return "regime_shift", p, effect, at
	}
	if p, effect, at = stepTest(distancesFromMean(values)); p > learning.DefaultAlpha {
		return "", 1, 0, 0
	}
	if effect > 0 && repeats(values[at:]) {
		return "seasonality_break", p, effect, at
	}
	return "variance_spike", p, effect, at
}

// stepTest finds the split with the largest step and tests it. Both sides share
// one variance, because a short side can look steady by chance. Readings that
// follow each other closely count as fewer readings. The p-value is multiplied by
// the positions tried and by the two kinds of change that namedChange looks for.
func stepTest(values []float64) (p, effect float64, at int) {
	best := 0.0
	for i := seriesMinSide; i+seriesMinSide <= len(values); i++ {
		n, m := float64(i), float64(len(values)-i)
		if score := math.Abs(meanOf(values[i:])-meanOf(values[:i])) * math.Sqrt(n*m); score > best {
			best, at = score, i
		}
	}
	if at == 0 {
		return 1, 0, 0
	}
	before, after := values[:at], values[at:]
	effect = meanOf(after) - meanOf(before)
	if !learning.PassesEffectSize(before, after, learning.DefaultEffectD, learning.DefaultCliff) {
		return 1, effect, at
	}
	total := squaredError(before) + squaredError(after)
	if total == 0 {
		return 1e-300, effect, at
	}
	gaps := make([]float64, 0, len(values))
	for _, side := range [][]float64{before, after} {
		mean := meanOf(side)
		for _, v := range side {
			gaps = append(gaps, v-mean)
		}
	}
	share := independentShare(gaps)
	n, m := float64(len(before))*share, float64(len(after))*share
	if n+m <= 3 {
		return 1, effect, at
	}
	spread := math.Sqrt(total / float64(len(values)-2))
	tried := 2 * float64(len(values)-2*seriesMinSide+1)
	p = learning.StudentTTwoSided(effect/(spread*math.Sqrt(1/n+1/m)), n+m-2) * tried
	return math.Min(1, math.Max(p, 1e-300)), effect, at
}

func distancesFromMean(values []float64) []float64 {
	center, out := meanOf(values), make([]float64, len(values))
	for i, v := range values {
		out[i] = math.Abs(v - center)
	}
	return out
}

// swingAgrees repeats a change in swings on later rows. The series must still
// swing more, or less, than the other series around their own levels. With no
// other series there is nothing to compare, so the series only has to be present.
func swingAgrees(hit Pattern, holdout []map[string]any) bool {
	in, rest := []float64{}, []float64{}
	for _, series := range splitSeries(holdout, hit.SliceKeys, hit.Measure) {
		swings := distancesFromMean(seriesFromRecords(series.rows, hit.Measure))
		if SliceMatches(hit.Slice, series.rows[0]) {
			in = append(in, swings...)
		} else {
			rest = append(rest, swings...)
		}
	}
	if len(rest) == 0 {
		return len(in) >= profileMinRows
	}
	return len(in) >= profileMinRows && (meanOf(in) > meanOf(rest)) == (hit.Effect > 0) &&
		learning.WelchTTest(in, rest) <= learning.DefaultAlpha &&
		learning.PassesEffectSize(in, rest, learning.DefaultEffectD, learning.DefaultCliff)
}

// rampTest asks whether the series starts to climb or fall steadily after some
// point. It answers only when that shape leaves less unexplained than a step at
// the given place, since both use the same number of free values. The effect is the
// total rise.
func rampTest(values []float64, step int) (p, effect float64, knee int) {
	if step == 0 {
		return 1, 0, 0
	}
	best, slope, square := squaredError(values[:step])+squaredError(values[step:]), 0.0, 0.0
	var gaps []float64
	for at := seriesMinSide; at+seriesMinSide <= len(values); at++ {
		level := meanOf(values[:at])
		cross, squares := 0.0, 0.0
		for i, v := range values[at:] {
			t := float64(i + 1)
			cross += t * (v - level)
			squares += t * t
		}
		rate, total, left := cross/squares, 0.0, make([]float64, len(values))
		for i, v := range values {
			left[i] = v - level - rate*math.Max(0, float64(i-at+1))
			total += left[i] * left[i]
		}
		if total < best {
			best, slope, square, gaps, knee = total, rate, squares, left, at
		}
	}
	if knee == 0 {
		return 1, 0, 0
	}
	effect = slope * float64(len(values)-knee)
	share := independentShare(gaps)
	degrees := float64(len(values))*share - 2
	if degrees <= 1 {
		return 1, effect, knee
	}
	if best == 0 {
		return 1e-300, effect, knee
	}
	spread := math.Sqrt(best / float64(len(values)-2))
	tried := 2 * float64(len(values)-2*seriesMinSide+1)
	p = learning.StudentTTwoSided(slope*math.Sqrt(square*share)/spread, degrees) * tried
	return math.Min(1, math.Max(p, 1e-300)), effect, knee
}

// independentShare is how many of the readings count as independent, as a share.
// Readings that closely follow the one before add little evidence of their own.
func independentShare(gaps []float64) float64 {
	cross, total := 0.0, 0.0
	for i, v := range gaps {
		total += v * v
		if i > 0 {
			cross += v * gaps[i-1]
		}
	}
	if total == 0 {
		return 1
	}
	r := math.Min(math.Max(cross/total, 0), 0.95)
	return (1 - r) / (1 + r)
}

func squaredError(values []float64) float64 {
	mean, total := meanOf(values), 0.0
	for _, v := range values {
		total += (v - mean) * (v - mean)
	}
	return total
}

// repeats reports whether the readings follow a cycle: readings one period apart
// move together for some period that fits in the series at least three times.
func repeats(values []float64) bool {
	mean, total := meanOf(values), squaredError(values)
	if total == 0 {
		return false
	}
	for period := 3; period*3 <= len(values); period++ {
		cross := 0.0
		for i := period; i < len(values); i++ {
			cross += (values[i] - mean) * (values[i-period] - mean)
		}
		// A slow drift also relates distant readings. A cycle turns negative halfway.
		half := 0.0
		for i := period / 2; i < len(values); i++ {
			half += (values[i] - mean) * (values[i-period/2] - mean)
		}
		if cross/total >= seriesPeriodShare && half < 0 {
			return true
		}
	}
	return false
}

// oneNamePerChange keeps one finding when several describe the same rows of the
// same measure. A named mechanism beats the bare "slice_difference". A field's
// own check beats the general series test, which only knows general names, unless
// both found a change in level: only the series test tells a step from a climb.
func oneNamePerChange(found []Pattern, records []map[string]any, fallbackMeasure string) []Pattern {
	rows := make([]string, len(found))
	for i, hit := range found {
		measure := first(hit.Measure, fallbackMeasure)
		at := []int{}
		for n, rec := range records {
			if _, ok := measureValue(rec, measure); ok && SliceMatches(hit.Slice, rec) {
				at = append(at, n)
			}
		}
		rows[i] = measure + fmt.Sprint(at)
	}
	general := func(hit Pattern) bool { return hit.LevelShift && hit.QueryKind == "tool" }
	loses := func(hit, other Pattern) bool {
		if hit.Mechanism == "slice_difference" || other.Mechanism == "slice_difference" {
			return other.Mechanism != "slice_difference"
		}
		if general(hit) == general(other) {
			return false
		}
		sameLevel := changeKind(hit.Mechanism) == "level" && changeKind(other.Mechanism) == "level"
		return general(hit) != sameLevel
	}
	out := make([]Pattern, 0, len(found))
	for i, hit := range found {
		dropped := false
		for j, other := range found {
			dropped = dropped || i != j && hit.Basis == nil && other.Basis == nil && rows[i] == rows[j] && loses(hit, other)
		}
		if !dropped {
			out = append(out, hit)
		}
	}
	return out
}

// standsOut reports whether one series differs from the others by more than the
// others differ among themselves. Products, zones, and wards all have their own
// usual level, and a thousand readings of one series are still one series.
func standsOut(hit Pattern, all []oneSeries, measure string) bool {
	inside, others := []float64{}, []float64{}
	for _, series := range all {
		level := meanOf(seriesFromRecords(series.rows, measure))
		if SliceMatches(hit.Slice, series.rows[0]) {
			inside = append(inside, level)
		} else {
			others = append(others, level)
		}
	}
	if len(inside) > 1 && len(others) > 1 {
		return learning.WelchTTest(inside, others) <= learning.DefaultAlpha
	}
	if len(inside) != 1 || len(others) < 3 {
		return true
	}
	n := float64(len(others))
	spread := math.Sqrt(squaredError(others) / (n - 1))
	if spread == 0 {
		return inside[0] != others[0]
	}
	return learning.StudentTTwoSided((inside[0]-meanOf(others))/(spread*math.Sqrt(1+1/n)), n-1) <= learning.DefaultAlpha
}

// withoutNarrower leaves out the rows that a named finding inside the slice
// already explains. A store differs from the others when one of its products
// stops selling, but the product is the finding.
func withoutNarrower(hit Pattern, found []Pattern, dropped map[int]bool, records []map[string]any, measureOf func(Pattern) string) []map[string]any {
	narrower := []Pattern{}
	for j, other := range found {
		if dropped[j] || other.Mechanism == "slice_difference" || measureOf(other) != measureOf(hit) {
			continue
		}
		mine, both, theirs := 0, 0, 0
		for _, rec := range records {
			in, also := SliceMatches(hit.Slice, rec), SliceMatches(other.Slice, rec)
			if in {
				mine++
			}
			if also {
				theirs++
			}
			if in && also {
				both++
			}
		}
		if theirs > 0 && both == theirs && theirs < mine {
			narrower = append(narrower, other)
		}
	}
	if len(narrower) == 0 {
		return records
	}
	left := []map[string]any{}
	for _, rec := range records {
		explained := false
		for _, other := range narrower {
			explained = explained || SliceMatches(other.Slice, rec)
		}
		if !explained {
			left = append(left, rec)
		}
	}
	return left
}

// dropShadows removes findings that only mirror a stronger one. When one desk's
// numbers jump, every other desk differs from "the rest", because the rest now
// holds the jump. Each finding is asked again against rows that no stronger
// finding already explains.
func dropShadows(found []Pattern, records []map[string]any, fallbackMeasure string, keys []string, timeFields ...string) []Pattern {
	measureOf := func(hit Pattern) string { return first(hit.Measure, fallbackMeasure) }
	strength := make([]float64, len(found))
	order := make([]int, len(found))
	for i, hit := range found {
		order[i] = i
		in, rest := splitMeasure(hit, records, measureOf(hit))
		if len(in) > 1 && len(rest) > 1 {
			if spread := spreadOf(append(append([]float64{}, in...), rest...)); spread > 0 {
				strength[i] = math.Abs(meanOf(in)-meanOf(rest)) / spread
			}
		}
	}
	sort.SliceStable(order, func(a, b int) bool { return strength[order[a]] > strength[order[b]] })
	dropped, kept := map[int]bool{}, []Pattern{}
	for _, i := range order {
		hit := found[i]
		if hit.Mechanism == "slice_difference" {
			left := withoutNarrower(hit, found, dropped, records, measureOf)
			in, rest := splitMeasure(hit, left, measureOf(hit))
			gone := len(left) < len(records) && (len(in) < 2 || len(rest) > 1 &&
				!(learning.PassesEffectSize(in, rest, learning.DefaultEffectD, learning.DefaultCliff) && discoverySlicePValue(hit, left, measureOf(hit)) <= learning.DefaultAlpha))
			if gone || !standsOut(hit, splitSeries(left, keys, measureOf(hit), timeFields...), measureOf(hit)) {
				dropped[i] = true
				continue
			}
		}
		// What a pack check names was tested against the slice's own past as well.
		event := hit.Path == discoveryPathDetector && hit.Mechanism != "slice_difference"
		if hit.LevelShift || event || len(kept) == 0 {
			kept = append(kept, hit)
			continue
		}
		rows, covered := []map[string]any{}, false
		for _, rec := range records {
			explained := false
			if !SliceMatches(hit.Slice, rec) {
				for _, other := range kept {
					explained = explained || measureOf(other) == measureOf(hit) && SliceMatches(other.Slice, rec)
				}
			}
			covered = covered || explained
			if !explained {
				rows = append(rows, rec)
			}
		}
		if covered {
			in, rest := splitMeasure(hit, rows, measureOf(hit))
			if len(in) > 1 && len(rest) > 1 {
				different := learning.PassesEffectSize(in, rest, learning.DefaultEffectD, learning.DefaultCliff) &&
					discoverySlicePValue(hit, rows, measureOf(hit)) <= learning.DefaultAlpha
				if !different {
					dropped[i] = true
					continue
				}
			}
		}
		kept = append(kept, hit)
	}
	out := make([]Pattern, 0, len(found))
	for i, hit := range found {
		if !dropped[i] {
			out = append(out, hit)
		}
	}
	return out
}
