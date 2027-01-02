package engine_test

import (
	"fmt"
	"testing"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
)

// A swarm reports a few slices out of all the ones its partitions and rounds
// compared. Each verdict must be corrected for all of them.
func TestSwarmCountsComparisonsOverPartitionsAndRounds(t *testing.T) {
	f := openFactory(t)
	d := defineDiscoveryDomain(t, f, model.PatternVocab{SliceKeys: []string{"region", "store_id"}})
	var records []map[string]any
	for hour := 0; hour < 48; hour++ {
		for store := 0; store < 20; store++ {
			wait := 10 + float64((hour*7+store*13)%5)
			if store == 7 {
				wait += 15
			}
			records = append(records, map[string]any{
				"id": fmt.Sprintf("r%d-%d", hour, store), "ts": fmt.Sprintf("2026-03-%02dT%02d:00:00Z", 1+hour/24, hour%24),
				"region": fmt.Sprintf("R%d", store%2), "store_id": fmt.Sprintf("S%02d", store), "wait": wait,
			})
		}
	}
	run, err := f.StartInvestigation(engine.InvestigationRequest{
		DomainID: d.ID, Question: "where are waits longer", Records: records, Measures: []string{"wait"},
		GroupBy: []string{"region", "store_id"}, PartitionBy: []string{"region"}, Swarm: true, Wait: true, MaxRounds: 1, MaxWallMS: 60000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if run.HypothesesTested < 20 {
		t.Fatalf("20 stores were compared and %d comparisons counted: %s %s", run.HypothesesTested, run.Status, run.Error)
	}
	stored, err := f.GetInvestigation(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.HypothesesTested != run.HypothesesTested {
		t.Fatalf("a resumed run would lose its count: %d and %d", stored.HypothesesTested, run.HypothesesTested)
	}
	if len(run.ConfirmedPatterns) == 0 {
		t.Fatalf("the store that differs must be confirmed: %#v", run)
	}
	for _, row := range run.ConfirmedPatterns {
		if fmt.Sprint(row["hypothesis_count"]) == "" || row["hypothesis_count"].(int) < run.HypothesesTested {
			t.Fatalf("the correction must use every comparison: %#v", row)
		}
		if row["path"] == "pack_detector" || row["checks"] == nil {
			t.Fatalf("a finding must carry the checks behind it: %#v", row)
		}
	}
}
