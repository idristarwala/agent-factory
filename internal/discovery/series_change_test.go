package discovery

import (
	"fmt"
	"math"
	"math/rand"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
)

const seriesTestHours = 72

func stampAt(hour int) string {
	return time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(hour) * time.Hour).Format("2006-01-02T15:04:05Z")
}

// manySeries gives each series its own level and noise, then lets change edit a
// reading.
func manySeries(seed int64, count int, change func(series, hour int, value float64) float64) []map[string]any {
	rng := rand.New(rand.NewSource(seed))
	levels := make([]float64, count)
	for i := range levels {
		levels[i] = 30 + 10*rng.Float64()
	}
	rows := []map[string]any{}
	for hour := 0; hour < seriesTestHours; hour++ {
		for i, level := range levels {
			value := level + rng.NormFloat64()
			if change != nil {
				value = change(i, hour, value)
			}
			rows = append(rows, map[string]any{"ts": stampAt(hour), "site": fmt.Sprintf("s%d", i), "kind": "all", "value": value})
		}
	}
	return rows
}

func TestPooledSeriesShowNoChange(t *testing.T) {
	for seed := int64(1); seed <= 40; seed++ {
		rows := manySeries(seed, 6, nil)
		keys := []string{"series_id", "site"}
		if !poolsSeries(rows, keys, "value") {
			t.Fatal("six sites at one time are not one series")
		}
		for _, row := range rows {
			row["series_id"] = "load"
		}
		if !poolsSeries(rows, keys, "value") {
			t.Fatal("one shared series_id does not make six sites one series")
		}
		if poolsSeries(rows, []string{"series_id"}, "value") {
			t.Fatal("rows that only a shared series_id describes are that series")
		}
		if found := seriesChanges(rows, []string{"kind", "site"}, "value"); len(found) != 0 {
			t.Fatalf("seed %d: steady sites with different levels are not a change: %#v", seed, found)
		}
	}
}

func TestSeriesChangesNamesWhatChanged(t *testing.T) {
	noise := rand.New(rand.NewSource(9))
	shapes := map[string]func(since int, value float64) float64{
		"regime_shift": func(_ int, v float64) float64 { return v + 12 },
		"trend_shift":  func(since int, v float64) float64 { return v + 0.7*float64(since) },
		"seasonality_break": func(since int, v float64) float64 {
			return v + 8*math.Sin(2*math.Pi*float64(since)/8)
		},
		"variance_spike": func(_ int, v float64) float64 { return v + 8*noise.NormFloat64() },
	}
	for want, shape := range shapes {
		rows := manySeries(3, 5, func(series, hour int, value float64) float64 {
			if series == 2 && hour >= 34 {
				return shape(hour-34, value)
			}
			return value
		})
		found := seriesChanges(rows, []string{"kind", "site"}, "value")
		if len(found) != 1 || found[0].Mechanism != want || found[0].Slice["site"] != "s2" {
			t.Errorf("%s: got %#v", want, found)
		}
	}
}

func TestSplitSeriesNeedsAColumnThatSeparatesThem(t *testing.T) {
	rows := manySeries(1, 3, nil)
	if got := splitSeries(rows, []string{"kind"}, "value"); got != nil {
		t.Fatalf("one shared label cannot separate three sites: %d", len(got))
	}
	if got := splitSeries(rows, []string{"kind", "site"}, "value"); len(got) != 3 {
		t.Fatalf("got %d series", len(got))
	}
	delete(rows[4], "ts")
	if got := splitSeries(rows, []string{"site"}, "value"); got != nil {
		t.Fatal("a row without a time cannot be placed in a series")
	}
}

func TestShadowsOfOneJumpAreDropped(t *testing.T) {
	rows := manySeries(4, 6, func(series, _ int, value float64) float64 {
		// The same usual level everywhere, so only the jump differs.
		value = math.Mod(value, 1)
		if series == 0 {
			return value + 30
		}
		return value
	})
	found := []Pattern{}
	for i := 0; i < 6; i++ {
		found = append(found, Pattern{Mechanism: "level_gap", Slice: map[string]any{"site": fmt.Sprintf("s%d", i)}, Measure: "value"})
	}
	kept := dropShadows(found, rows, "value", []string{"site"})
	if len(kept) != 1 || kept[0].Slice["site"] != "s0" {
		t.Fatalf("five sites only mirror the jump at s0: %#v", kept)
	}
}

func TestStandingDifferencesAreNotFindings(t *testing.T) {
	rows := manySeries(5, 6, nil)
	all := splitSeries(rows, []string{"site"}, "value")
	for i := 0; i < 6; i++ {
		if standsOut(Pattern{Slice: map[string]any{"site": fmt.Sprintf("s%d", i)}}, all, "value") {
			t.Fatalf("site s%d is inside the usual spread of the sites", i)
		}
	}
	far := manySeries(5, 6, func(series, _ int, value float64) float64 {
		if series == 1 {
			return value + 90
		}
		return value
	})
	if !standsOut(Pattern{Slice: map[string]any{"site": "s1"}}, splitSeries(far, []string{"site"}, "value"), "value") {
		t.Fatal("a site far outside the usual spread stands out")
	}
}

func TestOneChangeGetsOneName(t *testing.T) {
	rows := manySeries(6, 3, nil)
	slice := map[string]any{"site": "s1"}
	tool := func(name string) Pattern {
		return Pattern{Mechanism: name, Slice: slice, Measure: "value", LevelShift: true, QueryKind: "tool"}
	}
	pack := func(name string) Pattern {
		return Pattern{Mechanism: name, Slice: map[string]any{"site": "s1", "kind": "all"}, Measure: "value", QueryKind: "starlark"}
	}
	for _, tc := range []struct {
		found []Pattern
		want  string
	}{
		{[]Pattern{tool("regime_shift"), pack("site_outage")}, "site_outage"},
		{[]Pattern{tool("trend_shift"), pack("regime_shift")}, "trend_shift"},
		{[]Pattern{{Mechanism: "slice_difference", Slice: slice, Measure: "value"}, tool("variance_spike")}, "variance_spike"},
	} {
		got := oneNamePerChange(tc.found, rows, "value")
		if len(got) != 1 || got[0].Mechanism != tc.want {
			t.Errorf("want %s, got %#v", tc.want, got)
		}
	}
}

func TestSwingChangesAreRepeatedOnLaterRows(t *testing.T) {
	rng := rand.New(rand.NewSource(8))
	wide := manySeries(7, 5, func(series, _ int, value float64) float64 {
		if series == 3 {
			return value + 7*rng.NormFloat64()
		}
		return value
	})
	hit := Pattern{Mechanism: "variance_spike", Slice: map[string]any{"site": "s3"}, SliceKeys: []string{"site"}, Measure: "value", Effect: 4, LevelShift: true}
	if !HoldoutEffectAgrees(hit, wide) {
		t.Fatal("the site still swings more than the others")
	}
	if HoldoutEffectAgrees(hit, manySeries(7, 5, nil)) {
		t.Fatal("the site is calm again, so later rows do not repeat the change")
	}
}

func TestAClimbStaysAClimbBesideTheLevelCheckOfAPack(t *testing.T) {
	vocab := model.PatternVocab{SliceKeys: []string{"site"}, Detectors: []model.PatternDetector{
		{Mechanism: "regime_shift", GroupBy: []string{"site"}, Metric: "value", Rule: "mean_shift", Threshold: 5, MinRun: 6},
	}}
	rows := manySeries(3, 5, func(series, hour int, value float64) float64 {
		if series == 2 && hour >= 30 {
			return value + 0.7*float64(hour-30)
		}
		return value
	})
	step := seriesChanges(rows, vocab.SliceKeys, "value")
	_, level, err := (&Loop{}).RunDetectorBaseline(t.Context(), model.Domain{PatternVocab: vocab}, Request{}, rows)
	if err != nil || len(level) != 1 {
		t.Fatalf("the pack's check must find the level: %v %#v", err, level)
	}
	both := append(level, step...)
	if got := oneNamePerChange(both, rows, "value"); len(got) != 1 || got[0].Mechanism != "trend_shift" {
		t.Fatalf("a climb stays a climb beside the pack's own level check: %#v", got)
	}
}
