package engine_test

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"testing"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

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
		if result.DetectorBaseline == nil || result.DetectorBaseline.Error != "" {
			t.Fatalf("baseline: %#v", result.DetectorBaseline)
		}
		return append(append([]map[string]any{}, result.Confirmed...), result.DetectorBaseline.Confirmed...)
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
	f.Roles.Steward = &recordingDiscoveryProvider{name: "steward-critic", handler: func(n int, req providers.Request) (providers.Response, error) {
		if req.Purpose == "discovery_critic" {
			return providers.Response{Parsed: map[string]any{"blocked": []any{map[string]any{"id": "invented_cause", "reason": "the signals contradict invented_cause"}}}}, nil
		}
		return prov.Complete(context.Background(), req)
	}}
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
