package discovery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestModelPlanDoesNotClaimMismatchedChangeKind(t *testing.T) {
	d := loadDiscoveryPack(t, "series_id")
	var discovery, holdout []map[string]any
	for hour := 0; hour < 72; hour++ {
		value := 40.0
		if hour >= 36 {
			value = 62.0
		}
		row := map[string]any{
			"table": "series", "ts": fmt.Sprintf("2026-03-%02dT%02d:00:00Z", 1+hour/24, hour%24),
			"series_id": "chain-demand", "value": value,
		}
		discovery = append(discovery, row)
		holdout = append(holdout, row)
	}
	prov := &recordingDiscoveryProvider{handler: func(n int, req providers.Request) (providers.Response, error) {
		if req.Purpose == "discovery_critic" {
			return providers.Response{Parsed: map[string]any{"blocked": []any{}}}, nil
		}
		plan := map[string]any{
			"findings": []any{
				map[string]any{"mechanism": "seasonality_break", "slice": map[string]any{"series_id": "chain-demand"}, "measure": "value"},
			},
		}
		raw, _ := json.Marshal(plan)
		return providers.Response{Text: string(raw), Parsed: plan}, nil
	}}
	host := &fakeHost{worker: prov}
	loop := &Loop{Host: host}
	_, found, err := loop.RunDiscoverySpecialist(context.Background(), d, Request{Question: "series", Measures: []string{"value"}, GroupBy: []string{"series_id"}}, discovery, "all")
	if err != nil {
		t.Fatal(err)
	}
	for _, hit := range found {
		if hit.Mechanism == "regime_shift" && hit.Path == "model_plan" {
			t.Fatalf("a swing name took model-plan credit for a level detector finding: %#v", found)
		}
	}
}

func TestDiscoverySQLMixedCaseGroupKeepsSlice(t *testing.T) {
	d := model.Domain{ID: "discover", PatternVocab: model.PatternVocab{SliceKeys: []string{"group"}, Mechanisms: []string{"slice_difference"}}}
	records := []map[string]any{}
	for i := 0; i < 24; i++ {
		records = append(records,
			map[string]any{"id": fmt.Sprintf("a-%d", i), "GROUP": "a", "value": 1.0},
			map[string]any{"id": fmt.Sprintf("b-%d", i), "group": "b", "value": 20.0},
		)
	}
	prov := scriptedDiscoveryProvider{plan: map[string]any{
		"kind":    "sql",
		"sql":     "SELECT sql_group, AVG(CAST(value AS REAL)) AS effect, COUNT(*) AS n FROM records GROUP BY sql_group",
		"measure": "value",
	}}
	host := &fakeHost{worker: prov}
	loop := &Loop{Host: host}
	_, found, err := loop.RunDiscoverySpecialist(context.Background(), d, Request{Question: "group difference", Measures: []string{"value"}, GroupBy: []string{"group"}}, records, "all")
	if err != nil {
		t.Fatal(err)
	}
	support := 0
	for _, hit := range found {
		if hit.Path == "model_plan" && fmt.Sprint(hit.Slice["group"]) == "b" {
			support = hit.Support
		}
	}
	if support < 24 {
		t.Fatalf("mixed-case group slice was lost or missed lowercase rows: support=%d found=%#v", support, found)
	}
}

func TestDiscoverySQLAliasProjectionKeepsGroupSlice(t *testing.T) {
	d := model.Domain{ID: "discover", PatternVocab: model.PatternVocab{SliceKeys: []string{"group"}, Mechanisms: []string{"slice_difference"}}}
	records := []map[string]any{}
	for i := 0; i < 24; i++ {
		records = append(records,
			map[string]any{"id": fmt.Sprintf("a-%d", i), "group": "a", "value": 1.0},
			map[string]any{"id": fmt.Sprintf("b-%d", i), "group": "b", "value": 20.0},
		)
	}
	prov := scriptedDiscoveryProvider{plan: map[string]any{
		"kind":    "sql",
		"sql":     "SELECT sql_group, AVG(CAST(value AS REAL)) AS effect, COUNT(*) AS n FROM records GROUP BY sql_group",
		"measure": "value",
	}}
	host := &fakeHost{worker: prov}
	loop := &Loop{Host: host}
	_, found, err := loop.RunDiscoverySpecialist(context.Background(), d, Request{Question: "group difference", Measures: []string{"value"}, GroupBy: []string{"group"}}, records, "all")
	if err != nil {
		t.Fatal(err)
	}
	ok := false
	for _, hit := range found {
		if hit.Path == "model_plan" && fmt.Sprint(hit.Slice["group"]) == "b" {
			ok = true
		}
	}
	if !ok {
		t.Fatalf("alias projection dropped the group slice: %#v", found)
	}
}

func TestDiscoverySQLReadsEveryTableAndQuotedNames(t *testing.T) {
	d := loadDiscoveryPack(t, "sku", "pos_version")
	planted, _ := loadPhase13Fixture(t, "planted-seed-13")
	prov := scriptedDiscoveryProvider{plan: map[string]any{
		"kind":    "sql",
		"sql":     "SELECT store_id, pos_version, service_node, MAX(CAST(ticket_count AS REAL)) AS effect, COUNT(*) AS n FROM records WHERE sql_table = 'tickets' GROUP BY store_id, pos_version, service_node",
		"measure": "ticket_count",
	}}
	host := &fakeHost{worker: prov}
	loop := &Loop{Host: host}
	plan, found, err := loop.RunDiscoverySpecialist(context.Background(), d, Request{Question: "ticket burst", Measures: []string{"ticket_count"}, GroupBy: []string{"store_id", "pos_version", "service_node"}}, planted, "all")
	if err != nil {
		t.Fatal(err)
	}
	if plan.Path == "pack_detector" {
		t.Fatalf("quoted multi-table SQL fell back: %#v", plan)
	}
	ok := false
	for _, hit := range found {
		if fmt.Sprint(hit.Slice["store_id"]) == "S4" && fmt.Sprint(hit.Slice["pos_version"]) == "pos-3.1" {
			ok = true
		}
	}
	if !ok {
		t.Fatalf("SQL plan missed ticket columns from a later table: path=%s found=%#v", plan.Path, found)
	}
}

func TestDiscoveryStarlarkAllowsAnalyticsScriptLength(t *testing.T) {
	d := loadDiscoveryPack(t, "sku")
	planted, _ := loadPhase13Fixture(t, "planted-seed-13")
	script := "findings = []\n" + strings.Repeat("# discovery padding keeps a realistic model script\n", 200) + `
for rec in records:
    if rec.get("table") == "sales" and rec.get("store_id") == "S2" and rec.get("sku") == "SKU-G1" and float(rec.get("sales_qty") or 0) == 0:
        findings.append({"mechanism": "phantom_inventory", "slice": {"store_id": "S2", "category": "grocery", "sku": "SKU-G1"}, "support": 12, "effect": 12.0, "measure": "sales_qty"})
        break
result = findings
`
	if len(script) <= 8192 {
		t.Fatalf("fixture script is only %d bytes", len(script))
	}
	prov := scriptedDiscoveryProvider{plan: map[string]any{"kind": "starlark", "starlark": script, "measure": "sales_qty"}}
	host := &fakeHost{worker: prov}
	loop := &Loop{Host: host}
	plan, found, err := loop.RunDiscoverySpecialist(context.Background(), d, Request{Question: "phantom", Measures: []string{"sales_qty"}}, planted, "all")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plan.OriginalError, "exceeds 8192") {
		t.Fatalf("analytics discovery still uses the 8192-byte script cap: %#v", plan)
	}
	ok := false
	for _, hit := range found {
		if hit.Mechanism == "phantom_inventory" && hit.Path == "model_plan" {
			ok = true
		}
	}
	if !ok {
		t.Fatalf("long model Starlark plan found nothing: path=%s err=%s found=%#v", plan.Path, plan.OriginalError, found)
	}
}

func TestDiscoveryPlanExecutionIsLogged(t *testing.T) {
	d := loadDiscoveryPack(t, "sku")
	planted, _ := loadPhase13Fixture(t, "planted-seed-13")
	prov := scriptedDiscoveryProvider{plan: map[string]any{
		"kind":     "starlark",
		"starlark": "import pandas as pd\nresult = []\n",
	}}
	host := &fakeHost{worker: prov}
	loop := &Loop{Host: host}
	_, _, err := loop.RunDiscoverySpecialist(context.Background(), d, Request{Question: "log", Measures: []string{"sales_qty"}}, planted, "all")
	if !errors.Is(err, ErrDidNotRun) {
		t.Fatalf("a run in which nothing ran must say so, got %v", err)
	}
	for _, event := range host.events {
		if event["kind"] == "discovery_plan_executed" {
			if event["error"] == nil {
				t.Fatalf("failed plan was logged without its error: %#v", event)
			}
			return
		}
	}
	t.Fatal("discovery plan execution was not logged")
}
