package discovery

import (
	"fmt"
	"math/rand"
	"testing"
)

func noisyHoldout(n int, seed int64) []map[string]any {
	rng := rand.New(rand.NewSource(seed))
	var out []map[string]any
	for i := 0; i < n; i++ {
		for _, store := range []string{"S1", "S2", "S3"} {
			out = append(out, map[string]any{
				"id": fmt.Sprintf("%s-%d", store, i), "store_id": store,
				"value": 10 + rng.NormFloat64(),
			})
		}
	}
	return out
}

func TestHoldoutRejectsNoisySliceWithSupportAndWeakP(t *testing.T) {
	holdout := noisyHoldout(12, 3)
	hit := Pattern{Mechanism: "slice_difference", Slice: map[string]any{"store_id": "S2"}, Measure: "value", Effect: 2, Support: 12, PValue: 0.4, QueryKind: "starlark"}
	found := []Pattern{{Mechanism: "slice_difference", Slice: map[string]any{"store_id": "S2"}, Measure: "value", Effect: 0.1, Support: 12, PValue: 0.4}}
	if HoldoutSupportsQuery(hit, found, holdout) {
		t.Fatal("a noisy holdout with support >= 2 and p > 0.05 must not confirm")
	}
	if holdoutSupportsFound(hit, holdout, found) {
		t.Fatal("holdoutSupportsFound must not pass on support alone")
	}
	if HoldoutSupportsSlice(hit, holdout) {
		t.Fatal("a noisy holdout slice must not confirm")
	}
	real := gateRecords(12, 6)
	strong := gateHit("S2")
	strong.Effect = 6
	strong.PValue = 1e-6
	if !HoldoutSupportsSlice(strong, real) {
		t.Fatal("a real holdout shift must still confirm")
	}
}

func TestHoldoutDirectionIsCheckedWhenAnEffectIsZero(t *testing.T) {
	holdout := gateRecords(12, 6)
	cand := gateHit("S2")
	cand.Effect = 0
	cand.PValue = 1e-6
	found := []Pattern{{Mechanism: cand.Mechanism, Slice: cand.Slice, Measure: "value", Effect: 0, Support: 12, PValue: 1e-6}}
	if HoldoutSupportsQuery(cand, found, holdout) || holdoutSupportsFound(cand, holdout, found) {
		t.Fatal("a zero discovery effect must not skip the direction check")
	}
	cand.Effect = 6
	found[0].Effect = 0
	if !HoldoutSupportsQuery(cand, found, holdout) {
		t.Fatal("a zero query effect must still confirm when the holdout direction matches discovery")
	}
	cand.Effect = -6
	if HoldoutSupportsQuery(cand, found, holdout) {
		t.Fatal("holdout direction must agree with the discovery effect")
	}
}

func TestLevelShiftHoldoutNeedsARealPostShiftTest(t *testing.T) {
	var holdout []map[string]any
	for i := 0; i < 12; i++ {
		holdout = append(holdout, map[string]any{"series_id": "chain-demand", "value": 10 + float64(i%3), "ts": fmt.Sprintf("2026-03-04T%02d:00:00Z", i)})
	}
	weak := Pattern{Mechanism: "regime_shift", Slice: map[string]any{"series_id": "chain-demand"}, Measure: "value", LevelShift: true, Effect: 0.05, Support: 12}
	if HoldoutEffectAgrees(weak, holdout) || HoldoutSupportsSlice(weak, holdout) {
		t.Fatal("eight holdout rows must not confirm a level shift by themselves")
	}
	var shifted []map[string]any
	for i := 0; i < 12; i++ {
		shifted = append(shifted, map[string]any{"series_id": "chain-demand", "value": 30.0, "ts": fmt.Sprintf("2026-03-04T%02d:00:00Z", i)})
	}
	strong := Pattern{Mechanism: "regime_shift", Slice: map[string]any{"series_id": "chain-demand"}, Measure: "value", LevelShift: true, Effect: 20, Support: 12, BeforeLevel: 10, AfterLevel: 30}
	if !HoldoutSupportsSlice(strong, shifted) {
		t.Fatal("a settled post-shift holdout must confirm a real level shift")
	}
	var reverted []map[string]any
	for i := 0; i < 12; i++ {
		reverted = append(reverted, map[string]any{"series_id": "chain-demand", "value": 10.0, "ts": fmt.Sprintf("2026-03-04T%02d:00:00Z", i)})
	}
	if HoldoutSupportsSlice(strong, reverted) {
		t.Fatal("a series that went back to the old level must not confirm the shift")
	}
}

func TestRandomSeriesRarelyPassTheLevelShiftCheck(t *testing.T) {
	passed := 0
	const trials = 400
	for seed := int64(1); seed <= trials; seed++ {
		rng := rand.New(rand.NewSource(seed))
		var records []map[string]any
		for i := 0; i < 30; i++ {
			records = append(records, map[string]any{"series_id": "a", "ts": fmt.Sprintf("%05d", i), "value": rng.NormFloat64()})
		}
		hit := Pattern{Mechanism: "regime_shift", Slice: map[string]any{"series_id": "a"}, Measure: "value", LevelShift: true}
		if DiscoveryEffectPasses(hit, records, "value") {
			passed++
		}
	}
	if passed > trials*8/100 {
		t.Fatalf("%d of %d random series passed the level-shift check", passed, trials)
	}
}

func TestEventOverHoldoutNeedsTheSliceToReturn(t *testing.T) {
	short := []map[string]any{
		{"store_id": "S2", "ticket_count": 1.0},
		{"store_id": "S2", "ticket_count": 1.0},
	}
	hit := Pattern{Mechanism: "ticket_burst", Slice: map[string]any{"store_id": "S2"}, Measure: "ticket_count", EventOver: true, Effect: 8}
	if sliceStillReports(hit, short) || HoldoutSupportsSlice(hit, short) {
		t.Fatal("two holdout rows must not confirm a past event")
	}
	_, later := ticketRows(1, 0)
	if !HoldoutSupportsSlice(hit, later) {
		t.Fatal("a past event must confirm when later rows have returned to the rest")
	}
	var still []map[string]any
	for hour := 0; hour < 24; hour++ {
		for _, store := range []string{"S1", "S2", "S3"} {
			count := 1.0
			if store == "S2" {
				count = 12
			}
			still = append(still, map[string]any{"store_id": store, "ticket_count": count})
		}
	}
	if HoldoutSupportsSlice(hit, still) {
		t.Fatal("a past event must not confirm while the burst is still going")
	}
}
