package engine

import (
	"fmt"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/discovery"
)

func TestSplitHoldoutIsChronologicalForTimedSeries(t *testing.T) {
	var records []discovery.Record
	start := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	n := 0
	for h := 0; h < 16; h++ {
		for _, store := range []string{"S1", "S2"} {
			n++
			records = append(records, discovery.Record{
				ID: fmt.Sprintf("r%d", n),
				Fields: map[string]any{
					"store_id": store,
					"ts":       start.Add(time.Duration(h) * time.Hour).Format(time.RFC3339),
					"sales":    float64(h),
				},
			})
		}
	}
	discoveryRecs, holdout, _, _ := splitHoldout(records)
	split := discovery.HoldoutSplit{Kind: discovery.HoldoutKindChronologic, TimeField: "ts", Discovery: discoveryRecs, Holdout: holdout}
	if discovery.ChronologicalHoldoutLeaks(split, "store_id") {
		t.Fatal("investigation holdout leaked earlier or interleaved timestamps")
	}
}

func TestSplitHoldoutGroupsEntitiesWhenRecordsHaveNoTime(t *testing.T) {
	var records []discovery.Record
	for _, store := range []string{"north", "south", "east"} {
		for i := 0; i < 8; i++ {
			records = append(records, discovery.Record{
				ID:     fmt.Sprintf("%s-%d", store, i),
				Fields: map[string]any{"store": store, "supplier": "acme", "delay_days": 1.0},
			})
		}
	}
	discoveryRecs, holdout, _, _ := splitHoldout(records)
	seen := map[string]bool{}
	for _, rec := range discoveryRecs {
		seen[rec.Fields["store"].(string)] = true
	}
	for _, rec := range holdout {
		if !seen[rec.Fields["store"].(string)] {
			t.Fatalf("store %v is missing from discovery, so a finding about it cannot be checked", rec.Fields["store"])
		}
	}
	if len(discoveryRecs) == 0 || len(holdout) == 0 {
		t.Fatal("expected both sides of the holdout")
	}
}
