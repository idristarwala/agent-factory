package engine_test

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/idristarwala/agent-factory/internal/engine"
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

func TestModelPlanIsScoredApartFromTheDetectorBaseline(t *testing.T) {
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
	if sourceHits(result, "pack_detector") != 0 {
		t.Fatalf("a built-in check was scored as a discovery: %#v", result.BySource)
	}
	if base := result.DetectorBaseline; base == nil || base.Error != "" || len(base.Confirmed) < 2 {
		t.Fatalf("the built-in checks were not scored on their own: %#v", base)
	}
	if result.Path != "model_plan" {
		t.Fatalf("run path %s", result.Path)
	}
}

func TestModelPlanKeepsCreditWhenTheScanNamesTheSameRows(t *testing.T) {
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
		t.Fatalf("the general scan hid the model-plan hit: %#v", result.Confirmed)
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
		if row["mechanism"] == "phantom_inventory" {
			t.Fatalf("the detector's name was given to the agents: %#v", row)
		}
	}
	for _, row := range baselineConfirmed(t, result) {
		detector = detector || row["mechanism"] == "phantom_inventory" && row["source"] == "pack_detector"
	}
	if !detector {
		t.Fatalf("the detector finding was not kept as pack_detector: %#v", result.DetectorBaseline)
	}
}

func TestModelQueryAndDetectorKeepTheirOwnNames(t *testing.T) {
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
	generic := false
	for _, row := range result.Confirmed {
		slice, _ := row["slice"].(map[string]any)
		if row["mechanism"] == "promo_spike" || row["mechanism"] == "supplier_lead_time_creep" {
			t.Fatalf("a generic query name took credit for the detector finding: %#v", row)
		}
		if row["mechanism"] == "slice_difference" && fmt.Sprint(slice["store_id"]) == "S3" && fmt.Sprint(slice["category"]) == "produce" {
			generic = true
		}
	}
	if !generic {
		t.Fatalf("the agent's own finding is missing: %#v", result.Confirmed)
	}
	promo, creep := false, false
	for _, row := range baselineConfirmed(t, result) {
		slice, _ := row["slice"].(map[string]any)
		if row["mechanism"] == "promo_spike" && fmt.Sprint(slice["store_id"]) == "S3" && fmt.Sprint(slice["category"]) == "produce" {
			promo = true
		}
		if row["mechanism"] == "supplier_lead_time_creep" && fmt.Sprint(slice["supplier_id"]) == "SUP-C" {
			creep = true
		}
	}
	if !promo || !creep {
		t.Fatalf("detector names missing after a generic SQL query: promo=%v creep=%v confirmed=%#v", promo, creep, result.DetectorBaseline)
	}
}

func baselineConfirmed(t *testing.T, result engine.DiscoveryConfirmResult) []map[string]any {
	t.Helper()
	if result.DetectorBaseline == nil || result.DetectorBaseline.Error != "" {
		t.Fatalf("no detector baseline: %#v", result.DetectorBaseline)
	}
	return result.DetectorBaseline.Confirmed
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
