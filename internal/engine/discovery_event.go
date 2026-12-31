package engine

import (
	"math"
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
	// eventMinShare is the least gap as a share of the normal level. Without it a
	// slice that never varies would turn any tiny blip into an event.
	eventMinShare = 0.1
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
// that lasts, and scattered extremes do not qualify. Nor does a slice whose normal
// readings hold most of its difference from the other rows: that difference is
// still going on, so later data can refute it.
func endedEvent(hit detectedPattern, records []map[string]any, measure string, timeFields ...string) bool {
	if hit.PValue > eventAlpha {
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
	for _, marked := range []func(float64) bool{
		func(v float64) bool { return v >= cut },
		func(v float64) bool { return v < cut },
	} {
		event, normal := stretchInside(values, gap, marked)
		if len(event) > 0 && eventExplains(event, normal, hit, records, measure) {
			return true
		}
	}
	return false
}

// eventExplains reports whether the event is what sets the slice apart from the
// other rows. The slice must differ in the event's direction. Without the event it
// must look like the rest, or keep less than half of the difference: a store that
// always sells a little more can still run out of stock. With no other rows there
// is nothing to check.
func eventExplains(event, normal []float64, hit detectedPattern, records []map[string]any, measure string) bool {
	in, rest := splitMeasure(hit, records, measure)
	if len(rest) < 2 {
		return true
	}
	if (meanOf(event) > meanOf(normal)) != (meanOf(in) > meanOf(rest)) {
		return false
	}
	standing, total := meanOf(normal)-meanOf(rest), meanOf(in)-meanOf(rest)
	return math.Abs(standing) < math.Abs(total-standing) ||
		learning.WelchTTest(normal, rest) > learning.DefaultAlpha ||
		!learning.PassesEffectSize(normal, rest, learning.DefaultEffectD, learning.DefaultCliff)
}

// stretchInside splits the readings into the marked ones and the normal ones. It
// returns nothing unless the marked readings are one unbroken stretch, with normal
// readings on both sides, and the gap is wide next to how those vary.
func stretchInside(values []float64, gap float64, marked func(float64) bool) (event, normal []float64) {
	from, to := -1, -1
	for i, v := range values {
		if !marked(v) {
			normal = append(normal, v)
			continue
		}
		if from < 0 {
			from = i
		}
		to, event = i, append(event, v)
	}
	if len(event) < eventMinReadings || to-from+1 != len(event) || from < eventMinReadings ||
		len(values)-1-to < eventMinReadings || gap <= 0 ||
		gap < math.Max(eventMinGap*spreadOf(normal), eventMinShare*math.Abs(meanOf(normal))) {
		return nil, nil
	}
	return event, normal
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
