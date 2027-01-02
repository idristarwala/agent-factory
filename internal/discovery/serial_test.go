package discovery

import (
	"fmt"
	"math"
	"math/rand"
	"testing"
	"time"
)

// relatedRows is a set of stores with nothing going on. Each store drifts on its
// own, so a day looks like the day before it. When shared is set, all stores
// move together instead.
func relatedRows(rng *rand.Rand, stores, days int, r float64, shared bool) []map[string]any {
	rows := []map[string]any{}
	level := make([]float64, stores+1)
	for i := range level {
		level[i] = rng.NormFloat64()
	}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for day := 0; day < days; day++ {
		for i := range level {
			level[i] = r*level[i] + math.Sqrt(1-r*r)*rng.NormFloat64()
		}
		at := start.AddDate(0, 0, day)
		half := "first"
		if day >= days/2 {
			half = "second"
		}
		for s := 0; s < stores; s++ {
			value := level[s]
			if shared {
				value = level[stores] + 0.3*rng.NormFloat64()
			}
			rows = append(rows, map[string]any{
				"id": fmt.Sprintf("%d-%d", day, s), "ts": at.Format(time.RFC3339), "store": fmt.Sprintf("s%d", s),
				"weekday": at.Weekday().String(), "half": half, "sales": 20 + value,
			})
		}
	}
	return rows
}

func TestRelatedReadingsDoNotLookLikeFindings(t *testing.T) {
	t.Parallel()
	const trials = 400
	for _, tc := range []struct {
		name   string
		stores int
		r      float64
		shared bool
		slice  map[string]any
	}{
		{"unrelated", 6, 0, false, map[string]any{"store": "s1"}},
		{"related", 6, 0.6, false, map[string]any{"store": "s1"}},
		{"strongly related", 6, 0.85, false, map[string]any{"store": "s1"}},
		{"two stores", 2, 0.8, false, map[string]any{"store": "s1"}},
		{"stretch of one series", 1, 0.8, false, map[string]any{"half": "second"}},
		{"stretch all stores share", 6, 0.8, true, map[string]any{"half": "second"}},
		{"weekday", 6, 0.8, true, map[string]any{"weekday": "Monday"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rng := rand.New(rand.NewSource(7))
			found := 0
			for i := 0; i < trials; i++ {
				rows := relatedRows(rng, tc.stores, 90, tc.r, tc.shared)
				if discoverySlicePValue(Pattern{Mechanism: "slice_difference", Slice: tc.slice}, rows, "sales") <= 0.05 {
					found++
				}
			}
			share := float64(found) / trials
			t.Logf("found something in %.1f%% of quiet data sets", 100*share)
			if share > 0.08 {
				t.Fatalf("%.1f%% of quiet data sets gave a finding at the 5%% level", 100*share)
			}
		})
	}
}

func TestRelatedReadingsDoNotLookLikeALevelShift(t *testing.T) {
	t.Parallel()
	const trials = 300
	for _, days := range []int{45, 120} {
		rng := rand.New(rand.NewSource(3))
		found := 0
		for i := 0; i < trials; i++ {
			values := seriesFromRecords(relatedRows(rng, 1, days, 0.8, false), "sales")
			if p, _ := levelShiftTest(values, bestSplit(values)); p <= 0.05 {
				found++
			}
		}
		if share := float64(found) / trials; share > 0.08 {
			t.Errorf("%.1f%% of quiet series of %d days gave a level shift at the 5%% level", 100*share, days)
		}
	}
}

// A correction that hides real problems would be no use.
func TestRelatedReadingsStillShowARealDifference(t *testing.T) {
	rng := rand.New(rand.NewSource(5))
	found := 0
	for i := 0; i < 50; i++ {
		rows := relatedRows(rng, 6, 90, 0.5, false)
		for _, row := range rows {
			if row["store"] == "s1" {
				row["sales"] = row["sales"].(float64) - 1.5
			}
		}
		if discoverySlicePValue(Pattern{Slice: map[string]any{"store": "s1"}}, rows, "sales") <= 0.001 {
			found++
		}
	}
	if found < 45 {
		t.Fatalf("a drop of 1.5 standard deviations was found in only %d of 50 data sets", found)
	}
}
