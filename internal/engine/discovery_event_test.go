package engine

import (
	"fmt"
	"math"
	"math/rand"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

// ticketRows has two ordinary stores and one with a burst from hour 20 to 38. The
// burst is over long before the later rows start.
func ticketRows(seed int64, burst float64) (discovery, later []map[string]any) {
	rng := rand.New(rand.NewSource(seed))
	for hour := 0; hour < 96; hour++ {
		for _, store := range []string{"S1", "S2", "S3"} {
			count := float64(1 + rng.Intn(2))
			if store == "S2" && hour >= 20 && hour < 38 {
				count += burst
			}
			row := map[string]any{"ts": fmt.Sprintf("2026-03-%02dT%02d:00:00Z", 1+hour/24, hour%24), "store_id": store, "pos_version": "pos-1", "service_node": "gateway", "ticket_count": count}
			if hour < 72 {
				discovery = append(discovery, row)
			} else {
				later = append(later, row)
			}
		}
	}
	return discovery, later
}

func TestABurstThatIsOverIsConfirmedAndLabeled(t *testing.T) {
	// The later rows are ordinary, so whether their average is a little above or
	// below the other stores must not decide anything.
	for seed := int64(1); seed <= 8; seed++ {
		f, err := Open(filepath.Join(t.TempDir(), "factory.db"), providers.NewOffline(), clock.NewFrozen())
		if err != nil {
			t.Fatal(err)
		}
		d, _, err := f.Define(DefineInput{
			Goal: "find patterns", Authorities: map[string][]string{"owner": {"decide", "act", "policy"}},
			People: []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner"}}}, AllowedAnswers: []string{"yes", "no"}, AllowedActions: []string{"mark"},
			CaseDefinition: "row", Risk: "low", SpendingLimit: 50, HMax: 0.05, ExpertTimeLimit: 20,
			Sources: []map[string]any{{"name": "x"}}, Checks: []map[string]any{{"name": "format"}},
			PatternVocab: model.PatternVocab{
				Mechanisms: []string{"ticket_burst"},
				Detectors:  []model.PatternDetector{{Mechanism: "ticket_burst", GroupBy: []string{"store_id"}, Metric: "ticket_count", Rule: "threshold_cross", Threshold: 8, MinRun: 3}},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		discovery, later := ticketRows(seed, 9)
		result, err := f.ConfirmDiscovery(d.ID, discovery, later)
		_ = f.Close()
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Confirmed) != 1 || result.Confirmed[0]["event_over"] != true || result.Confirmed[0]["reason"] != eventOverReason {
			t.Fatalf("seed %d: %#v", seed, result.Confirmed)
		}
	}
}

func TestOrdinaryLaterRowsDoNotConfirmAFinding(t *testing.T) {
	hit := detectedPattern{Mechanism: "slice_difference", Slice: map[string]any{"store_id": "S2"}, Measure: "ticket_count", Effect: 2, Support: 72, QueryKind: "starlark"}
	passed := 0
	for seed := int64(1); seed <= 40; seed++ {
		_, later := ticketRows(seed, 0)
		if holdoutSupportsQuery(hit, nil, later) {
			passed++
		}
	}
	if passed > 4 {
		t.Fatalf("%d of 40 ordinary holdouts confirmed a finding", passed)
	}
	_, later := ticketRows(1, 0)
	for _, rec := range later {
		if rec["store_id"] == "S2" {
			rec["ticket_count"] = rec["ticket_count"].(float64) + 2
		}
	}
	if !holdoutSupportsQuery(hit, nil, later) {
		t.Fatal("a difference that repeats must be confirmed")
	}
}

func TestOnlyAClearStartAndStopIsAPastEvent(t *testing.T) {
	event := func(values []float64) bool {
		// The p-value is taken as passed, so this tests the shape on its own.
		return endedEvent(detectedPattern{Slice: map[string]any{"series": "a"}, PValue: 1e-9}, seriesRecords(values), "value")
	}
	block := func(from, to int, by float64) []float64 {
		rng, out := rand.New(rand.NewSource(5)), make([]float64, 72)
		for i := range out {
			out[i] = 20 + rng.NormFloat64()
			if i >= from && i < to {
				out[i] += by
			}
		}
		return out
	}
	for name, c := range map[string]struct {
		values []float64
		want   bool
	}{
		"burst":            {block(20, 26, 15), true},
		"long stockout":    {block(12, 60, -20), true},
		"schedule":         {append(append(block(4, 8, 15)[:24], block(4, 8, 15)[:24]...), block(4, 8, 15)[:24]...), false},
		"still going":      {block(20, 72, 15), false},
		"over at the end":  {block(60, 71, 15), false},
		"two readings":     {block(20, 22, 15), false},
		"there from start": {block(0, 30, 15), false},
	} {
		if got := event(c.values); got != c.want {
			t.Errorf("%s: got %v", name, got)
		}
	}
	if endedEvent(detectedPattern{Slice: map[string]any{"series": "a"}, PValue: 0.01}, seriesRecords(block(20, 26, 15)), "value") {
		t.Error("weak evidence is not enough when later data cannot repeat the event")
	}

	// Data that wanders or cycles has high and low stretches, but no event.
	for name, step := range map[string]func(rng *rand.Rand, i int, last float64) float64{
		"noise":      func(rng *rand.Rand, _ int, _ float64) float64 { return rng.NormFloat64() },
		"wandering":  func(rng *rand.Rand, _ int, last float64) float64 { return last + rng.NormFloat64() },
		"persistent": func(rng *rand.Rand, _ int, last float64) float64 { return 0.9*last + rng.NormFloat64() },
		"daily cycle": func(rng *rand.Rand, i int, _ float64) float64 {
			return 5*math.Sin(float64(i)/24*2*math.Pi) + rng.NormFloat64()
		},
		"counts": func(rng *rand.Rand, _ int, _ float64) float64 { return float64(rng.Intn(4)) },
	} {
		rng, wrong := rand.New(rand.NewSource(9)), 0
		for run := 0; run < 1000; run++ {
			values, last := make([]float64, 72), 0.0
			for i := range values {
				last = step(rng, i, last)
				values[i] = last
			}
			if event(values) {
				wrong++
			}
		}
		if wrong > 5 {
			t.Errorf("%s: %d of 1000 series without an event were called one", name, wrong)
		}
		t.Logf("%s: %d of 1000", name, wrong)
	}
}

func TestAPastEventIsNotALastingShift(t *testing.T) {
	discovery, _ := ticketRows(1, 9)
	found := []detectedPattern{}
	for _, mechanism := range []string{"regime_shift", "ticket_burst"} {
		found = append(found, detectedPattern{Mechanism: mechanism, Slice: map[string]any{"store_id": "S2"}, Measure: "ticket_count", QueryKind: discoveryKindClaim})
	}
	got := verifyDiscoveryFindings(found, discovery, DiscoveryQueryPlan{Measure: "ticket_count"})
	if len(got) != 1 || got[0].Mechanism != "ticket_burst" || !got[0].EventOver {
		t.Fatalf("the store went back to normal, so its level did not shift: %#v", got)
	}
}

// comparedRecords is one row per series and hour, with S1 as the comparison.
func comparedRecords(rest, slice []float64) []map[string]any {
	out := []map[string]any{}
	for store, values := range map[string][]float64{"S1": rest, "S2": slice} {
		for i, v := range values {
			out = append(out, map[string]any{"ts": fmt.Sprintf("%05d", i), "store_id": store, "value": v})
		}
	}
	return out
}

func TestALastingDifferenceWithABlipIsNotAPastEvent(t *testing.T) {
	series := func(n int, level, wobble float64, from, to int, by float64) []float64 {
		out := make([]float64, n)
		for i := range out {
			out[i] = level + wobble*float64(i%3-1)
			if i >= from && i < to {
				out[i] += by
			}
		}
		return out
	}
	for name, c := range map[string]struct {
		rest, slice []float64
		over        bool
	}{
		"blip against the difference":   {series(72, 100, 1, 0, 0, 0), series(72, 10, 0.1, 30, 36, 1), false},
		"blip along the difference":     {series(72, 100, 1, 0, 0, 0), series(72, 10, 0.1, 30, 36, -5), false},
		"constant slice, clear blip":    {series(72, 10, 0, 0, 0, 0), series(72, 0, 0, 30, 36, 1), false},
		"constant slice, tiny blip":     {series(72, 1, 0, 0, 0, 0), series(72, 1, 0, 30, 36, 0.01), false},
		"stockout, nothing varies":      {series(72, 10, 0, 0, 0, 0), series(72, 10, 0, 25, 45, -10), true},
		"stockout in a different store": {series(72, 20, 1, 0, 0, 0), series(72, 18, 1, 25, 45, -18), true},
	} {
		hit := gateHit("S2")
		found := verifyDiscoveryFindings([]detectedPattern{hit}, comparedRecords(c.rest, c.slice), DiscoveryQueryPlan{Measure: "value"})
		if len(found) != 1 && (c.over || name != "constant slice, tiny blip") {
			t.Errorf("%s: the slice differs and must be found: %#v", name, found)
			continue
		}
		if len(found) == 1 && found[0].EventOver != c.over {
			t.Errorf("%s: event over = %v", name, found[0].EventOver)
		}
		// Later the slice looks like the rest. That refutes a lasting difference.
		later := comparedRecords(c.rest, c.rest)
		if len(found) == 1 && holdoutSupportsSlice(found[0], later) != c.over {
			t.Errorf("%s: later data must refute only a lasting difference", name)
		}
	}
}

func TestAnExactSeparationStillCountsAsAnEvent(t *testing.T) {
	// Every value on both sides is constant, so Welch returns exactly zero.
	rest, slice := make([]float64, 72), make([]float64, 72)
	hit := gateHit("S2")
	for i := range rest {
		rest[i], slice[i] = 10, 4
	}
	if p := discoverySlicePValue(hit, comparedRecords(rest, slice), "value"); p <= 0 || p > 1e-200 {
		t.Fatalf("an exact separation needs a tiny p-value above zero, got %g", p)
	}
	for i := range slice {
		if slice[i] = 10; i >= 25 && i < 45 {
			slice[i] = 1e6
		}
	}
	hit.PValue = 0
	if !endedEvent(hit, comparedRecords(rest, slice), "value") {
		t.Fatal("a p-value of zero is the strongest evidence, not a missing one")
	}
}

func TestASavedPastEventKeepsItsLabel(t *testing.T) {
	f, err := Open(filepath.Join(t.TempDir(), "factory.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	d := model.Domain{ID: "gate", PatternVocab: model.PatternVocab{SliceKeys: []string{"store_id"}}}
	discovery, later := ticketRows(1, 9)
	hit := detectedPattern{Mechanism: "ticket_burst", Slice: map[string]any{"store_id": "S2"}, Measure: "ticket_count", QueryKind: discoveryKindClaim}
	found := verifyDiscoveryFindings([]detectedPattern{hit}, discovery, DiscoveryQueryPlan{Measure: "ticket_count"})
	if len(found) != 1 || !found[0].EventOver {
		t.Fatalf("%#v", found)
	}
	got := f.confirmSwarmPatterns(d, model.InvestigationRun{ID: "inv-1", DomainID: d.ID}, "snap", found, discovery, later, model.DatasetSnapshot{})
	if len(got) != 1 {
		t.Fatalf("the burst must be confirmed: %#v", got)
	}
	view, err := f.GetPatternReview(fmt.Sprint(got[0]["pattern_id"]))
	if err != nil {
		t.Fatal(err)
	}
	if !view.EventOver || view.Reason != eventOverReason {
		t.Fatalf("a reader must see that later data did not repeat it: %#v", view)
	}
	if view.Monitor != nil {
		t.Fatal("a past event must not be watched, because normal new rows would expire it")
	}
	list, err := f.ListPatternReviews(d.ID, "", "", 0)
	if err != nil || len(list) != 1 || !list[0].EventOver {
		t.Fatalf("%#v %v", list, err)
	}
}
