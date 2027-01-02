package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/economics"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

// profitRecords has one store that loses little for certain and one that loses a
// lot less certainly.
func profitRecords(seed int64, days int) []map[string]any {
	rng := rand.New(rand.NewSource(seed))
	rows := []map[string]any{}
	for day := range days {
		for _, store := range []string{"S1", "S2", "S3", "S4", "S5", "small", "big"} {
			each, units := 10.0, 20+rng.NormFloat64()
			switch store {
			case "small":
				each, units = 0.5, units-8
			case "big":
				each, units = 200, units-3
			}
			rows = append(rows, map[string]any{"ts": fmt.Sprintf("2026-%02d-%02dT00:00:00Z", 1+day/28, 1+day%28), "store_id": store, "units": units, "expense_usd": each * (20 - units)})
		}
	}
	return rows
}

func TestConfirmedPatternsAreRankedByMoney(t *testing.T) {
	f, err := Open(filepath.Join(t.TempDir(), "factory.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	d := model.Domain{ID: "gate", PatternVocab: model.PatternVocab{SliceKeys: []string{"store_id"}}}
	found := []detectedPattern{}
	for i, store := range []string{"small", "big"} {
		found = append(found, detectedPattern{Mechanism: "high_expense", Slice: map[string]any{"store_id": store}, Measure: "expense_usd", QueryKind: "slice_claim", Support: 60, PValue: []float64{1e-12, 1e-9}[i], Effect: 1})
	}
	run := model.InvestigationRun{ID: "inv-money", DomainID: d.ID}
	got := f.confirmSwarmPatternVerdicts(context.Background(), d, run, "snap", found, profitRecords(1, 60), profitRecords(2, 30), model.DatasetSnapshot{}, InvestigationRequest{})
	for _, item := range got {
		impact, _ := item["impact"].(*economics.Impact)
		if big := fmt.Sprint(item["slice"]) == "map[store_id:big]"; !impact.Known() || impact.Currency != "USD" || big && impact.Amount.High >= 0 {
			t.Fatalf("impact = %+v", impact)
		}
		item["confirmed"] = true
	}
	ranked := confirmedSwarmPatterns(got)
	if len(ranked) != 2 || fmt.Sprint(ranked[0]["slice"]) != "map[store_id:big]" {
		t.Fatalf("ranked = %v", ranked)
	}
	// A stored finding keeps its impact.
	back, ok := patternFromRecord(patternRecord(detectedPattern{Mechanism: "m", Impact: economics.Unknown("no cost", "unit_cost")}))
	if !ok || back.Impact.Known() || back.Impact.Missing[0] != "unit_cost" {
		t.Fatalf("restored %+v", back.Impact)
	}
}

func TestEconomicsAreCheckedAndSurviveARestart(t *testing.T) {
	f := swarmSealFactory(t)
	d := swarmSealDomain(t, f)
	req := InvestigationRequest{DomainID: d.ID, Question: "Which store loses money?", Measures: []string{"units"}, GroupBy: []string{"store_id"}, Records: profitRecords(3, 40), Wait: true}
	req.Economics = &economics.Economics{Rates: map[string]float64{"unit_cost": -1}}
	if _, err := f.StartInvestigation(req); err == nil {
		t.Fatal("a negative cost was accepted")
	}
	req.Economics = &economics.Economics{Currency: "EUR", Rates: map[string]float64{"unit_margin": 2}}
	run, err := f.StartInvestigation(req)
	if err != nil {
		t.Fatal(err)
	}
	if len(run.Patterns) == 0 {
		t.Fatalf("no patterns: %+v", run)
	}
	impact, _ := run.Patterns[0]["impact"].(*economics.Impact)
	if !impact.Known() || impact.Currency != "EUR" {
		t.Fatalf("impact = %+v", impact)
	}
	raw, _ := json.Marshal(run)
	var stored model.InvestigationRun
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatal(err)
	}
	if back := requestFromRun(stored); back.Economics == nil || back.Economics.Rates["unit_margin"] != 2 {
		t.Fatalf("economics after a restart = %+v", back.Economics)
	}
}
