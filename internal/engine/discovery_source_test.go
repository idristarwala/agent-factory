package engine_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestModelPlanRecallOnPlantedFixture(t *testing.T) {
	f := openFactory(t)
	d := loadDiscoveryPackBySliceKey(t, f, "sku")
	planted, holdout := loadPhase13(t, "planted-seed-13")
	prov := &recordingDiscoveryProvider{handler: func(n int, req providers.Request) (providers.Response, error) {
		if req.Purpose == "discovery_critic" {
			return providers.Response{Parsed: map[string]any{"blocked": []any{}}}, nil
		}
		plan := map[string]any{
			"findings": []any{
				map[string]any{"mechanism": "phantom_inventory", "slice": map[string]any{"store_id": "S2", "category": "grocery", "sku": "SKU-G1"}, "measure": "sales_qty"},
				map[string]any{"mechanism": "supplier_lead_time_creep", "slice": map[string]any{"supplier_id": "SUP-C"}, "measure": "actual_lead_hours"},
				map[string]any{"mechanism": "ticket_burst_pos_version", "slice": map[string]any{"store_id": "S4", "pos_version": "pos-3.1", "service_node": "pos-gateway"}, "measure": "ticket_count"},
				map[string]any{"mechanism": "promo_spike", "slice": map[string]any{"store_id": "S3", "category": "produce"}, "measure": "sales_qty"},
				map[string]any{"mechanism": "regime_shift", "slice": map[string]any{"series_id": "chain-demand"}, "measure": "value"},
			},
		}
		raw, _ := json.Marshal(plan)
		return providers.Response{Text: string(raw), Parsed: plan}, nil
	}}
	f.Provider = prov
	f.Roles.Worker = prov
	result, err := f.ConfirmDiscovery(d.ID, planted, holdout)
	if err != nil {
		t.Fatal(err)
	}
	modelHits := sourceHits(result, "model_plan")
	if modelHits == 0 {
		t.Fatalf("model-plan recall dropped to 0: %#v", result.BySource)
	}
	if modelHits < 5 {
		t.Fatalf("model plan missed planted patterns: hits=%d confirmed=%#v", modelHits, result.Confirmed)
	}
	if result.BySource["pack_detector"].Confirmed != 0 {
		t.Fatalf("fallback hits were mixed into a successful model plan: %#v", result.BySource)
	}
}

func TestModelPlanScoreIgnoresFallbackOverlay(t *testing.T) {
	f := openFactory(t)
	d := loadDiscoveryPackBySliceKey(t, f, "sku")
	planted, holdout := loadPhase13(t, "planted-seed-13")
	prov := &recordingDiscoveryProvider{handler: func(n int, req providers.Request) (providers.Response, error) {
		if req.Purpose == "discovery_critic" {
			return providers.Response{Parsed: map[string]any{"blocked": []any{}}}, nil
		}
		plan := map[string]any{
			"kind": "starlark",
			"starlark": `
findings = []
grouped = {}
for rec in records:
    if rec.get("table") != "sales":
        continue
    key = str(rec.get("store_id")) + "|" + str(rec.get("category")) + "|" + str(rec.get("sku"))
    grouped.setdefault(key, []).append(rec)
for key, items in grouped.items():
    zeros = 0
    for rec in items:
        if float(rec.get("sales_qty") or 0) == 0:
            zeros += 1
    if zeros >= 12:
        parts = key.split("|")
        findings.append({"mechanism": "phantom_inventory", "slice": {"store_id": parts[0], "category": parts[1], "sku": parts[2]}, "support": zeros, "effect": float(zeros), "measure": "sales_qty"})
result = findings
`,
			"measure": "sales_qty",
		}
		raw, _ := json.Marshal(plan)
		return providers.Response{Text: string(raw), Parsed: plan}, nil
	}}
	f.Provider = prov
	f.Roles.Worker = prov
	result, err := f.ConfirmDiscovery(d.ID, planted, holdout)
	if err != nil {
		t.Fatal(err)
	}
	if sourceHits(result, "model_plan") == 0 {
		t.Fatalf("model Starlark plan found no planted pattern: %#v", result.BySource)
	}
	if sourceHits(result, "pack_detector") == 0 {
		t.Fatalf("fallback overlay was not scored separately: %#v", result.BySource)
	}
	if result.Path != "model_plan" {
		t.Fatalf("run path %s", result.Path)
	}
}

func TestModelPlanKeepsCreditWhenDetectorWidensSlice(t *testing.T) {
	f := openFactory(t)
	d := loadDiscoveryPackBySliceKey(t, f, "sku")
	planted, holdout := loadPhase13(t, "planted-seed-13")
	prov := &recordingDiscoveryProvider{handler: func(n int, req providers.Request) (providers.Response, error) {
		if req.Purpose == "discovery_critic" {
			return providers.Response{Parsed: map[string]any{"blocked": []any{}}}, nil
		}
		plan := map[string]any{
			"kind": "starlark",
			"starlark": `
findings = []
for rec in records:
    if rec.get("sku") is None:
        continue
    if rec.get("store_id") == "S2" and rec.get("sku") == "SKU-G1" and float(rec.get("sales_qty") or 0) == 0:
        findings.append({"mechanism": "phantom_inventory", "slice": {"store_id": "S2", "sku": "SKU-G1"}, "support": 1, "effect": 1.0, "measure": "sales_qty"})
        break
result = findings
`,
		}
		raw, _ := json.Marshal(plan)
		return providers.Response{Text: string(raw), Parsed: plan}, nil
	}}
	f.Provider = prov
	f.Roles.Worker = prov
	result, err := f.ConfirmDiscovery(d.ID, planted, holdout)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, row := range result.Confirmed {
		if row["mechanism"] == "phantom_inventory" && row["source"] == "model_plan" {
			found = true
		}
	}
	if !found {
		t.Fatalf("detector widening hid the model-plan hit: %#v", result.Confirmed)
	}
}

func TestModelPlanDoesNotClaimBroaderSliceCredit(t *testing.T) {
	f := openFactory(t)
	d := loadDiscoveryPackBySliceKey(t, f, "sku")
	planted, holdout := loadPhase13(t, "planted-seed-13")
	prov := &recordingDiscoveryProvider{handler: func(n int, req providers.Request) (providers.Response, error) {
		if req.Purpose == "discovery_critic" {
			return providers.Response{Parsed: map[string]any{"blocked": []any{}}}, nil
		}
		plan := map[string]any{
			"findings": []any{
				map[string]any{"mechanism": "slice_difference", "slice": map[string]any{"store_id": "S2"}, "measure": "sales_qty"},
			},
		}
		raw, _ := json.Marshal(plan)
		return providers.Response{Text: string(raw), Parsed: plan}, nil
	}}
	f.Provider = prov
	f.Roles.Worker = prov
	result, err := f.ConfirmDiscovery(d.ID, planted, holdout)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range result.Confirmed {
		if row["mechanism"] == "phantom_inventory" && row["source"] == "model_plan" {
			t.Fatalf("a store-level guess took model-plan credit for the detector slice: %#v", row)
		}
	}
}

func TestModelPlanDoesNotClaimWrongMechanism(t *testing.T) {
	f := openFactory(t)
	d := loadDiscoveryPackBySliceKey(t, f, "sku")
	planted, holdout := loadPhase13(t, "planted-seed-13")
	prov := &recordingDiscoveryProvider{handler: func(n int, req providers.Request) (providers.Response, error) {
		if req.Purpose == "discovery_critic" {
			return providers.Response{Parsed: map[string]any{"blocked": []any{}}}, nil
		}
		plan := map[string]any{
			"findings": []any{
				map[string]any{"mechanism": "promo_spike", "slice": map[string]any{"store_id": "S2", "category": "grocery", "sku": "SKU-G1"}, "measure": "sales_qty"},
			},
		}
		raw, _ := json.Marshal(plan)
		return providers.Response{Text: string(raw), Parsed: plan}, nil
	}}
	f.Provider = prov
	f.Roles.Worker = prov
	result, err := f.ConfirmDiscovery(d.ID, planted, holdout)
	if err != nil {
		t.Fatal(err)
	}
	detector := false
	for _, row := range result.Confirmed {
		if row["mechanism"] == "phantom_inventory" && row["source"] == "model_plan" {
			t.Fatalf("a wrong mechanism took model-plan credit for the detector finding: %#v", row)
		}
		if row["mechanism"] == "phantom_inventory" && row["source"] == "pack_detector" {
			detector = true
		}
	}
	if !detector {
		t.Fatalf("the detector finding was not kept as pack_detector: %#v", result.Confirmed)
	}
}

func TestModelPlanDoesNotClaimMismatchedChangeKind(t *testing.T) {
	f := openFactory(t)
	d := loadDiscoveryPackBySliceKey(t, f, "series_id")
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
	f.Provider = prov
	f.Roles.Worker = prov
	_, found, err := f.RunDiscoverySpecialist(context.Background(), d, engine.InvestigationRequest{Question: "series", Measures: []string{"value"}, GroupBy: []string{"series_id"}}, discovery, "all")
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
	f := openFactory(t)
	d := defineDiscoveryDomain(t, f, model.PatternVocab{SliceKeys: []string{"group"}, Mechanisms: []string{"slice_difference"}})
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
	f.Provider = prov
	f.Roles.Worker = prov
	_, found, err := f.RunDiscoverySpecialist(context.Background(), d, engine.InvestigationRequest{Question: "group difference", Measures: []string{"value"}, GroupBy: []string{"group"}}, records, "all")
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
	f := openFactory(t)
	d := defineDiscoveryDomain(t, f, model.PatternVocab{SliceKeys: []string{"group"}, Mechanisms: []string{"slice_difference"}})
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
	f.Provider = prov
	f.Roles.Worker = prov
	_, found, err := f.RunDiscoverySpecialist(context.Background(), d, engine.InvestigationRequest{Question: "group difference", Measures: []string{"value"}, GroupBy: []string{"group"}}, records, "all")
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
	f := openFactory(t)
	d := loadDiscoveryPackBySliceKeys(t, f, "sku", "pos_version")
	planted, _ := loadPhase13(t, "planted-seed-13")
	prov := scriptedDiscoveryProvider{plan: map[string]any{
		"kind":    "sql",
		"sql":     "SELECT store_id, pos_version, service_node, MAX(CAST(ticket_count AS REAL)) AS effect, COUNT(*) AS n FROM records WHERE sql_table = 'tickets' GROUP BY store_id, pos_version, service_node",
		"measure": "ticket_count",
	}}
	f.Provider = prov
	f.Roles.Worker = prov
	plan, found, err := f.RunDiscoverySpecialist(context.Background(), d, engine.InvestigationRequest{Question: "ticket burst", Measures: []string{"ticket_count"}, GroupBy: []string{"store_id", "pos_version", "service_node"}}, planted, "all")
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

func TestModelQueryDoesNotHideDetectorName(t *testing.T) {
	f := openFactory(t)
	d := loadDiscoveryPackBySliceKeys(t, f, "sku", "supplier_id")
	planted, holdout := loadPhase13(t, "planted-seed-13")
	prov := scriptedDiscoveryProvider{plan: map[string]any{
		"kind":    "sql",
		"sql":     "SELECT store_id, category, 'slice_difference' AS mechanism, AVG(CAST(sales_qty AS REAL)) AS effect, COUNT(*) AS support FROM records WHERE store_id = 'S3' AND category = 'produce' GROUP BY store_id, category",
		"measure": "sales_qty",
	}}
	f.Provider = prov
	f.Roles.Worker = prov
	result, err := f.ConfirmDiscovery(d.ID, planted, holdout)
	if err != nil {
		t.Fatal(err)
	}
	promo, creep := false, false
	for _, row := range result.Confirmed {
		slice, _ := row["slice"].(map[string]any)
		if row["mechanism"] == "slice_difference" && fmt.Sprint(slice["store_id"]) == "S3" && fmt.Sprint(slice["category"]) == "produce" {
			t.Fatalf("a generic query name replaced the detector finding: %#v", row)
		}
		if row["mechanism"] == "promo_spike" && fmt.Sprint(slice["store_id"]) == "S3" && fmt.Sprint(slice["category"]) == "produce" {
			promo = true
			if row["source"] == "model_plan" {
				t.Fatalf("a generic query name took model-plan credit for the detector finding: %#v", row)
			}
		}
		if row["mechanism"] == "supplier_lead_time_creep" && fmt.Sprint(slice["supplier_id"]) == "SUP-C" {
			creep = true
		}
	}
	if !promo || !creep {
		t.Fatalf("detector names missing after a generic SQL query: promo=%v creep=%v confirmed=%#v", promo, creep, result.Confirmed)
	}
}

func TestDiscoveryStarlarkAllowsAnalyticsScriptLength(t *testing.T) {
	f := openFactory(t)
	d := loadDiscoveryPackBySliceKey(t, f, "sku")
	planted, _ := loadPhase13(t, "planted-seed-13")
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
	f.Provider = prov
	f.Roles.Worker = prov
	plan, found, err := f.RunDiscoverySpecialist(context.Background(), d, engine.InvestigationRequest{Question: "phantom", Measures: []string{"sales_qty"}}, planted, "all")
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
	f := openFactory(t)
	d := loadDiscoveryPackBySliceKey(t, f, "sku")
	planted, _ := loadPhase13(t, "planted-seed-13")
	prov := scriptedDiscoveryProvider{plan: map[string]any{
		"kind":     "starlark",
		"starlark": "import pandas as pd\nresult = []\n",
	}}
	f.Provider = prov
	f.Roles.Worker = prov
	_, _, err := f.RunDiscoverySpecialist(context.Background(), d, engine.InvestigationRequest{Question: "log", Measures: []string{"sales_qty"}}, planted, "all")
	if err != nil {
		t.Fatal(err)
	}
	events, err := f.Store.Events()
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		if event.Kind == "discovery_plan_executed" {
			if event.Body["error"] == nil {
				t.Fatalf("failed plan was logged without its error: %#v", event.Body)
			}
			return
		}
	}
	t.Fatal("discovery plan execution was not logged")
}

func sourceHits(result engine.DiscoveryConfirmResult, source string) int {
	n := 0
	for _, row := range result.Confirmed {
		if fmt.Sprint(row["source"]) == source {
			n++
		}
	}
	return n
}
