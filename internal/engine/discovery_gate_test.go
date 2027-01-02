package engine

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func gateRecords(n int, shift float64) []map[string]any {
	var out []map[string]any
	for i := 0; i < n; i++ {
		for j, store := range []string{"S1", "S2", "S3"} {
			value := 5 + float64((i*7+j*3)%5)
			if store == "S2" {
				value += shift
			}
			out = append(out, map[string]any{"id": fmt.Sprintf("%s-%d", store, i), "store_id": store, "value": value})
		}
	}
	return out
}

func gateHit(store string) detectedPattern {
	return detectedPattern{Mechanism: "slice_difference", Slice: map[string]any{"store_id": store}, Measure: "value"}
}

func TestSwarmHoldoutUsesCandidateSQLSchema(t *testing.T) {
	f, err := Open(filepath.Join(t.TempDir(), "factory.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	partition := []map[string]any{}
	holdout := []map[string]any{}
	for i := 0; i < 24; i++ {
		partition = append(partition,
			map[string]any{"id": fmt.Sprintf("a-%d", i), "group": "a", "value": 1.0},
			map[string]any{"id": fmt.Sprintf("b-%d", i), "group": "b", "value": 20.0},
		)
		holdout = append(holdout,
			map[string]any{"id": fmt.Sprintf("ha-%d", i), "group": "a", "value": 1.0},
			map[string]any{"id": fmt.Sprintf("hb-%d", i), "group": "b", "value": 20.0},
		)
	}
	schema, err := discoverySQLSchemaFrom(partition)
	if err != nil {
		t.Fatal(err)
	}
	if schema.Aliases["group"] != "sql_group" {
		t.Fatalf("partition alias = %#v", schema.Aliases)
	}
	query := "SELECT sql_group, AVG(CAST(value AS REAL)) AS effect, COUNT(*) AS n FROM records GROUP BY sql_group"
	found, err := f.executeDiscoveryPlan(context.Background(), DiscoveryQueryPlan{Kind: "sql", SQL: query, Measure: "value", SliceKeys: []string{"group"}, SQLSchema: schema}, model.Domain{}, InvestigationRequest{}, partition)
	if err != nil {
		t.Fatal(err)
	}
	var cand detectedPattern
	for _, hit := range found {
		if fmt.Sprint(hit.Slice["group"]) == "b" {
			cand = hit
		}
	}
	if cand.Mechanism == "" || len(cand.SQLSchema.Names) == 0 {
		t.Fatalf("partition SQL finding lost its schema: %#v", found)
	}
	allDiscovery := append([]map[string]any{}, partition...)
	allDiscovery = append(allDiscovery, map[string]any{"id": "other", "group": "c", "sql_group": "unrelated", "value": 3.0})
	wrong, err := discoverySQLSchemaFrom(allDiscovery)
	if err != nil {
		t.Fatal(err)
	}
	if wrong.Aliases["group"] == cand.SQLSchema.Aliases["group"] {
		t.Fatal("the wider discovery schema should rename the group alias")
	}
	d := model.Domain{ID: "gate", PatternVocab: model.PatternVocab{SliceKeys: []string{"group"}}}
	run := model.InvestigationRun{ID: "inv-sql-schema", DomainID: d.ID}
	got := f.confirmSwarmPatterns(context.Background(), d, run, "snap", []detectedPattern{cand}, allDiscovery, holdout, model.DatasetSnapshot{}, InvestigationRequest{Measures: []string{"value"}})
	if len(got) == 0 {
		t.Fatal("holdout confirmation rebuilt the SQL schema from other partitions")
	}
}

func TestSwarmConfirmKeepsHoldoutAfterRunDeadline(t *testing.T) {
	f, err := Open(filepath.Join(t.TempDir(), "factory.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	d := model.Domain{ID: "gate", PatternVocab: model.PatternVocab{SliceKeys: []string{"store_id"}}}
	discovery, holdout := gateRecords(24, 6), gateRecords(20, 6)
	schema, err := discoverySQLSchemaFrom(discovery)
	if err != nil {
		t.Fatal(err)
	}
	query := "SELECT store_id, AVG(CAST(value AS REAL)) AS effect, COUNT(*) AS support FROM records GROUP BY store_id"
	found, err := f.executeDiscoveryPlan(context.Background(), DiscoveryQueryPlan{Kind: "sql", SQL: query, Measure: "value", SliceKeys: []string{"store_id"}, SQLSchema: schema}, d, InvestigationRequest{}, discovery)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) < 3 {
		t.Fatalf("expected three SQL findings, got %#v", found)
	}
	for i := range found {
		found[i].PValue = 1e-9
		found[i].QueryKind = "sql"
		found[i].Query = query
		found[i].SQLSchema = schema
		found[i].Measure = "value"
		found[i].SliceKeys = []string{"store_id"}
	}
	run := model.InvestigationRun{ID: "inv-deadline", DomainID: d.ID}
	live := f.confirmSwarmPatterns(context.Background(), d, run, "snap", found, discovery, holdout, model.DatasetSnapshot{}, InvestigationRequest{Measures: []string{"value"}})
	if len(live) == 0 {
		t.Fatal("live confirmation found no patterns")
	}
	expired, cancel := context.WithCancel(context.Background())
	cancel()
	got := f.confirmSwarmPatterns(expired, d, run, "snap", found, discovery, holdout, model.DatasetSnapshot{}, InvestigationRequest{Measures: []string{"value"}})
	if len(got) != len(live) {
		t.Fatalf("expired context confirmed %d, live confirmed %d", len(got), len(live))
	}
}

func TestSwarmConfirmNeedsEBHAndRecordsTheCorrection(t *testing.T) {
	f, err := Open(filepath.Join(t.TempDir(), "factory.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	d := model.Domain{ID: "gate", PatternVocab: model.PatternVocab{SliceKeys: []string{"store_id"}}}
	discovery, holdout := gateRecords(30, 6), gateRecords(30, 6)
	confirm := func(p float64, records []map[string]any) []map[string]any {
		hit := gateHit("S2")
		hit.QueryKind, hit.Effect, hit.Support, hit.PValue = "tool", 6, 30, p
		run := model.InvestigationRun{ID: fmt.Sprintf("inv-%g-%d", p, len(records)), DomainID: d.ID}
		return f.confirmSwarmPatterns(context.Background(), d, run, "snap", []detectedPattern{hit}, records, holdout, model.DatasetSnapshot{}, InvestigationRequest{Measures: []string{"value"}})
	}
	if got := confirm(0.01, discovery); len(got) != 0 {
		t.Fatalf("Benjamini-Yekutieli alone must not confirm: %#v", got)
	}
	if got := confirm(1e-9, gateRecords(30, 0)); len(got) != 0 {
		t.Fatalf("a slice below the effect floor must not confirm: %#v", got)
	}
	got := confirm(1e-9, discovery)
	if len(got) != 1 {
		t.Fatalf("a clear shift must confirm: %#v", got)
	}
	raw, err := f.Store.Get("pattern", fmt.Sprint(got[0]["pattern_id"]))
	if err != nil {
		t.Fatal(err)
	}
	saved, err := decode[PatternValidation](raw)
	if err != nil || saved.Correction != "benjamini_yekutieli" {
		t.Fatalf("the saved pattern must name the correction that ran: %q %v", saved.Correction, err)
	}
}
