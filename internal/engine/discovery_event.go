package engine

import (
	"sort"

	"github.com/idristarwala/agent-factory/internal/learning"
)

const (
	// eventMinReadings is how many readings an event needs, and how many normal
	// ones must come before it and after it.
	eventMinReadings = 3
	// eventMinGap is how far the event must stand apart from every normal reading
	// of its own slice, in standard deviations of those readings.
	eventMinGap = 3.0
	// eventAlpha is stricter than the usual level, because later data cannot
	// repeat an event that is over.
	eventAlpha = learning.DefaultAlpha / 100
	// eventOverReason tells a reader what kind of confirmation this is.
	eventOverReason = "the event started and ended before the holdout, so later data cannot repeat it; it passed the stricter test for past events"
)

// endedEvent reports whether a finding is a past event: one unbroken stretch that
// stands far apart from every other reading of the slice, with normal readings
// before and after it. The holdout is later data, so it shows a slice that is back
// to normal and can neither repeat nor refute the event. A drift, a level shift
// that lasts, and scattered extremes do not qualify.
func endedEvent(hit detectedPattern, records []map[string]any, measure string, timeFields ...string) bool {
	if hit.PValue <= 0 || hit.PValue > eventAlpha {
		return false
	}
	values, ok := sliceSeries(hit, records, measure, timeFields...)
	if !ok || len(values) < profileMinRows {
		return false
	}
	// The widest gap between sorted readings separates the event from the rest.
	sorted := append([]float64{}, values...)
	sort.Float64s(sorted)
	at := 1
	for i := 2; i < len(sorted); i++ {
		if sorted[i]-sorted[i-1] > sorted[at]-sorted[at-1] {
			at = i
		}
	}
	gap, cut := sorted[at]-sorted[at-1], sorted[at]
	// The event can be the high side, such as a burst, or the low side, such as a
	// stockout. Only the side with normal readings before and after it can be one.
	return gap > 0 && (stretchInside(values, gap, func(v float64) bool { return v >= cut }) ||
		stretchInside(values, gap, func(v float64) bool { return v < cut }))
}

// stretchInside reports whether the marked readings are one unbroken stretch, with
// other readings on both sides, and the gap is wide next to how those vary.
func stretchInside(values []float64, gap float64, marked func(float64) bool) bool {
	from, to, size := -1, -1, 0
	normal := []float64{}
	for i, v := range values {
		if !marked(v) {
			normal = append(normal, v)
			continue
		}
		if from < 0 {
			from = i
		}
		to, size = i, size+1
	}
	return size >= eventMinReadings && to-from+1 == size && from >= eventMinReadings &&
		len(values)-1-to >= eventMinReadings && gap >= eventMinGap*spreadOf(normal)
}

// sliceSeries is the slice's readings in time order. It is not ok when a row has
// no time, because then nothing says what came first.
func sliceSeries(hit detectedPattern, records []map[string]any, measure string, timeFields ...string) ([]float64, bool) {
	timeFields = append(append([]string{}, timeFields...), "ts", "timestamp")
	type point struct {
		at  string
		val float64
	}
	points := []point{}
	for _, rec := range records {
		if val, ok := measureValue(rec, measure); ok && sliceMatches(hit.Slice, rec) {
			at := stampOf(rec, timeFields)
			if at == "" {
				return nil, false
			}
			points = append(points, point{at, val})
		}
	}
	sort.SliceStable(points, func(i, j int) bool { return points[i].at < points[j].at })
	values := make([]float64, len(points))
	for i, pt := range points {
		values[i] = pt.val
	}
	return values, true
}

// sliceStillReports asks only that the slice still has readings in the holdout.
func sliceStillReports(hit detectedPattern, holdout []map[string]any) bool {
	n := 0
	for _, rec := range holdout {
		if _, ok := measureValue(rec, hit.Measure); ok && sliceMatches(hit.Slice, rec) {
			n++
		}
	}
	return n >= 2
}
