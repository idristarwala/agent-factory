package discovery

import (
	"fmt"
	"testing"
)

// One service fails for a while. The comparison tool also reports a healthy
// service as different from the rest, because the rest holds the failure.
func TestComparisonFindingsPassTheSliceDifferenceChecks(t *testing.T) {
	services := []string{"auth", "catalog", "orders", "payments", "search"}
	records := []map[string]any{}
	for hour := 0; hour < 48; hour++ {
		for i, service := range services {
			errors := float64((hour + i) % 3)
			if service == "payments" {
				errors += 8
			}
			records = append(records, map[string]any{
				"ts": fmt.Sprintf("2026-03-%02dT%02d:00:00Z", 1+hour/24, hour%24), "service": service, "error_count": errors,
			})
		}
	}
	plan := DiscoveryQueryPlan{SliceKeys: []string{"service"}, Measure: "error_count", TimeFields: []string{"ts"}}
	row := func(service string) map[string]any {
		slice := Slice{Dimensions: map[string]any{"service": service}}
		rate, rest := 0.6, 0.8
		return map[string]any{
			"slice": map[string]any{"dimensions": slice.Dimensions}, "support": 48, "p_value": 1e-9, "effect": 0.2,
			"mechanism": mechanismText(Candidate{Slice: slice, Rate: &rate, RestRate: &rest}, "error_count", Options{Outcome: "error_count"}),
		}
	}
	found := findingsFromToolResult("compare_records", []map[string]any{row("payments"), row("search")}, plan)
	if len(found) != 2 {
		t.Fatalf("findings = %d, want 2", len(found))
	}
	for _, hit := range found {
		if hit.Mechanism != "slice_difference" {
			t.Fatalf("mechanism = %q, want slice_difference", hit.Mechanism)
		}
	}
	kept := VerifyDiscoveryFindings(found, records, plan)
	if len(kept) != 1 || asString(kept[0].Slice["service"]) != "payments" {
		t.Fatalf("kept = %+v, want only the failing service", kept)
	}
}
