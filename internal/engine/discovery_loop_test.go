package engine_test

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

type recordingDiscoveryProvider struct {
	name    string
	calls   atomic.Int32
	handler func(n int, req providers.Request) (providers.Response, error)
	lastReq providers.Request
	schemas []map[string]any
}

func (p *recordingDiscoveryProvider) Name() string {
	if p.name == "" {
		return "recording-discovery"
	}
	return p.name
}

func (p *recordingDiscoveryProvider) Complete(_ context.Context, req providers.Request) (providers.Response, error) {
	if req.Purpose != "discovery_specialist" && req.Purpose != "discovery_critic" {
		return providers.Response{Parsed: map[string]any{"answer": "complete"}}, nil
	}
	n := int(p.calls.Add(1))
	p.lastReq = req
	if req.JSONSchema != nil {
		p.schemas = append(p.schemas, req.JSONSchema)
	}
	if p.handler != nil {
		return p.handler(n, req)
	}
	return providers.Response{}, fmt.Errorf("no handler")
}

func TestDiscoveryLoopGoodModelUsesToolsAndFindsPlantedSlice(t *testing.T) {
	f := openFactory(t)
	prov := &recordingDiscoveryProvider{handler: func(n int, req providers.Request) (providers.Response, error) {
		if req.Purpose == "discovery_critic" {
			return providers.Response{Parsed: map[string]any{"blocked": []any{}}}, nil
		}
		if n == 1 {
			return providers.Response{ToolCalls: []providers.ToolCall{{
				ID: "c1", Type: "function",
				Function: providers.ToolCallFunction{Name: "slice_drilldown", Arguments: `{"group_by":["store_id","sku"],"outcome":"sales_qty"}`},
			}}}, nil
		}
		plan := map[string]any{
			"kind": "starlark",
			"starlark": `
findings = []
for rec in records:
    if str(rec.get("store_id")) == "S2" and float(rec.get("sales_qty") or 0) == 0:
        findings.append({"mechanism": "phantom_inventory", "slice": {"store_id": "S2", "sku": "SKU-G1"}, "support": 1, "effect": 1.0, "measure": "sales_qty"})
        break
result = findings
`,
			"measure": "sales_qty", "mechanism": "phantom_inventory", "slice_keys": []any{"store_id", "sku"},
		}
		raw, _ := json.Marshal(plan)
		return providers.Response{Text: string(raw), Parsed: plan}, nil
	}}
	f.Provider = prov
	f.Roles.Worker = prov
	d := defineDiscoveryDomain(t, f, model.PatternVocab{SliceKeys: []string{"store_id", "sku"}, Mechanisms: []string{"phantom_inventory"}})
	plan, found, err := f.RunDiscoverySpecialist(context.Background(), d, engine.InvestigationRequest{Question: "find phantom inventory", Measures: []string{"sales_qty"}, GroupBy: []string{"store_id", "sku"}}, discoveryStarlarkFixtureRecords(), "all")
	if err != nil {
		t.Fatal(err)
	}
	if plan.Path == "pack_detector" {
		t.Fatalf("good model should not need the fallback: %#v", plan)
	}
	ok := false
	for _, hit := range found {
		if fmt.Sprint(hit.Slice["store_id"]) == "S2" && fmt.Sprint(hit.Slice["sku"]) == "SKU-G1" {
			ok = true
		}
		if strings.TrimSpace(fmt.Sprint(hit.Slice["sku"])) == "" {
			t.Fatalf("empty slice leaked: %#v", hit)
		}
	}
	if !ok {
		t.Fatalf("missing planted slice: %#v plan=%#v", found, plan)
	}
}

func TestDiscoveryLoopBadEmptyPlanDoesNotCountAsSuccess(t *testing.T) {
	f := openFactory(t)
	prov := &recordingDiscoveryProvider{handler: func(n int, req providers.Request) (providers.Response, error) {
		if req.Purpose == "discovery_critic" {
			return providers.Response{Parsed: map[string]any{"blocked": []any{}}}, nil
		}
		plan := map[string]any{"kind": "sql", "sql": "SELECT COUNT(*) AS n, AVG(CAST(sales_qty AS REAL)) AS mean_value FROM records", "measure": "sales_qty"}
		raw, _ := json.Marshal(plan)
		return providers.Response{Text: string(raw), Parsed: plan}, nil
	}}
	f.Provider = prov
	f.Roles.Worker = prov
	d := defineDiscoveryDomain(t, f, model.PatternVocab{SliceKeys: []string{"store_id", "sku"}, Mechanisms: []string{"phantom_inventory"}})
	plan, found, err := f.RunDiscoverySpecialist(context.Background(), d, engine.InvestigationRequest{Question: "totals only", Measures: []string{"sales_qty"}}, discoveryStarlarkFixtureRecords(), "all")
	if err != nil {
		t.Fatal(err)
	}
	if plan.Path == "model_plan" && !plan.Recovered {
		t.Fatalf("summary-only SQL must not count as a successful model plan: %#v", plan)
	}
	if plan.Fallback == "" && plan.Recovery == "" && plan.Path != "tool_scan" {
		t.Fatalf("empty findings must continue or fall back with a recorded reason: %#v", plan)
	}
	for _, hit := range found {
		if !sliceNonEmpty(hit.Slice) {
			t.Fatalf("summary totals leaked as a finding: %#v", hit)
		}
	}
}

func TestDiscoveryParsesNestedAnswerPlan(t *testing.T) {
	f := openFactory(t)
	inner := map[string]any{
		"kind": "starlark",
		"starlark": `
findings = [{"mechanism": "phantom_inventory", "slice": {"store_id": "S2", "sku": "SKU-G1"}, "support": 12, "effect": 12.0, "measure": "sales_qty"}]
result = findings
`,
		"measure": "sales_qty", "slice_keys": []any{"store_id", "sku"},
	}
	nested, _ := json.Marshal(inner)
	prov := scriptedDiscoveryProvider{plan: map[string]any{"answer": string(nested)}}
	f.Provider = prov
	f.Roles.Worker = prov
	d := defineDiscoveryDomain(t, f, model.PatternVocab{SliceKeys: []string{"store_id", "sku"}, Mechanisms: []string{"phantom_inventory"}})
	plan, found, err := f.RunDiscoverySpecialist(context.Background(), d, engine.InvestigationRequest{Question: "nested", Measures: []string{"sales_qty"}}, discoveryStarlarkFixtureRecords(), "all")
	if err != nil {
		t.Fatal(err)
	}
	if plan.Starlark == "" && plan.Path == "pack_detector" && plan.Fallback == "" {
		t.Fatalf("nested plan was not parsed: %#v", plan)
	}
	if len(found) == 0 {
		t.Fatal("nested plan should produce findings")
	}
}

func TestDiscoveryRecordsEmptyUnparseableAndMissingPlanFallbacks(t *testing.T) {
	cases := []struct {
		name string
		resp providers.Response
	}{
		{"empty", providers.Response{}},
		{"unparseable", providers.Response{Text: "not-json {"}},
		{"no_fields", providers.Response{Text: `{"note":"hello"}`, Parsed: map[string]any{"note": "hello"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := openFactory(t)
			prov := &recordingDiscoveryProvider{handler: func(n int, req providers.Request) (providers.Response, error) {
				if req.Purpose == "discovery_critic" {
					return providers.Response{Parsed: map[string]any{"blocked": []any{}}}, nil
				}
				return tc.resp, nil
			}}
			f.Provider = prov
			f.Roles.Worker = prov
			d := defineDiscoveryDomain(t, f, model.PatternVocab{SliceKeys: []string{"store_id", "sku"}, Mechanisms: []string{"phantom_inventory"}})
			plan, _, err := f.RunDiscoverySpecialist(context.Background(), d, engine.InvestigationRequest{Question: tc.name, Measures: []string{"sales_qty"}}, discoveryStarlarkFixtureRecords(), "all")
			if err != nil {
				t.Fatal(err)
			}
			if plan.Fallback == "" && plan.Recovery == "" && !plan.Recovered {
				t.Fatalf("%s fallback was not recorded: %#v", tc.name, plan)
			}
			events, evErr := f.Store.Events()
			if evErr != nil {
				t.Fatal(evErr)
			}
			seen := false
			for _, event := range events {
				if event.Kind == "discovery_plan_recovered" {
					seen = true
					break
				}
			}
			if !seen {
				t.Fatalf("%s fallback must emit discovery_plan_recovered", tc.name)
			}
		})
	}
}

func TestDiscoveryPlanSchemaDeclaresSliceKeyItems(t *testing.T) {
	f := openFactory(t)
	prov := &recordingDiscoveryProvider{handler: func(n int, req providers.Request) (providers.Response, error) {
		if req.Purpose == "discovery_critic" {
			return providers.Response{Parsed: map[string]any{"blocked": []any{}}}, nil
		}
		plan := map[string]any{"kind": "starlark", "starlark": "result = []", "slice_keys": []any{"store_id"}}
		raw, _ := json.Marshal(plan)
		return providers.Response{Text: string(raw), Parsed: plan}, nil
	}}
	f.Provider = prov
	f.Roles.Worker = prov
	d := defineDiscoveryDomain(t, f, model.PatternVocab{SliceKeys: []string{"store_id"}})
	_, _, err := f.RunDiscoverySpecialist(context.Background(), d, engine.InvestigationRequest{Question: "schema", Measures: []string{"sales_qty"}}, discoveryStarlarkFixtureRecords(), "all")
	if err != nil {
		t.Fatal(err)
	}
	if len(prov.schemas) == 0 {
		t.Fatal("expected a discovery schema")
	}
	props, _ := prov.schemas[0]["properties"].(map[string]any)
	sliceKeys, _ := props["slice_keys"].(map[string]any)
	items, _ := sliceKeys["items"].(map[string]any)
	if items["type"] != "string" {
		t.Fatalf("slice_keys schema missing items: %#v", sliceKeys)
	}
}

func TestDiscoveryRejectsEmptySliceAndCapsGenericFindings(t *testing.T) {
	f := openFactory(t)
	var b strings.Builder
	b.WriteString("findings = []\n")
	b.WriteString(`findings.append({"mechanism": "phantom_inventory", "slice": {"sku": ""}, "support": 12, "effect": 12.0, "measure": "sales_qty"})` + "\n")
	for i := 0; i < 27; i++ {
		fmt.Fprintf(&b, `findings.append({"mechanism": "phantom_inventory", "slice": {"sku": "SKU-%d"}, "support": 4, "effect": 1.0, "measure": "sales_qty"})`+"\n", i)
	}
	b.WriteString("result = findings\n")
	prov := scriptedDiscoveryProvider{plan: map[string]any{"kind": "starlark", "starlark": b.String(), "measure": "sales_qty", "mechanism": "phantom_inventory"}}
	f.Provider = prov
	f.Roles.Worker = prov
	d := defineDiscoveryDomain(t, f, model.PatternVocab{SliceKeys: []string{"sku"}, Mechanisms: []string{"phantom_inventory"}})
	_, found, err := f.RunDiscoverySpecialist(context.Background(), d, engine.InvestigationRequest{Question: "generic", Measures: []string{"sales_qty"}}, discoveryStarlarkFixtureRecords(), "all")
	if err != nil {
		t.Fatal(err)
	}
	generic := 0
	for _, hit := range found {
		if strings.TrimSpace(fmt.Sprint(hit.Slice["sku"])) == "" {
			t.Fatalf("empty slice value was confirmed: %#v", hit)
		}
		if hit.Mechanism == "phantom_inventory" && len(hit.Slice) <= 1 {
			generic++
		}
	}
	if generic > 3 {
		t.Fatalf("generic phantom_inventory findings were not capped: %d %#v", generic, found)
	}
}

func TestDiscoveryTruncationRetriesThenRecordsFallback(t *testing.T) {
	f := openFactory(t)
	prov := &recordingDiscoveryProvider{handler: func(n int, req providers.Request) (providers.Response, error) {
		if req.Purpose == "discovery_critic" {
			return providers.Response{Parsed: map[string]any{"blocked": []any{}}}, nil
		}
		return providers.Response{Text: `{"kind":"starlark","starlark":"result =`, Truncated: true, FinishReason: "length"}, nil
	}}
	f.Provider = prov
	f.Roles.Worker = prov
	d := defineDiscoveryDomain(t, f, model.PatternVocab{SliceKeys: []string{"store_id", "sku"}, Mechanisms: []string{"phantom_inventory"}})
	plan, _, err := f.RunDiscoverySpecialist(context.Background(), d, engine.InvestigationRequest{Question: "truncated", Measures: []string{"sales_qty"}}, discoveryStarlarkFixtureRecords(), "all")
	if err != nil {
		t.Fatal(err)
	}
	if prov.calls.Load() < 2 {
		t.Fatalf("truncated discovery should retry, calls=%d", prov.calls.Load())
	}
	if plan.Fallback != "truncated" && plan.Recovery != "truncated" && plan.OriginalError == "" && plan.Path != "tool_scan" {
		t.Fatalf("truncated fallback was silent: %#v", plan)
	}
	events, evErr := f.Store.Events()
	if evErr != nil {
		t.Fatal(evErr)
	}
	seen := false
	for _, event := range events {
		if event.Kind == "discovery_plan_recovered" {
			seen = true
			break
		}
	}
	if !seen {
		t.Fatal("truncated discovery must record recovery")
	}
}

func TestDiscoveryCriticBlocksUnsupportedMechanism(t *testing.T) {
	f := openFactory(t)
	prov := &recordingDiscoveryProvider{handler: func(n int, req providers.Request) (providers.Response, error) {
		if req.Purpose == "discovery_critic" {
			return providers.Response{Parsed: map[string]any{"blocked": []any{"invented_cause"}}}, nil
		}
		plan := map[string]any{
			"kind": "starlark",
			"starlark": `
findings = [{"mechanism": "invented_cause", "slice": {"store_id": "S2", "sku": "SKU-G1"}, "support": 12, "effect": 12.0, "measure": "sales_qty"}]
result = findings
`,
			"measure": "sales_qty", "mechanism": "invented_cause",
		}
		raw, _ := json.Marshal(plan)
		return providers.Response{Text: string(raw), Parsed: plan}, nil
	}}
	f.Provider = prov
	f.Roles.Worker = prov
	d := defineDiscoveryDomain(t, f, model.PatternVocab{SliceKeys: []string{"store_id", "sku"}, Mechanisms: []string{"phantom_inventory"}})
	_, found, err := f.RunDiscoverySpecialist(context.Background(), d, engine.InvestigationRequest{Question: "critic", Measures: []string{"sales_qty"}}, discoveryStarlarkFixtureRecords(), "all")
	if err != nil {
		t.Fatal(err)
	}
	for _, hit := range found {
		if hit.Mechanism == "invented_cause" {
			t.Fatalf("critic should block unsupported mechanism: %#v", found)
		}
	}
}

func TestDiscoveryLoopAdvertisesForecastTools(t *testing.T) {
	f := openFactory(t)
	var sawRegimeTool bool
	prov := &recordingDiscoveryProvider{handler: func(n int, req providers.Request) (providers.Response, error) {
		if req.Purpose == "discovery_critic" {
			return providers.Response{Parsed: map[string]any{"blocked": []any{}}}, nil
		}
		for _, tool := range req.Tools {
			if tool.Function.Name == "detect_regime_shifts" {
				sawRegimeTool = true
			}
		}
		if n == 1 {
			return providers.Response{ToolCalls: []providers.ToolCall{{
				ID: "r1", Type: "function",
				Function: providers.ToolCallFunction{Name: "detect_regime_shifts", Arguments: `{}`},
			}}}, nil
		}
		plan := map[string]any{"kind": "starlark", "starlark": "result = []", "measure": "value"}
		raw, _ := json.Marshal(plan)
		return providers.Response{Text: string(raw), Parsed: plan}, nil
	}}
	f.Provider = prov
	f.Roles.Worker = prov
	d := defineDiscoveryDomain(t, f, model.PatternVocab{SliceKeys: []string{"series_id"}, Mechanisms: []string{"regime_shift"}})
	var records []map[string]any
	for hour := 0; hour < 48; hour++ {
		value := 10.0
		if hour >= 24 {
			value = 30.0
		}
		records = append(records, map[string]any{"series_id": "chain-demand", "value": value, "ts": fmt.Sprintf("2026-03-01T%02d:00:00Z", hour%24)})
	}
	_, found, err := f.RunDiscoverySpecialist(context.Background(), d, engine.InvestigationRequest{Question: "regime", Measures: []string{"value"}, GroupBy: []string{"series_id"}}, records, "all")
	if err != nil {
		t.Fatal(err)
	}
	if !sawRegimeTool {
		t.Fatal("discovery loop must advertise detect_regime_shifts")
	}
	ok := false
	for _, hit := range found {
		if hit.Mechanism == "regime_shift" && fmt.Sprint(hit.Slice["series_id"]) == "chain-demand" {
			ok = true
		}
	}
	if !ok {
		t.Fatalf("regime tool findings missing: %#v", found)
	}
}

func TestDiscoveryKeepsDetectorMechanismsOutsideVocabList(t *testing.T) {
	f := openFactory(t)
	d := loadDiscoveryPackBySliceKey(t, f, "sku")
	var records []map[string]any
	for hour := 0; hour < 72; hour++ {
		value := 44.0
		if hour >= 36 {
			value = 65.0
		}
		records = append(records, map[string]any{
			"table": "series", "ts": fmt.Sprintf("2026-03-%02dT%02d:00:00Z", 1+hour/24, hour%24),
			"series_id": "chain-demand", "value": value,
		})
		qty := 5.0
		if hour >= 10 {
			qty = 0
		}
		records = append(records, map[string]any{
			"table": "sales", "ts": fmt.Sprintf("2026-03-%02dT%02d:00:00Z", 1+hour/24, hour%24),
			"store_id": "S2", "category": "dairy", "sku": "SKU-D2", "sales_qty": qty,
		})
	}
	_, found, err := f.RunDiscoverySpecialist(context.Background(), d, engine.InvestigationRequest{Question: "detector mechanisms", Measures: []string{"sales_qty"}, GroupBy: d.PatternVocab.SliceKeys}, records, "all")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, hit := range found {
		seen[hit.Mechanism] = true
	}
	if !seen["phantom_inventory"] || !seen["regime_shift"] {
		t.Fatalf("detector mechanisms must survive the critic: %#v", found)
	}
}

func sliceNonEmpty(slice map[string]any) bool {
	if len(slice) == 0 {
		return false
	}
	for _, v := range slice {
		if strings.TrimSpace(fmt.Sprint(v)) == "" {
			return false
		}
	}
	return true
}

func TestDiscoveryDoesNotTestRegimeAgainstRowsWithoutTheMeasure(t *testing.T) {
	run := func(shift float64) []map[string]any {
		t.Helper()
		f := openFactory(t)
		d := loadDiscoveryPackBySliceKey(t, f, "series_id")
		rng := rand.New(rand.NewSource(101))
		var records []map[string]any
		for hour := 0; hour < 72; hour++ {
			ts := fmt.Sprintf("2026-03-%02dT%02d:00:00Z", 1+hour/24, hour%24)
			value := 40 + 2*rng.Float64()
			if hour >= 36 {
				value += shift
			}
			records = append(records,
				map[string]any{"table": "sales", "ts": ts, "store_id": "S1", "category": "dairy", "sku": "SKU-D1", "sales_qty": 5.0},
				map[string]any{"table": "series", "ts": ts, "series_id": "chain-demand", "value": value},
			)
		}
		result, err := f.ConfirmDiscovery(d.ID, records, records)
		if err != nil {
			t.Fatal(err)
		}
		return result.Confirmed
	}
	if got := run(0); len(got) != 0 {
		t.Fatalf("a flat series must not confirm a pattern: %#v", got)
	}
	for _, row := range run(20) {
		if row["mechanism"] == "regime_shift" {
			return
		}
	}
	t.Fatal("a real level shift must still be confirmed")
}

func TestDiscoveryAsksADifferentStewardToCheckNames(t *testing.T) {
	f := openFactory(t)
	worker := &recordingDiscoveryProvider{name: "worker-model", handler: func(n int, req providers.Request) (providers.Response, error) {
		plan := map[string]any{"kind": "starlark", "measure": "sales_qty", "findings": []any{
			map[string]any{"mechanism": "phantom_inventory", "slice": map[string]any{"store_id": "S2", "sku": "SKU-G1"}, "measure": "sales_qty"},
		}}
		return providers.Response{Parsed: plan}, nil
	}}
	block := []any{}
	steward := &recordingDiscoveryProvider{name: "steward-model", handler: func(n int, req providers.Request) (providers.Response, error) {
		if req.Purpose != "discovery_critic" {
			return providers.Response{}, fmt.Errorf("unexpected purpose %s", req.Purpose)
		}
		return providers.Response{Parsed: map[string]any{"blocked": block}}, nil
	}}
	f.Provider, f.Roles.Worker, f.Roles.Steward = worker, worker, steward
	d := defineDiscoveryDomain(t, f, model.PatternVocab{SliceKeys: []string{"store_id", "sku"}, Mechanisms: []string{"phantom_inventory"}})
	named := func() int {
		_, found, err := f.RunDiscoverySpecialist(context.Background(), d, engine.InvestigationRequest{Question: "critic", Measures: []string{"sales_qty"}}, discoveryStarlarkFixtureRecords(), "all")
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, hit := range found {
			if hit.Mechanism == "phantom_inventory" && hit.Path == "model_plan" {
				n++
			}
		}
		return n
	}
	if named() != 1 || steward.calls.Load() != 1 {
		t.Fatalf("the steward must be asked once and may keep a name, calls %d", steward.calls.Load())
	}
	block = []any{"F1"}
	if named() != 0 {
		t.Fatal("a name the steward blocks by id must go")
	}
}
