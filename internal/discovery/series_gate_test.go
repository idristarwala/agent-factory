package discovery

import (
	"fmt"
	"math"
	"math/rand"
	"testing"
)

func storeRecords(change func(product string, hour int, cycle float64) float64) []map[string]any {
	rng := rand.New(rand.NewSource(7))
	records := []map[string]any{}
	for hour := 0; hour < 72; hour++ {
		for i, product := range []string{"P1", "P2", "P3", "P4", "P5", "P6"} {
			cycle := 3 * math.Sin(2*math.Pi*float64(hour%7)/7)
			records = append(records, map[string]any{
				"ts": fmt.Sprintf("2026-03-%02dT%02d:00:00Z", 1+hour/24, hour%24), "series_id": product,
				"store_id": fmt.Sprintf("S%d", 1+i%3), "sales": 30 + float64(i) + cycle + change(product, hour, cycle) + rng.NormFloat64(),
			})
		}
	}
	return records
}

var storePlan = DiscoveryQueryPlan{SliceKeys: []string{"series_id", "store_id"}, Measure: "sales", TimeFields: []string{"ts"}}

// A climb and a changed cycle are not steps. The checks for a step and the
// checks that compare averages must not reject them.
func TestVerificationKeepsClimbsAndChangedCycles(t *testing.T) {
	records := storeRecords(func(product string, hour int, cycle float64) float64 {
		switch {
		case hour < 36:
			return 0
		case product == "P2":
			return 0.7 * float64(hour-36)
		case product == "P5":
			return -2*cycle + 8*math.Sin(2*math.Pi*float64((hour+3)%7)/7)
		}
		return 0
	})
	got := map[string]string{}
	for _, hit := range VerifyDiscoveryFindings(seriesChanges(records, storePlan.SliceKeys, "sales", "ts"), records, storePlan) {
		got[asString(hit.Slice["series_id"])] = hit.Mechanism
	}
	if len(got) != 2 || got["P2"] != "trend_shift" || got["P5"] != "seasonality_break" {
		t.Fatalf("kept = %v, want the climb on P2 and the changed cycle on P5", got)
	}
}

// One product's change makes its whole store differ from the others. Only the
// product is a finding, unless the rest of the store differs too.
func TestStoreIsNotReportedForOneProductsChange(t *testing.T) {
	stores := func(wholeStore bool) map[string]bool {
		records := storeRecords(func(product string, hour int, _ float64) float64 {
			change := 0.0
			if product == "P2" && hour >= 36 {
				change += 25
			}
			if wholeStore && (product == "P2" || product == "P5") {
				change += 60
			}
			return change
		})
		found := seriesChanges(records, storePlan.SliceKeys, "sales", "ts")
		found = append(found, Pattern{Mechanism: "slice_difference", Slice: map[string]any{"store_id": "S2"}, Measure: "sales", QueryKind: "tool", Query: "compare_records", PValue: 1e-20})
		out := map[string]bool{}
		for _, hit := range VerifyDiscoveryFindings(found, records, storePlan) {
			out[hit.Mechanism] = true
		}
		return out
	}
	if got := stores(false); !got["regime_shift"] || got["slice_difference"] {
		t.Fatalf("one product changed: kept %v, want only its own shift", got)
	}
	if got := stores(true); !got["slice_difference"] {
		t.Fatalf("the whole store differs: kept %v, want the store", got)
	}
}
