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
	d := model.Domain{ID: "discover", PatternVocab: model.PatternVocab{SliceKeys: []string{"store_id", "sku"}, Mechanisms: []string{"phantom_inventory"}}}
	host := &fakeHost{worker: prov}
	loop := &Loop{Host: host}
	plan, found, err := loop.RunDiscoverySpecialist(context.Background(), d, Request{Question: "find phantom inventory", Measures: []string{"sales_qty"}, GroupBy: []string{"store_id", "sku"}}, discoveryStarlarkFixtureRecords(), "all")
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
	prov := &recordingDiscoveryProvider{handler: func(n int, req providers.Request) (providers.Response, error) {
		if req.Purpose == "discovery_critic" {
			return providers.Response{Parsed: map[string]any{"blocked": []any{}}}, nil
		}
		plan := map[string]any{"kind": "sql", "sql": "SELECT COUNT(*) AS n, AVG(CAST(sales_qty AS REAL)) AS mean_value FROM records", "measure": "sales_qty"}
		raw, _ := json.Marshal(plan)
		return providers.Response{Text: string(raw), Parsed: plan}, nil
	}}
	d := model.Domain{ID: "discover", PatternVocab: model.PatternVocab{SliceKeys: []string{"store_id", "sku"}, Mechanisms: []string{"phantom_inventory"}}}
	host := &fakeHost{worker: prov}
	loop := &Loop{Host: host}
	plan, found, err := loop.RunDiscoverySpecialist(context.Background(), d, Request{Question: "totals only", Measures: []string{"sales_qty"}}, discoveryStarlarkFixtureRecords(), "all")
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
	d := model.Domain{ID: "discover", PatternVocab: model.PatternVocab{SliceKeys: []string{"store_id", "sku"}, Mechanisms: []string{"phantom_inventory"}}}
	host := &fakeHost{worker: prov}
	loop := &Loop{Host: host}
	plan, found, err := loop.RunDiscoverySpecialist(context.Background(), d, Request{Question: "nested", Measures: []string{"sales_qty"}}, discoveryStarlarkFixtureRecords(), "all")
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
			prov := &recordingDiscoveryProvider{handler: func(n int, req providers.Request) (providers.Response, error) {
				if req.Purpose == "discovery_critic" {
					return providers.Response{Parsed: map[string]any{"blocked": []any{}}}, nil
				}
				return tc.resp, nil
			}}
			d := model.Domain{ID: "discover", PatternVocab: model.PatternVocab{SliceKeys: []string{"store_id", "sku"}, Mechanisms: []string{"phantom_inventory"}}}
			host := &fakeHost{worker: prov}
			loop := &Loop{Host: host}
			plan, _, err := loop.RunDiscoverySpecialist(context.Background(), d, Request{Question: tc.name, Measures: []string{"sales_qty"}}, discoveryStarlarkFixtureRecords(), "all")
			if !errors.Is(err, ErrDidNotRun) {
				t.Fatalf("a run in which nothing ran must say so, got %v", err)
			}
			if plan.Fallback == "" && plan.Recovery == "" && !plan.Recovered {
				t.Fatalf("%s fallback was not recorded: %#v", tc.name, plan)
			}
			seen := recoveredEvent(host)
			if !seen {
				t.Fatalf("%s fallback must emit discovery_plan_recovered", tc.name)
			}
		})
	}
}

func TestDiscoveryPlanSchemaDeclaresListItems(t *testing.T) {
	prov := &recordingDiscoveryProvider{handler: func(n int, req providers.Request) (providers.Response, error) {
		if req.Purpose == "discovery_critic" {
			return providers.Response{Parsed: map[string]any{"blocked": []any{}}}, nil
		}
		plan := map[string]any{"kind": "starlark", "starlark": "result = []", "slice_keys": []any{"store_id"}}
		raw, _ := json.Marshal(plan)
		return providers.Response{Text: string(raw), Parsed: plan}, nil
	}}
	d := model.Domain{ID: "discover", PatternVocab: model.PatternVocab{SliceKeys: []string{"store_id"}}}
	host := &fakeHost{worker: prov}
	loop := &Loop{Host: host}
	_, _, err := loop.RunDiscoverySpecialist(context.Background(), d, Request{Question: "schema", Measures: []string{"sales_qty"}}, discoveryStarlarkFixtureRecords(), "all")
	if err != nil {
		t.Fatal(err)
	}
	if len(prov.schemas) == 0 {
		t.Fatal("expected a discovery schema")
	}
	lists := 0
	for _, schema := range append(prov.schemas, discoveryPlanSchema(true, false)) {
		props, _ := schema["properties"].(map[string]any)
		for name, raw := range props {
			prop, _ := raw.(map[string]any)
			if prop["type"] != "array" {
				continue
			}
			lists++
			if items, _ := prop["items"].(map[string]any); items["type"] == nil {
				t.Fatalf("%s does not say what it lists: %#v", name, prop)
			}
		}
	}
	if lists == 0 {
		t.Fatal("the schema has no lists")
	}
}

func TestDiscoveryRejectsEmptySliceAndCapsGenericFindings(t *testing.T) {
	var b strings.Builder
	b.WriteString("findings = []\n")
	b.WriteString(`findings.append({"mechanism": "phantom_inventory", "slice": {"sku": ""}, "support": 12, "effect": 12.0, "measure": "sales_qty"})` + "\n")
	for i := 0; i < 27; i++ {
		fmt.Fprintf(&b, `findings.append({"mechanism": "phantom_inventory", "slice": {"sku": "SKU-%d"}, "support": 4, "effect": 1.0, "measure": "sales_qty"})`+"\n", i)
	}
	b.WriteString("result = findings\n")
	prov := scriptedDiscoveryProvider{plan: map[string]any{"kind": "starlark", "starlark": b.String(), "measure": "sales_qty", "mechanism": "phantom_inventory"}}
	d := model.Domain{ID: "discover", PatternVocab: model.PatternVocab{SliceKeys: []string{"sku"}, Mechanisms: []string{"phantom_inventory"}}}
	host := &fakeHost{worker: prov}
	loop := &Loop{Host: host}
	_, found, err := loop.RunDiscoverySpecialist(context.Background(), d, Request{Question: "generic", Measures: []string{"sales_qty"}}, discoveryStarlarkFixtureRecords(), "all")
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
	prov := &recordingDiscoveryProvider{handler: func(n int, req providers.Request) (providers.Response, error) {
		if req.Purpose == "discovery_critic" {
			return providers.Response{Parsed: map[string]any{"blocked": []any{}}}, nil
		}
		return providers.Response{Text: `{"kind":"starlark","starlark":"result =`, Truncated: true, FinishReason: "length"}, nil
	}}
	d := model.Domain{ID: "discover", PatternVocab: model.PatternVocab{SliceKeys: []string{"store_id", "sku"}, Mechanisms: []string{"phantom_inventory"}}}
	host := &fakeHost{worker: prov}
	loop := &Loop{Host: host}
	plan, _, err := loop.RunDiscoverySpecialist(context.Background(), d, Request{Question: "truncated", Measures: []string{"sales_qty"}}, discoveryStarlarkFixtureRecords(), "all")
	if !errors.Is(err, ErrDidNotRun) {
		t.Fatalf("a run in which nothing ran must say so, got %v", err)
	}
	if prov.calls.Load() < 2 {
		t.Fatalf("truncated discovery should retry, calls=%d", prov.calls.Load())
	}
	if plan.Fallback != "truncated" && plan.Recovery != "truncated" && plan.OriginalError == "" && plan.Path != "tool_scan" {
		t.Fatalf("truncated fallback was silent: %#v", plan)
	}
	seen := recoveredEvent(host)
	if !seen {
		t.Fatal("truncated discovery must record recovery")
	}
}

func TestDiscoveryKeepsMechanismsOutsideVocabList(t *testing.T) {
	d := loadDiscoveryPack(t, "sku")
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
	d.PatternVocab.Mechanisms = []string{"slice_difference"}
	prov := scriptedDiscoveryProvider{plan: map[string]any{
		"findings": []any{map[string]any{"mechanism": "regime_shift", "slice": map[string]any{"series_id": "chain-demand"}, "measure": "value"}},
		"tests":    []any{map[string]any{"mechanism": "phantom_inventory", "slice": map[string]any{"store_id": "S2", "sku": "SKU-D2"}, "measure": "sales_qty", "rule": "zero_run", "min_run": 12}},
	}}
	loop := &Loop{Host: &fakeHost{worker: prov}}
	req := Request{Question: "what changed", Measures: []string{"sales_qty"}, GroupBy: d.PatternVocab.SliceKeys}
	_, found, err := loop.RunDiscoverySpecialist(context.Background(), d, req, records, "all")
	if err != nil {
		t.Fatal(err)
	}
	_, baseline, err := loop.RunDetectorBaseline(context.Background(), d, req, records)
	if err != nil {
		t.Fatal(err)
	}
	for name, hits := range map[string][]Pattern{"model_plan": found, "pack_detector": baseline} {
		seen := map[string]bool{}
		for _, hit := range hits {
			seen[hit.Mechanism] = true
			if hit.Path != name {
				t.Errorf("%s finding is tagged %s", name, hit.Path)
			}
		}
		if !seen["phantom_inventory"] || !seen["regime_shift"] {
			t.Errorf("%s lost a mechanism that is not on the pack's list: %#v", name, hits)
		}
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

func TestDiscoveryAsksADifferentStewardToCheckNames(t *testing.T) {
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
	host := &fakeHost{worker: worker, steward: steward}
	loop := &Loop{Host: host}
	d := model.Domain{ID: "discover", PatternVocab: model.PatternVocab{SliceKeys: []string{"store_id", "sku"}, Mechanisms: []string{"phantom_inventory"}}}
	named := func() int {
		_, found, err := loop.RunDiscoverySpecialist(context.Background(), d, Request{Question: "critic", Measures: []string{"sales_qty"}}, discoveryStarlarkFixtureRecords(), "all")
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
	if named() != 1 {
		t.Fatal("a bare id with no reason must not drop the finding")
	}
	block = []any{map[string]any{"id": "F1", "reason": "the signals contradict phantom_inventory"}}
	if named() != 0 {
		t.Fatal("a name the steward blocks with a reason must go")
	}
}
