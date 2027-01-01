package discovery

import (
	"fmt"
	"math/rand"
	"testing"
)

// clinicRecords holds two kinds of row with no column hints. One site's waits
// jump halfway through, and one clinic's visits stop for a while.
func clinicRecords(broken bool) []map[string]any {
	rng := rand.New(rand.NewSource(4))
	out := []map[string]any{}
	for hour := 0; hour < 60; hour++ {
		at := fmt.Sprintf("2026-05-%02dT%02d:00:00Z", 1+hour/24, hour%24)
		for _, site := range []string{"north", "south", "west"} {
			wait := 20 + rng.Float64()*4
			if broken && site == "west" && hour >= 30 {
				wait += 15
			}
			out = append(out, map[string]any{"table": "waits", "ts": at, "site": site, "wait_minutes": wait})
			visits := float64(5 + rng.Intn(4))
			if broken && site == "south" && hour >= 10 && hour < 34 {
				visits = 0
			}
			out = append(out, map[string]any{"table": "visits", "ts": at, "site": site, "clinic": site + "-a", "visits": visits})
		}
	}
	return out
}

func TestDiscoveryProfileFindsColumnsAndSignalsWithoutHints(t *testing.T) {
	tables := ProfileDiscoveryTables(clinicRecords(true), nil)
	if len(tables) != 2 {
		t.Fatalf("tables %#v", tables)
	}
	for _, table := range tables {
		if table.Time != "ts" || len(table.Measures) != 1 || len(table.Dims) == 0 {
			t.Fatalf("table %s: time %q dims %v measures %v", table.Name, table.Time, table.Dims, table.Measures)
		}
	}
	want := map[string]bool{"level_change_over_time wait_minutes map[site:west]": true, "run_of_zeros visits map[clinic:south-a site:south]": true}
	for _, sig := range ScanDiscoverySignals(tables) {
		delete(want, fmt.Sprint(sig.Shape, " ", sig.Measure, " ", sig.Slice))
	}
	if len(want) != 0 {
		t.Fatalf("missing signals %v", want)
	}
}

func TestDiscoveryProfileGroupsRowsWithoutATableName(t *testing.T) {
	records := []map[string]any{}
	for i := 0; i < 10; i++ {
		records = append(records, map[string]any{"ts": fmt.Sprint(i), "site": "a", "cost": 1.0}, map[string]any{"ts": fmt.Sprint(i), "ward": "b", "beds": 2.0})
	}
	if tables := ProfileDiscoveryTables(records, nil); len(tables) != 2 {
		t.Fatalf("got %d tables", len(tables))
	}
}
