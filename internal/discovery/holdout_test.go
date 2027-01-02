package discovery

import (
	"fmt"
	"testing"
	"time"
)

func holdoutSeriesRecords(entities []string, hours int) []Record {
	var out []Record
	start := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	n := 0
	for h := 0; h < hours; h++ {
		for _, entity := range entities {
			n++
			out = append(out, Record{
				ID: fmt.Sprintf("r%d", n),
				Fields: map[string]any{
					"id":       fmt.Sprintf("r%d", n),
					"store_id": entity,
					"ts":       start.Add(time.Duration(h) * time.Hour).Format(time.RFC3339),
					"sales":    float64(h + 1),
				},
			})
		}
	}
	return out
}

func TestChronologicalHoldoutDoesNotLeakEarlierOrInterleavedRows(t *testing.T) {
	records := holdoutSeriesRecords([]string{"S1", "S2", "S3"}, 20)
	split, ok := SplitChronologicalHoldout(records, "ts")
	if !ok {
		t.Fatal("expected a chronological split")
	}
	if split.Kind != HoldoutKindChronologic {
		t.Fatalf("kind %s", split.Kind)
	}
	if ChronologicalHoldoutLeaks(split, "store_id") {
		t.Fatal("a holdout timestamp is earlier than or interleaved with training rows of the same series")
	}
	if len(split.Discovery) == 0 || len(split.Holdout) == 0 {
		t.Fatalf("empty side: discovery %d holdout %d", len(split.Discovery), len(split.Holdout))
	}
}

func TestEntityGroupedHoldoutKeepsEachEntityOnOneSide(t *testing.T) {
	var records []Record
	for _, store := range []string{"north", "south", "east", "west"} {
		for i := 0; i < 6; i++ {
			records = append(records, Record{
				ID:     fmt.Sprintf("%s-%d", store, i),
				Fields: map[string]any{"store": store, "delay_days": float64(i)},
			})
		}
	}
	split, ok := SplitEntityHoldout(records, "store")
	if !ok {
		t.Fatal("expected an entity-grouped split")
	}
	if EntityHoldoutLeaks(split, "store") {
		t.Fatal("an entity appears in both sides of an entity-grouped split")
	}
}

func TestInvestigationHoldoutPrefersTimeThenEntity(t *testing.T) {
	timed := SplitInvestigationHoldout(holdoutSeriesRecords([]string{"S1", "S2"}, 12))
	if timed.Kind != HoldoutKindChronologic || ChronologicalHoldoutLeaks(timed, "store_id") {
		t.Fatalf("timed records must split chronologically: %#v", timed)
	}
	var plain []Record
	for _, store := range []string{"a", "b", "c"} {
		for i := 0; i < 5; i++ {
			plain = append(plain, Record{ID: fmt.Sprintf("%s-%d", store, i), Fields: map[string]any{"store": store, "value": i}})
		}
	}
	grouped := SplitInvestigationHoldout(plain)
	if grouped.Kind != HoldoutKindStratified {
		t.Fatalf("records without time must hold out rows inside each entity: %#v", grouped)
	}
	seen := map[string]bool{}
	for _, rec := range grouped.Discovery {
		seen[entityValue(rec, grouped.EntityKey)] = true
	}
	for _, rec := range grouped.Holdout {
		if !seen[entityValue(rec, grouped.EntityKey)] {
			t.Fatal("every entity must appear in discovery so a finding about it can be checked")
		}
	}
}

func TestTimeFieldChoiceIsStable(t *testing.T) {
	var records []Record
	for i := 0; i < 8; i++ {
		stamp := fmt.Sprintf("2026-03-%02d", i+1)
		records = append(records, Record{ID: fmt.Sprintf("r%d", i), Fields: map[string]any{
			"order_date": stamp, "ship_date": stamp, "value": float64(i),
		}})
	}
	first := detectTimeField(records)
	for i := 0; i < 40; i++ {
		if got := detectTimeField(records); got != first {
			t.Fatalf("time field changed from %s to %s", first, got)
		}
	}
	split := SplitInvestigationHoldoutFor(records, []string{"ship_date"})
	if split.TimeField != "ship_date" {
		t.Fatalf("domain time field = %s", split.TimeField)
	}
}

func TestInterleavedModuloSplitWouldFailTheLeakCheck(t *testing.T) {
	records := holdoutSeriesRecords([]string{"S1", "S2"}, 10)
	leaky := HoldoutSplit{Kind: HoldoutKindChronologic, TimeField: "ts"}
	for i, rec := range records {
		if i%10 >= 7 {
			leaky.Holdout = append(leaky.Holdout, rec)
			continue
		}
		leaky.Discovery = append(leaky.Discovery, rec)
	}
	if !ChronologicalHoldoutLeaks(leaky, "store_id") {
		t.Fatal("the old interleaved split must fail the chronological leak check")
	}
}
