package discovery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestDiscoverySpecialistExecutesScriptedStarlark(t *testing.T) {
	scripted := scriptedDiscoveryProvider{plan: map[string]any{
		"kind": "starlark",
		"starlark": `
findings = []
grouped = {}
for rec in records:
    key = str(rec.get("store_id")) + "|" + str(rec.get("sku"))
    grouped.setdefault(key, []).append(rec)
for key, items in grouped.items():
    zeros = 0
    for rec in items:
        if float(rec.get("sales_qty") or 0) == 0:
            zeros += 1
    if zeros >= 8:
        parts = key.split("|")
        findings.append({"mechanism": "phantom_inventory", "slice": {"store_id": parts[0], "sku": parts[1]}, "support": zeros, "effect": float(zeros), "measure": "sales_qty"})
result = findings
`,
		"measure":    "sales_qty",
		"slice_keys": []any{"store_id", "sku"},
	}}
	d := model.Domain{ID: "discover", PatternVocab: model.PatternVocab{SliceKeys: []string{"store_id", "sku"}, Mechanisms: []string{"phantom_inventory"}}}
	var records []map[string]any
	for i := 0; i < 16; i++ {
		qty := 4.0
		if i >= 4 {
			qty = 0
		}
		records = append(records, map[string]any{"id": fmt.Sprintf("r%d", i), "store_id": "S2", "sku": "SKU-G1", "sales_qty": qty, "ts": fmt.Sprintf("2026-03-01T%02d:00:00Z", i)})
		records = append(records, map[string]any{"id": fmt.Sprintf("c%d", i), "store_id": "S1", "sku": "SKU-D1", "sales_qty": 5.0, "ts": fmt.Sprintf("2026-03-01T%02d:00:00Z", i)})
	}
	loop := loopWith(scripted)
	plan, found, err := loop.RunDiscoverySpecialist(context.Background(), d, Request{Question: "find phantom inventory", Measures: []string{"sales_qty"}, GroupBy: []string{"store_id", "sku"}}, records, "all")
	if err != nil {
		t.Fatal(err)
	}
	if plan.Kind != "starlark" || !strings.Contains(plan.Starlark, "phantom_inventory") {
		t.Fatalf("plan %#v", plan)
	}
	if len(found) == 0 {
		t.Fatal("expected starlark findings")
	}
	ok := false
	for _, hit := range found {
		if fmt.Sprint(hit.Slice["store_id"]) == "S2" && fmt.Sprint(hit.Slice["sku"]) == "SKU-G1" {
			ok = true
		}
	}
	if !ok {
		t.Fatalf("missing planted slice: %#v", found)
	}
}

func TestDiscoverySpecialistExecutesReadOnlySQL(t *testing.T) {
	scripted := scriptedDiscoveryProvider{plan: map[string]any{
		"kind":       "sql",
		"sql":        "SELECT store_id, sku, AVG(CAST(sales_qty AS REAL)) AS mean_value, COUNT(*) AS n FROM records GROUP BY store_id, sku",
		"measure":    "sales_qty",
		"slice_keys": []any{"store_id", "sku"},
		"mechanism":  "slice_difference",
	}}
	d := model.Domain{ID: "discover", PatternVocab: model.PatternVocab{SliceKeys: []string{"store_id", "sku"}, Mechanisms: []string{"phantom_inventory"}}}
	var records []map[string]any
	for i := 0; i < 8; i++ {
		records = append(records,
			map[string]any{"id": fmt.Sprint(2 * i), "store_id": "S2", "sku": "SKU-G1", "sales_qty": 0.0},
			map[string]any{"id": fmt.Sprint(2*i + 1), "store_id": "S1", "sku": "SKU-D1", "sales_qty": 5.0 + float64(i%2)})
	}
	loop := loopWith(scripted)
	plan, found, err := loop.RunDiscoverySpecialist(context.Background(), d, Request{Question: "sql", Measures: []string{"sales_qty"}}, records, "all")
	if err != nil {
		t.Fatal(err)
	}
	if plan.Kind != "sql" {
		t.Fatalf("kind %s", plan.Kind)
	}
	if len(found) == 0 {
		t.Fatal("expected sql findings")
	}
}

func TestDiscoverySpecialistRejectsMutatingSQL(t *testing.T) {
	scripted := scriptedDiscoveryProvider{plan: map[string]any{
		"kind": "sql",
		"sql":  "DELETE FROM records",
	}}
	d := model.Domain{ID: "discover", PatternVocab: model.PatternVocab{SliceKeys: []string{"store_id"}}}
	loop := loopWith(scripted)
	plan, _, err := loop.RunDiscoverySpecialist(context.Background(), d, Request{Question: "bad sql"}, []map[string]any{{"id": "1", "store_id": "S1", "sales_qty": 1.0}}, "all")
	if !errors.Is(err, ErrDidNotRun) {
		t.Fatalf("a run in which nothing ran must say so, got %v", err)
	}
	if plan.StopReason != StopNoUsableAnswer || !strings.Contains(plan.OriginalError, "may only run SELECT") {
		t.Fatalf("mutating sql must be refused with its reason: %#v", plan)
	}
	if strings.Contains(strings.ToLower(plan.SQL), "delete") {
		t.Fatalf("recovered plan still carries mutating sql: %#v", plan)
	}
}

type retryDiscoveryProvider struct {
	calls atomic.Int32
	first map[string]any
	next  map[string]any
}

func (s *retryDiscoveryProvider) Name() string { return "retry-discovery" }

func (s *retryDiscoveryProvider) Complete(_ context.Context, req providers.Request) (providers.Response, error) {
	if req.Purpose != "discovery_specialist" {
		return providers.Response{Parsed: map[string]any{"answer": "complete"}}, nil
	}
	plan := s.next
	if s.calls.Add(1) == 1 {
		plan = s.first
	}
	raw, _ := json.Marshal(plan)
	return providers.Response{Text: string(raw), Parsed: plan}, nil
}

func TestDiscoverySpecialistRepairRetryUsesCorrectedPlan(t *testing.T) {
	prov := &retryDiscoveryProvider{
		first: map[string]any{"kind": "starlark", "starlark": "result =", "measure": "sales_qty"},
		next: map[string]any{
			"kind": "starlark",
			"starlark": `
findings = []
for rec in records:
    if str(rec.get("store_id")) == "S2" and float(rec.get("sales_qty") or 0) == 0:
        findings.append({"mechanism": "phantom_inventory", "slice": {"store_id": "S2", "sku": str(rec.get("sku"))}, "support": 1, "effect": 1.0, "measure": "sales_qty"})
result = findings
`,
			"measure": "sales_qty",
		},
	}
	d := model.Domain{ID: "discover", PatternVocab: model.PatternVocab{SliceKeys: []string{"store_id", "sku"}, Mechanisms: []string{"phantom_inventory"}}}
	loop := loopWith(prov)
	plan, found, err := loop.RunDiscoverySpecialist(context.Background(), d, Request{Question: "retry", Measures: []string{"sales_qty"}}, discoveryStarlarkFixtureRecords(), "all")
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Recovered || plan.Recovery != "repair_retry" {
		t.Fatalf("expected repair retry, got %#v calls=%d", plan, prov.calls.Load())
	}
	if len(found) == 0 {
		t.Fatal("repaired plan should return findings")
	}
}

func TestDiscoverySpecialistReportsInvalidSQL(t *testing.T) {
	scripted := scriptedDiscoveryProvider{plan: map[string]any{
		"kind": "sql",
		"sql":  "SELECT * FROM table",
	}}
	d := model.Domain{ID: "discover", PatternVocab: model.PatternVocab{SliceKeys: []string{"store_id", "sku"}}}
	loop := loopWith(scripted)
	plan, _, err := loop.RunDiscoverySpecialist(context.Background(), d, Request{Question: "sql", Measures: []string{"sales_qty"}}, discoveryStarlarkFixtureRecords(), "all")
	if !errors.Is(err, ErrDidNotRun) {
		t.Fatalf("a run in which nothing ran must say so, got %v", err)
	}
	if plan.StopReason != StopNoUsableAnswer || !strings.Contains(plan.OriginalError, "syntax error") {
		t.Fatalf("invalid sql must be reported with its reason: %#v", plan)
	}
}

func TestDiscoverySpecialistReportsMissingStarlarkResult(t *testing.T) {
	scripted := scriptedDiscoveryProvider{plan: map[string]any{
		"kind":     "starlark",
		"starlark": "x = 1\nresult = None",
	}}
	d := model.Domain{ID: "discover", PatternVocab: model.PatternVocab{SliceKeys: []string{"store_id", "sku"}}}
	loop := loopWith(scripted)
	plan, _, err := loop.RunDiscoverySpecialist(context.Background(), d, Request{Question: "missing", Measures: []string{"sales_qty"}}, discoveryStarlarkFixtureRecords(), "all")
	if !errors.Is(err, ErrDidNotRun) {
		t.Fatalf("a run in which nothing ran must say so, got %v", err)
	}
	if plan.StopReason != StopNoUsableAnswer || !strings.Contains(plan.OriginalError, "no result") {
		t.Fatalf("a missing result must be reported with its reason: %#v", plan)
	}
}
