package engine_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

func TestSwarmChargesActualSpendNotTheEstimate(t *testing.T) {
	f := openFactory(t)
	d := defineDiscoveryDomain(t, f, model.PatternVocab{SliceKeys: []string{"store_id", "sku"}, Mechanisms: []string{"phantom_inventory"}})
	run, err := f.StartInvestigation(engine.InvestigationRequest{
		DomainID: d.ID, Question: "actual spend", Records: discoveryStarlarkFixtureRecords(),
		Measures: []string{"sales_qty"}, GroupBy: []string{"store_id"},
		Swarm: true, PartitionBy: []string{"store_id"}, Wait: true, MaxRounds: 1, MaxWallMS: 60000,
	})
	if err != nil {
		t.Fatal(err)
	}
	parts, err := f.ListInvestigationPartitions(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	estimated := 0.0
	for _, part := range parts {
		estimated += part.EstimatedCost
	}
	if estimated <= 0 {
		t.Fatalf("expected partition estimates: %#v", parts)
	}
	if run.CostUSD == estimated {
		t.Fatalf("swarm charged the estimate %.6f instead of actual spend", estimated)
	}
	if run.TokensUsed <= 0 && run.CostUSD <= 0 {
		t.Fatalf("actual spend was not recorded: %#v", run)
	}
}

func TestHoldoutRejectionIsNotRememberedAsValidated(t *testing.T) {
	f := openFactory(t)
	d := defineDiscoveryDomain(t, f, model.PatternVocab{SliceKeys: []string{"store_id"}, Mechanisms: []string{"slice_difference"}})
	discovery := []map[string]any{}
	holdout := []map[string]any{}
	for i := 0; i < 12; i++ {
		discovery = append(discovery, map[string]any{"id": fmt.Sprintf("d%d", i), "store_id": "S1", "sales_qty": 2.0})
		discovery = append(discovery, map[string]any{"id": fmt.Sprintf("e%d", i), "store_id": "S2", "sales_qty": 20.0})
		holdout = append(holdout, map[string]any{"id": fmt.Sprintf("h%d", i), "store_id": "S1", "sales_qty": 8.0})
		holdout = append(holdout, map[string]any{"id": fmt.Sprintf("k%d", i), "store_id": "S2", "sales_qty": 8.0})
	}
	run, err := f.StartInvestigation(engine.InvestigationRequest{
		DomainID: d.ID, Question: "which store differs", Records: discovery, HoldoutRecords: holdout,
		Measures: []string{"sales_qty"}, GroupBy: []string{"store_id"},
		Swarm: true, Wait: true, MaxRounds: 1, MaxWallMS: 60000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(run.ConfirmedPatterns) != 0 {
		t.Fatalf("holdout with no difference confirmed %#v", run.ConfirmedPatterns)
	}
	rows, err := f.ListDiscoveryMemory(d.ID, "validated", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("unconfirmed finding stored as validated: %#v", rows)
	}
	failed, err := f.ListDiscoveryMemory(d.ID, "failed", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(failed) == 0 {
		t.Fatal("holdout rejection was not stored as failed")
	}
	for _, row := range failed {
		if row.Measure != "sales_qty" {
			t.Fatalf("failed memory lost the measure: %#v", row)
		}
	}
}

func TestConfirmedMemoryStoresTheMeasure(t *testing.T) {
	f := openFactory(t)
	d := defineDiscoveryDomain(t, f, model.PatternVocab{SliceKeys: []string{"store_id"}, Mechanisms: []string{"slice_difference"}})
	discovery, holdout := shiftRecords("sales_qty", 6), shiftRecords("sales_qty", 6)
	run, err := f.StartInvestigation(engine.InvestigationRequest{
		DomainID: d.ID, Question: "which store differs", Records: discovery, HoldoutRecords: holdout,
		Measures: []string{"sales_qty"}, GroupBy: []string{"store_id"},
		Swarm: true, Wait: true, MaxRounds: 1, MaxWallMS: 60000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(run.ConfirmedPatterns) == 0 {
		t.Fatalf("expected a confirmed finding: %#v", run)
	}
	rows, err := f.ListDiscoveryMemory(d.ID, "", "")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, row := range rows {
		if row.Kind != "validated" && row.Kind != "quirk" {
			continue
		}
		found = true
		if row.Measure != "sales_qty" {
			t.Fatalf("validated memory stored measure %q: %#v", row.Measure, row)
		}
	}
	if !found {
		t.Fatalf("confirmed finding was not remembered: %#v", rows)
	}

	costDiscovery, costHoldout := shiftRecords("cost", 6), shiftRecords("cost", 6)
	costRun, err := f.StartInvestigation(engine.InvestigationRequest{
		DomainID: d.ID, Question: "which store differs on cost", Records: costDiscovery, HoldoutRecords: costHoldout,
		Measures: []string{"cost"}, GroupBy: []string{"store_id"},
		Swarm: true, Wait: true, MaxRounds: 1, MaxWallMS: 60000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(costRun.ConfirmedPatterns) == 0 {
		t.Fatalf("expected a confirmed cost finding: %#v", costRun)
	}
	rows, err = f.ListDiscoveryMemory(d.ID, "validated", "")
	if err != nil {
		t.Fatal(err)
	}
	measures := map[string]bool{}
	for _, row := range rows {
		measures[row.Measure] = true
		if row.Measure == "<nil>" || row.Measure == "" {
			t.Fatalf("validated memory missing measure: %#v", row)
		}
	}
	if !measures["sales_qty"] || !measures["cost"] {
		t.Fatalf("measures overwrote each other: %#v", rows)
	}
}

func shiftRecords(measure string, shift float64) []map[string]any {
	var out []map[string]any
	for i := 0; i < 30; i++ {
		for j, store := range []string{"S1", "S2", "S3"} {
			value := 5 + float64((i*7+j*3)%5)
			if store == "S2" {
				value += shift
			}
			out = append(out, map[string]any{"id": fmt.Sprintf("%s-%s-%d", measure, store, i), "store_id": store, measure: value})
		}
	}
	return out
}

func TestFailedMemoryKeepsEachSlice(t *testing.T) {
	f := openFactory(t)
	d := defineDiscoveryDomain(t, f, model.PatternVocab{SliceKeys: []string{"store_id"}})
	for _, storeID := range []string{"S1", "S9"} {
		if _, err := f.WriteDiscoveryMemory(model.DiscoveryMemoryEntry{
			DomainID: d.ID, Kind: "failed", Source: "llm", Mechanism: "slice_difference", Measure: "sales_qty",
			Slice: map[string]any{"store_id": storeID}, Statement: "store " + storeID + " sells less", Verified: false,
		}); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := f.ListDiscoveryMemory(d.ID, "failed", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("failed slices collapsed: %#v", rows)
	}
}

func TestDiscoveryMemoryPersistsAcrossRunsAndRefusesUnverifiedWrites(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	if _, err := f.WriteDiscoveryMemory(model.DiscoveryMemoryEntry{
		DomainID: d.ID, Kind: "validated", Statement: "unverified", Verified: false,
	}); err == nil {
		t.Fatal("agent write of unverified validated memory must be refused")
	}
	if _, err := f.WriteDiscoveryMemory(model.DiscoveryMemoryEntry{
		DomainID: d.ID, Kind: "validated", Source: "llm", Statement: "model synthesis", Verified: true,
	}); err == nil {
		t.Fatal("LLM synthesis must not be stored as a validated finding")
	}
	if _, err := f.WriteDiscoveryMemory(model.DiscoveryMemoryEntry{
		DomainID: d.ID, Kind: "validated", Source: "code", Statement: "store S2 drop", Mechanism: "slice_difference",
		Measure: "sales_qty", Slice: map[string]any{"store_id": "S2"}, Verified: true,
		InvestigationID: "inv-prior", EvidenceHash: "abc",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteDiscoveryMemory(model.DiscoveryMemoryEntry{
		DomainID: d.ID, Kind: "quirk", Statement: "holiday spike", Mechanism: "seasonality_break",
		Verified: true, InvestigationID: "inv-prior",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteDiscoveryMemory(model.DiscoveryMemoryEntry{
		DomainID: d.ID, Kind: "failed", Source: "llm", Statement: "dead end", Mechanism: "slice_difference",
		Verified: false, InvestigationID: "inv-prior",
	}); err != nil {
		t.Fatal(err)
	}

	rows, err := f.ListDiscoveryMemory(d.ID, "", "")
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]bool{}
	for _, row := range rows {
		kinds[row.Kind] = true
		if strings.Contains(strings.ToLower(row.Statement), "holdout") {
			t.Fatalf("memory stored a holdout answer: %#v", row)
		}
	}
	for _, kind := range []string{"validated", "quirk", "failed"} {
		if !kinds[kind] {
			t.Fatalf("missing %s memory: %#v", kind, rows)
		}
	}

	other := f.WithTenant(store.WithTenant(context.Background(), "tenant-b"))
	hidden, err := other.ListDiscoveryMemory(d.ID, "", "")
	if err == nil && len(hidden) != 0 {
		t.Fatalf("tenant leak: %#v", hidden)
	}
	leaked, listErr := other.Store.ListDiscoveryMemory(d.ID, "", "")
	if listErr != nil {
		t.Fatal(listErr)
	}
	if len(leaked) != 0 {
		t.Fatalf("tenant leak: %#v", leaked)
	}
}

func TestDiscoveryRunRecordsHypothesisTraces(t *testing.T) {
	f := openFactory(t)
	d := defineDiscoveryDomain(t, f, model.PatternVocab{SliceKeys: []string{"store_id", "sku"}, Mechanisms: []string{"phantom_inventory"}})
	// Enough hours that each store still shows its own gap once the holdout is set
	// aside.
	var records []map[string]any
	for hour := 0; hour < 48; hour++ {
		qty := 4.0
		if hour >= 12 {
			qty = 0
		}
		ts := fmt.Sprintf("2026-03-%02dT%02d:00:00Z", 1+hour/24, hour%24)
		records = append(records,
			map[string]any{"id": fmt.Sprintf("r%d", hour), "store_id": "S2", "sku": "SKU-G1", "sales_qty": qty, "ts": ts},
			map[string]any{"id": fmt.Sprintf("c%d", hour), "store_id": "S1", "sku": "SKU-D1", "sales_qty": 5.0, "ts": ts})
	}
	run, err := f.StartInvestigation(engine.InvestigationRequest{
		DomainID: d.ID, Question: "find phantom inventory", Records: records,
		Measures: []string{"sales_qty"}, GroupBy: []string{"store_id", "sku"},
		Swarm: true, PartitionBy: []string{"store_id"}, Wait: true, MaxRounds: 1, MaxWallMS: 60000,
	})
	if err != nil {
		t.Fatal(err)
	}
	traces, err := f.ListDiscoveryTraces(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(traces) == 0 {
		t.Fatalf("expected hypothesis traces for %s status=%s", run.ID, run.Status)
	}
	for _, tr := range traces {
		if tr.Verdict == "" {
			t.Fatalf("trace missing verdict: %#v", tr)
		}
	}
}

func TestDiscoveryBudgetStopsAndKeepsSpend(t *testing.T) {
	f := openFactory(t)
	d := defineDiscoveryDomain(t, f, model.PatternVocab{SliceKeys: []string{"store_id", "sku"}, Mechanisms: []string{"phantom_inventory"}})
	run, err := f.StartInvestigation(engine.InvestigationRequest{
		DomainID: d.ID, Question: "budget", Records: discoveryStarlarkFixtureRecords(),
		Measures: []string{"sales_qty"}, GroupBy: []string{"store_id"},
		Swarm: true, PartitionBy: []string{"store_id"}, Wait: true, MaxRounds: 1,
		MaxCostUSD: 0.0000001, MaxTokens: 8, MaxWallMS: 30000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != model.InvestigationBudget && run.StopReason != "max_tokens" && run.StopReason != "max_cost_usd" && run.StopReason != "hard_budget_cap" && run.StopReason != "budget_exhausted" {
		t.Fatalf("expected budget stop: %#v", run)
	}
	if run.CostUSD < 0 {
		t.Fatalf("spend %#v", run)
	}
}

func TestDiscoveryMemoryAndBudgetPostgres(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	f, err := engine.Open(dsn, offline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	d := define(t, f)
	if _, err := f.WriteDiscoveryMemory(model.DiscoveryMemoryEntry{
		DomainID: d.ID, Kind: "failed", Statement: "pg dead end", Verified: true,
	}); err != nil {
		t.Fatal(err)
	}
	rows, err := f.ListDiscoveryMemory(d.ID, "failed", "")
	if err != nil || len(rows) == 0 {
		t.Fatalf("postgres memory: %v %#v", err, rows)
	}
}

func TestDiscoveryMemorySQLiteRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mem.db")
	f, err := engine.Open(path, offline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	d := define(t, f)
	if _, err := f.WriteDiscoveryMemory(model.DiscoveryMemoryEntry{
		DomainID: d.ID, Kind: "quirk", Statement: "seasonal", Mechanism: "seasonality_break", Verified: true,
	}); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	f, err = engine.Open(path, offline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	rows, err := f.ListDiscoveryMemory(d.ID, "quirk", "")
	if err != nil || len(rows) != 1 {
		t.Fatalf("reopen: %v %#v", err, rows)
	}
}
