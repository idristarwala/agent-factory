package discovery

import (
	"math"
	"sort"
	"strings"

	"github.com/idristarwala/agent-factory/internal/learning"
)

const (
	// serialMinLength is the shortest series that says anything about how one
	// reading predicts the next.
	serialMinLength = 8
	serialMaxCorr   = 0.95
	serialMinPeers  = 3
)

// seriesPanel lays the rows that carry a measure out as series over time.
// Readings next to each other in one series often move together, so a thousand
// of them can hold the evidence of fifty. The panel is how the slice tests know.
type seriesPanel struct {
	rows   []map[string]any
	values []float64
	stamps []string
	// series and place say which series a row belongs to and its position there.
	series  []int
	place   []int
	keys    []string
	ordered bool
}

// newSeriesPanel finds the fewest columns that give each row its own time within
// a series, such as a store and a product. Without a time on every row there is
// no order, and rows count as independent.
func newSeriesPanel(records []map[string]any, measure string, timeFields []string) *seriesPanel {
	p := &seriesPanel{}
	for _, rec := range records {
		if v, ok := measureValue(rec, measure); ok {
			p.rows = append(p.rows, rec)
			p.values = append(p.values, v)
		}
	}
	p.series, p.place = make([]int, len(p.rows)), make([]int, len(p.rows))
	fields := uniqueNonEmpty(append(append([]string{}, timeFields...), "ts", "timestamp"))
	if len(p.rows) == 0 {
		return p
	}
	if stampOf(p.rows[0], fields) == "" {
		if field := detectTimeField(MapsToRecords(p.rows)); field != "" {
			fields = append(fields, field)
		}
	}
	for _, rec := range p.rows {
		stamp := stampOf(rec, fields)
		if stamp == "" {
			return p
		}
		p.stamps = append(p.stamps, stamp)
	}
	p.ordered = true
	p.groupBy(p.entityColumns(measure, fields))
	return p
}

func (p *seriesPanel) entityColumns(measure string, timeFields []string) []string {
	skip := map[string]bool{"id": true, strings.ToLower(measure): true}
	for _, field := range timeFields {
		skip[field] = true
	}
	levels := map[string]map[string]bool{}
	for _, rec := range p.rows {
		for col, value := range rec {
			if skip[strings.ToLower(col)] || value == nil {
				continue
			}
			if f, ok := value.(float64); ok && f != math.Trunc(f) {
				continue
			}
			if levels[col] == nil {
				levels[col] = map[string]bool{}
			}
			if len(levels[col]) <= len(p.rows)/3 {
				levels[col][asString(value)] = true
			}
		}
	}
	var cols []string
	for col, seen := range levels {
		if len(seen) >= 2 && len(seen) <= len(p.rows)/3 {
			cols = append(cols, col)
		}
	}
	sort.Strings(cols)
	current := append([]string{}, p.stamps...)
	repeats := func(keys []string) int {
		seen := make(map[string]bool, len(keys))
		for _, key := range keys {
			seen[key] = true
		}
		return len(keys) - len(seen)
	}
	left, chosen := repeats(current), []string{}
	for left > 0 && len(chosen) < 4 {
		best, bestLeft, bestKeys := "", left, current
		for _, col := range cols {
			keys := make([]string, len(current))
			for i := range current {
				keys[i] = current[i] + "\x00" + asString(p.rows[i][col])
			}
			if n := repeats(keys); n < bestLeft {
				best, bestLeft, bestKeys = col, n, keys
			}
		}
		if best == "" || left-bestLeft < max(1, len(p.rows)/100) {
			break
		}
		chosen, left, current = append(chosen, best), bestLeft, bestKeys
	}
	return chosen
}

func (p *seriesPanel) groupBy(cols []string) {
	p.keys = cols
	order := make([]int, len(p.rows))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool { return p.stamps[order[a]] < p.stamps[order[b]] })
	ids, next := map[string]int{}, map[int]int{}
	for _, i := range order {
		key := ""
		for _, col := range cols {
			key += asString(p.rows[i][col]) + "\x00"
		}
		if _, ok := ids[key]; !ok {
			ids[key] = len(ids)
		}
		p.series[i], p.place[i] = ids[key], next[ids[key]]
		next[ids[key]]++
	}
}

// sliceSample is one slice against the rest, with how many independent readings
// each side is worth.
type sliceSample struct {
	in, rest             []float64
	inWorth, restWorth   float64
	inSeries, restSeries []int
	inPlace, restPlace   []int
}

func (p *seriesPanel) split(slice map[string]any) sliceSample {
	member := make([]bool, len(p.rows))
	for i, rec := range p.rows {
		member[i] = SliceMatches(slice, rec)
	}
	use := p
	if p.ordered && len(p.keys) == 0 {
		// Every row has its own time, which also happens when several series report
		// a moment apart. The slice's own columns tell those series apart.
		cols := make([]string, 0, len(slice))
		for col := range slice {
			cols = append(cols, col)
		}
		sort.Strings(cols)
		byslice := *p
		byslice.series, byslice.place = make([]int, len(p.rows)), make([]int, len(p.rows))
		byslice.groupBy(cols)
		if byslice.correlation(member, true) > p.correlation(member, true) {
			use = &byslice
		}
	}
	if use.ordered && use.slicesTime(member) {
		use, member = use.byMoment(member)
	}
	s := sliceSample{}
	for i, v := range use.values {
		if member[i] {
			s.in, s.inSeries, s.inPlace = append(s.in, v), append(s.inSeries, use.series[i]), append(s.inPlace, use.place[i])
		} else {
			s.rest, s.restSeries, s.restPlace = append(s.rest, v), append(s.restSeries, use.series[i]), append(s.restPlace, use.place[i])
		}
	}
	s.inWorth, s.restWorth = float64(len(s.in)), float64(len(s.rest))
	if !use.ordered {
		return s
	}
	if r := use.correlation(member, use == p || len(use.keys) > 0); r > 0 {
		s.inWorth = independentReadings(s.inSeries, s.inPlace, r)
		s.restWorth = independentReadings(s.restSeries, s.restPlace, r)
	}
	return s
}

// slicesTime reports whether the slice is a stretch or a kind of time, such as a
// month or a weekday, rather than some of the things measured at each time.
func (p *seriesPanel) slicesTime(member []bool) bool {
	rest := map[string]bool{}
	for i, in := range member {
		if !in {
			rest[p.stamps[i]] = true
		}
	}
	rows, shared := 0, 0
	for i, in := range member {
		if in {
			rows++
			if rest[p.stamps[i]] {
				shared++
			}
		}
	}
	return rows > 0 && shared*2 < rows
}

// byMoment averages the rows of each moment. Everything measured then shares
// that moment's luck, so a hundred stores on one day are one reading about the day.
func (p *seriesPanel) byMoment(member []bool) (*seriesPanel, []bool) {
	type cell struct {
		stamp string
		in    bool
	}
	sums, counts := map[cell]float64{}, map[cell]int{}
	order := []cell{}
	for i, v := range p.values {
		at := cell{p.stamps[i], member[i]}
		if counts[at] == 0 {
			order = append(order, at)
		}
		sums[at] += v
		counts[at]++
	}
	if len(order) == len(p.values) {
		return p, member
	}
	sort.SliceStable(order, func(a, b int) bool { return order[a].stamp < order[b].stamp })
	out, members := &seriesPanel{ordered: true}, make([]bool, len(order))
	for i, at := range order {
		out.values = append(out.values, sums[at]/float64(counts[at]))
		out.stamps = append(out.stamps, at.stamp)
		out.place = append(out.place, i)
		members[i] = at.in
	}
	out.series, out.rows = make([]int, len(order)), make([]map[string]any, len(order))
	return out, members
}

// correlation is how well one reading predicts the next in the same series. It
// comes from the rows outside the slice, because a real change inside the slice
// also makes neighbours look alike. Movement that every series shares, such as a
// weekly cycle, is taken out first.
func (p *seriesPanel) correlation(member []bool, peers bool) float64 {
	values := append([]float64{}, p.values...)
	if peers {
		sums, counts := map[string]float64{}, map[string]int{}
		for i, v := range p.values {
			if !member[i] {
				sums[p.stamps[i]] += v
				counts[p.stamps[i]]++
			}
		}
		for i := range values {
			if n := counts[p.stamps[i]]; n >= serialMinPeers {
				values[i] -= sums[p.stamps[i]] / float64(n)
			}
		}
	}
	if r, ok := p.lagOne(values, member, false); ok {
		return r
	}
	r, _ := p.lagOne(values, member, true)
	return r
}

func (p *seriesPanel) lagOne(values []float64, member []bool, inside bool) (float64, bool) {
	count := 0
	for _, s := range p.series {
		count = max(count, s+1)
	}
	lines := make([][]float64, count)
	order := make([]int, 0, len(values))
	for i := range values {
		if member[i] == inside {
			order = append(order, i)
		}
	}
	sort.SliceStable(order, func(a, b int) bool { return p.place[order[a]] < p.place[order[b]] })
	for _, i := range order {
		lines[p.series[i]] = append(lines[p.series[i]], values[i])
	}
	var found []float64
	for _, line := range lines {
		if len(line) < serialMinLength {
			continue
		}
		mean, cross, total := meanOf(line), 0.0, 0.0
		for i, v := range line {
			total += (v - mean) * (v - mean)
			if i > 0 {
				cross += (v - mean) * (line[i-1] - mean)
			}
		}
		r := 0.0
		if total > 0 {
			r = cross / total
			// Short series understate it.
			r += (1 + 3*math.Max(r, 0)) / float64(len(line))
		}
		found = append(found, r)
	}
	if len(found) == 0 {
		return 0, false
	}
	sort.Float64s(found)
	mid := found[len(found)/2]
	if len(found)%2 == 0 {
		mid = (mid + found[len(found)/2-1]) / 2
	}
	return math.Min(math.Max(mid, 0), serialMaxCorr), true
}

// independentReadings is how many unrelated readings would pin down an average
// as well as these do, when neighbours in a series correlate by r.
func independentReadings(series, place []int, r float64) float64 {
	groups := map[int][]int{}
	for i, s := range series {
		groups[s] = append(groups[s], place[i])
	}
	reach := 1
	for w := r; w > 0.005; w *= r {
		reach++
	}
	powers := make([]float64, reach+1)
	powers[0] = 1
	for i := 1; i <= reach; i++ {
		powers[i] = powers[i-1] * r
	}
	worth := 0.0
	for _, places := range groups {
		sort.Ints(places)
		n := float64(len(places))
		total := n
		for i := range places {
			for j := i + 1; j < len(places) && places[j]-places[i] <= reach; j++ {
				total += 2 * powers[places[j]-places[i]]
			}
		}
		worth += n * n / total
	}
	return worth
}

// readingsInRowWorth is independentReadings for one unbroken series of n.
func readingsInRowWorth(n int, r float64) float64 {
	total, w := float64(n), r
	for lag := 1; lag < n && w > 0.005; lag++ {
		total += 2 * float64(n-lag) * w
		w *= r
	}
	return float64(n) * float64(n) / total
}

// meanDifferencePValue is Welch's test, with each side counted at its worth.
func (s sliceSample) meanDifferencePValue() float64 {
	return learning.WelchTTestEffective(s.in, s.rest, s.inWorth, s.restWorth)
}

// ratePValue is Fisher's exact test, with each side counted at its worth.
func (s sliceSample) ratePValue(inHits, restHits int) float64 {
	a, n := scaledCount(inHits, len(s.in), s.inWorth)
	b, m := scaledCount(restHits, len(s.rest), s.restWorth)
	return learning.FisherExactTwoSided(a, n-a, b, m-b)
}

func scaledCount(hits, n int, worth float64) (int, int) {
	if n == 0 || worth >= float64(n) {
		return hits, n
	}
	total := max(1, int(math.Round(worth)))
	return int(math.Round(float64(hits) * float64(total) / float64(n))), total
}
