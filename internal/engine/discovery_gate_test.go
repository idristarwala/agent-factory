package engine

import (
	"context"
	"fmt"
	"math"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

// gateRecords gives store S2 the value shift and leaves S1 and S3 alike.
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

func TestDiscoveryIgnoresStatisticsThatArriveWithAFinding(t *testing.T) {
	records := gateRecords(30, 0)
	fake := gateHit("S1")
	fake.PValue, fake.Support, fake.Effect, fake.QueryKind = 1e-12, 9999, 50, discoveryKindClaim
	scored := scoreDiscoveryFindings([]detectedPattern{fake}, records, DiscoveryQueryPlan{})
	if scored[0].PValue < 0.05 || scored[0].Support != 30 || math.Abs(scored[0].Effect) > 1 {
		t.Fatalf("claimed statistics survived: %#v", scored[0])
	}
	if got := verifyDiscoveryFindings([]detectedPattern{fake}, records, DiscoveryQueryPlan{}); len(got) != 0 {
		t.Fatalf("a fabricated p-value passed: %#v", got)
	}
	fake.QueryKind, fake.Query = "starlark", "result = []"
	if got := verifyDiscoveryFindings([]detectedPattern{fake}, records, DiscoveryQueryPlan{}); len(got) != 0 {
		t.Fatalf("a p-value printed by a script passed: %#v", got)
	}
}

type claimProvider struct{ findings []any }

func (claimProvider) Name() string { return "scripted-discovery" }

func (p claimProvider) Complete(_ context.Context, _ providers.Request) (providers.Response, error) {
	return providers.Response{Parsed: map[string]any{"kind": "starlark", "findings": p.findings}}, nil
}

func TestDiscoveryClaimWithoutQueryIsTestedOnBothSplits(t *testing.T) {
	f, err := Open(filepath.Join(t.TempDir(), "factory.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	claim := map[string]any{"mechanism": "slice_difference", "slice": map[string]any{"store_id": "S2"}, "p_value": 1e-12, "support": 5, "effect": -9.0}
	f.Provider = claimProvider{findings: []any{claim}}
	d := model.Domain{ID: "gate", PatternVocab: model.PatternVocab{SliceKeys: []string{"store_id"}}}
	records := gateRecords(30, 6)
	plan, found, err := f.RunDiscoverySpecialist(context.Background(), d, InvestigationRequest{Measures: []string{"value"}}, records, "all")
	if err != nil {
		t.Fatal(err)
	}
	if plan.Path != discoveryPathModelPlan || plan.Kind != discoveryKindClaim {
		t.Fatalf("plan %#v", plan)
	}
	var hit detectedPattern
	for _, got := range found {
		if got.Slice["store_id"] == "S2" {
			hit = got
		}
	}
	if hit.Effect < 5 || hit.Support != 30 {
		t.Fatalf("the slice must carry measured statistics: %#v", hit)
	}
	replicate := func(cand detectedPattern, holdout []map[string]any) bool {
		ok, _, err := f.replicateDiscoveryHoldout(candidateQueryPlan(cand, []string{"store_id"}), cand, holdout, d, InvestigationRequest{})
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !replicate(hit, gateRecords(12, 6)) {
		t.Fatal("a real shift must replicate")
	}
	if replicate(hit, gateRecords(12, 0)) || replicate(hit, gateRecords(12, -6)) {
		t.Fatal("a holdout without the shift, or with the opposite shift, must not replicate")
	}
	if _, err := f.executeDiscoveryPlan(context.Background(), DiscoveryQueryPlan{Kind: "starlark"}, d, InvestigationRequest{}, records); err == nil {
		t.Fatal("a plan without a query must not run the pack script")
	}
}

func TestDiscoverySeriesSkipsNullAndTextCells(t *testing.T) {
	records := []map[string]any{
		{"ts": "a", "value": nil, "sales_qty": nil},
		{"ts": "b", "value": 4.0},
		{"ts": "c", "value": "n/a"},
		{"ts": "d", "value": "2026-03-01"},
		{"ts": "e", "value": "6.5"},
		{"ts": "f"},
	}
	if got := seriesFromRecords(records, "value"); len(got) != 2 || got[0] != 4 || got[1] != 6.5 {
		t.Fatalf("series %v", got)
	}
	if got := seriesStampAt(records, "value", 1); got != "e" {
		t.Fatalf("stamp %q", got)
	}
	if got := firstPresentMeasure(records, "sales_qty", "value"); got != "value" {
		t.Fatalf("a column of nulls is not present, got %q", got)
	}
	in, rest := splitMeasure(detectedPattern{Slice: map[string]any{"ts": "a"}}, records, "value")
	if len(in) != 0 || len(rest) != 2 {
		t.Fatalf("split %v %v", in, rest)
	}
}

func TestDiscoveryVerifyNeedsBothCorrectionsAndTheEffectFloor(t *testing.T) {
	// 0.0009 < p < 0.05 clears Benjamini-Yekutieli for one finding, but its
	// e-value stays below 1/alpha.
	weak := gateRecords(30, 0.85)
	hit := gateHit("S2")
	p := discoverySlicePValue(hit, weak, "value")
	if p > 0.05 || p < 0.000625 {
		t.Fatalf("fixture p-value %g is outside the range this test needs", p)
	}
	if got := verifyDiscoveryFindings([]detectedPattern{hit}, weak, DiscoveryQueryPlan{}); len(got) != 0 {
		t.Fatalf("raw significance alone must not pass: %#v", got)
	}
	if got := verifyDiscoveryFindings([]detectedPattern{hit}, gateRecords(30, 6), DiscoveryQueryPlan{}); len(got) != 1 {
		t.Fatal("a clear shift must pass")
	}
	// A tiny shift on a large table is significant and still not worth reporting.
	large := gateRecords(6000, 0)
	for i, rec := range large {
		rec["value"] = float64((i*37)%1009) / 100
		if rec["store_id"] == "S2" {
			rec["value"] = rec["value"].(float64) + 0.3
		}
	}
	if p := discoverySlicePValue(hit, large, "value"); p > 1e-6 {
		t.Fatalf("fixture p-value %g should be tiny", p)
	}
	if discoveryEffectPasses(hit, large, "value") {
		t.Fatal("a tiny effect must not pass the floor")
	}
	hit.LevelShift = true
	if !discoveryEffectPasses(hit, large, "value") {
		t.Fatal("a level shift is gated by its own test over time")
	}
}

func TestPlanHasFieldsIgnoresEmptyFields(t *testing.T) {
	nested := `{"kind":"sql","sql":"SELECT 1"}`
	for name, src := range map[string]map[string]any{
		"kind only":      {"kind": "starlark", "answer": nested},
		"empty findings": {"kind": "starlark", "findings": []any{}, "answer": nested},
		"empty map":      {"findings": map[string]any{}, "answer": nested},
		"empty strings":  {"starlark": " ", "sql": "", "answer": nested},
		"wrong types":    {"starlark": []any{}, "sql": map[string]any{}, "answer": nested},
	} {
		if planHasFields(src) {
			t.Fatalf("%s: counted as a plan", name)
		}
		if got := parseDiscoveryPlan(providers.Response{Parsed: src}, DiscoveryQueryPlan{}); got.SQL != "SELECT 1" {
			t.Fatalf("%s: nested plan was not read: %#v", name, got)
		}
	}
	if !planHasFields(map[string]any{"findings": []any{map[string]any{"slice": map[string]any{}}}}) {
		t.Fatal("a filled findings list is a plan")
	}
}

func TestDiscoveryPlanKindFollowsTheQuery(t *testing.T) {
	for _, tc := range []struct {
		plan DiscoveryQueryPlan
		want string
	}{
		{DiscoveryQueryPlan{Kind: "starlark", SQL: "SELECT 1"}, "sql"},
		{DiscoveryQueryPlan{SQL: "SELECT 1"}, "sql"},
		{DiscoveryQueryPlan{Kind: "sql", Starlark: "result = []"}, "starlark"},
		{DiscoveryQueryPlan{Kind: "sql", SQL: "SELECT 1", Starlark: "result = []"}, "sql"},
		{DiscoveryQueryPlan{Starlark: "result = []", SQL: "SELECT 1"}, "starlark"},
	} {
		if got := discoveryPlanKind(tc.plan); got != tc.want {
			t.Fatalf("%#v: kind %s, want %s", tc.plan, got, tc.want)
		}
	}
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
	got := f.confirmSwarmPatterns(d, run, "snap", []detectedPattern{cand}, allDiscovery, holdout, model.DatasetSnapshot{})
	if len(got) == 0 {
		t.Fatal("holdout confirmation rebuilt the SQL schema from other partitions")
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
		return f.confirmSwarmPatterns(d, run, "snap", []detectedPattern{hit}, records, holdout, model.DatasetSnapshot{})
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
