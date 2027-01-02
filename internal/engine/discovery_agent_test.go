package engine_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/domains"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

type scriptedDiscoveryProvider struct {
	plan map[string]any
}

func (s scriptedDiscoveryProvider) Name() string { return "scripted-discovery" }

func (s scriptedDiscoveryProvider) Complete(_ context.Context, req providers.Request) (providers.Response, error) {
	if req.Purpose != "discovery_specialist" {
		return providers.Response{Parsed: map[string]any{"answer": "complete"}}, nil
	}
	raw, _ := json.Marshal(s.plan)
	return providers.Response{Text: string(raw), Parsed: s.plan}, nil
}

func TestDiscoverySpecialistHoldoutReexecutesQuery(t *testing.T) {
	f := openFactory(t)
	d := defineDiscoveryDomain(t, f, model.PatternVocab{
		SliceKeys:  []string{"store_id", "category", "sku"},
		Mechanisms: []string{"phantom_inventory", "regime_shift"},
	})
	discovery, holdout := plantedPhase13RecordsForEngine()
	result, err := f.ConfirmDiscovery(d.ID, discovery, holdout)
	if err != nil {
		t.Fatal(err)
	}
	// The pack's checks are only ever a separate baseline.
	if strings.Contains(result.Detector, "pack_detector") || result.Path == "pack_detector" || result.Recovery == "pack_detector" {
		t.Fatalf("detector %s path %s recovery %s", result.Detector, result.Path, result.Recovery)
	}
	for _, row := range append(result.Candidates, result.Confirmed...) {
		if row["path"] == "pack_detector" || row["source"] == "pack_detector" {
			t.Fatalf("a built-in check was reported as a discovery: %#v", row)
		}
	}
}

func defineDiscoveryDomain(t *testing.T, f *engine.Factory, vocab model.PatternVocab) model.Domain {
	t.Helper()
	d, _, err := f.Define(engine.DefineInput{
		Goal: "discover", Authorities: map[string][]string{"owner": {"decide", "act", "policy"}},
		People: []model.Person{owner()}, AllowedAnswers: []string{"yes", "no"}, AllowedActions: []string{"mark"},
		CaseDefinition: "row", Risk: "low", SpendingLimit: 50, HMax: 0.05, ExpertTimeLimit: 20,
		Sources: []map[string]any{{"name": "x"}}, Checks: []map[string]any{{"name": "format"}},
		RandomReviewRate: engine.Float64Ptr(-1),
		PatternVocab:     vocab,
	})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func loadDiscoveryPackBySliceKey(t *testing.T, f *engine.Factory, key string) model.Domain {
	t.Helper()
	return loadDiscoveryPackBySliceKeys(t, f, key)
}

func loadDiscoveryPackBySliceKeys(t *testing.T, f *engine.Factory, keys ...string) model.Domain {
	t.Helper()
	root := filepath.Join("..", "..", "benchmarks", "phase13", "domains")
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		loaded, loadErr := domains.Load(filepath.Join(root, entry.Name()))
		if loadErr != nil {
			continue
		}
		matched := true
		for _, key := range keys {
			found := false
			for _, sliceKey := range loaded.PatternVocab.SliceKeys {
				if sliceKey == key {
					found = true
					break
				}
			}
			if !found {
				matched = false
				break
			}
		}
		if !matched {
			continue
		}
		hasShift := false
		for _, detector := range loaded.PatternVocab.Detectors {
			if detector.Mechanism == "regime_shift" && detector.Metric == "value" {
				hasShift = true
				break
			}
		}
		if !hasShift {
			continue
		}
		d, _, defErr := f.LoadDomain(filepath.Join(root, entry.Name()), []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "expert", "clerk"}}})
		if defErr != nil {
			t.Fatal(defErr)
		}
		return d
	}
	t.Fatalf("no discovery pack declares slice keys %v", keys)
	return model.Domain{}
}

func plantedPhase13RecordsForEngine() (discovery, holdout []map[string]any) {
	return []map[string]any{
			{"table": "sales", "ts": "2026-03-01T00:00:00Z", "store_id": "S1", "category": "dairy", "sku": "SKU-D1", "sales_qty": 5.0},
		}, []map[string]any{
			{"table": "sales", "ts": "2026-03-04T00:00:00Z", "store_id": "S1", "category": "dairy", "sku": "SKU-D1", "sales_qty": 0.0},
		}
}

func TestProveItMinNullTrialsMatchesPythonGate(t *testing.T) {
	if engine.ProveItMinNullTrials != 60 {
		t.Fatalf("ProveItMinNullTrials=%d", engine.ProveItMinNullTrials)
	}
}

func TestConfirmDiscoveryHoldoutKeepsPostShiftDirection(t *testing.T) {
	f := openFactory(t)
	var discovery, holdout []map[string]any
	for hour := 0; hour < 72; hour++ {
		value := 44.0
		if hour >= 36 {
			value = 65.0
		}
		discovery = append(discovery, map[string]any{
			"table": "series", "ts": fmt.Sprintf("2026-03-%02dT%02d:00:00Z", 1+hour/24, hour%24),
			"series_id": "chain-demand", "value": value,
		})
		discovery = append(discovery, map[string]any{
			"table": "sales", "ts": fmt.Sprintf("2026-03-%02dT%02d:00:00Z", 1+hour/24, hour%24),
			"store_id": "S1", "category": "grocery", "sku": "SKU-G1", "sales_qty": 5.0,
		})
	}
	for hour := 0; hour < 24; hour++ {
		holdout = append(holdout, map[string]any{
			"table": "series", "ts": fmt.Sprintf("2026-03-04T%02d:00:00Z", hour),
			"series_id": "chain-demand", "value": 65.0,
		})
		holdout = append(holdout, map[string]any{
			"table": "sales", "ts": fmt.Sprintf("2026-03-04T%02d:00:00Z", hour),
			"store_id": "S1", "category": "grocery", "sku": "SKU-G1", "sales_qty": 5.0,
		})
	}
	d := loadDiscoveryPackBySliceKey(t, f, "series_id")
	result, err := f.ConfirmDiscovery(d.ID, discovery, holdout)
	if err != nil {
		t.Fatal(err)
	}
	if base := result.DetectorBaseline; base == nil || len(base.Confirmed) == 0 {
		t.Fatalf("expected directional holdout confirmation, got %#v", base)
	}
}

func TestConfirmDiscoveryScansFullPartitionIncludingLaterTables(t *testing.T) {
	f := openFactory(t)
	var discovery, holdout []map[string]any
	for i := 0; i < 4248; i++ {
		discovery = append(discovery, map[string]any{
			"table": "sales", "ts": fmt.Sprintf("2026-03-01T%02d:00:00Z", i%24),
			"store_id": "S1", "category": "grocery", "sku": "SKU-G1", "sales_qty": 5.0,
		})
	}
	for hour := 0; hour < 72; hour++ {
		value := 44.0
		if hour >= 36 {
			value = 65.0
		}
		row := map[string]any{
			"table": "series", "ts": fmt.Sprintf("2026-03-%02dT%02d:00:00Z", 1+hour/24, hour%24),
			"series_id": "chain-demand", "value": value,
		}
		discovery = append(discovery, row)
		holdout = append(holdout, row)
	}
	d := loadDiscoveryPackBySliceKey(t, f, "series_id")
	result, err := f.ConfirmDiscovery(d.ID, discovery, holdout)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	if result.DetectorBaseline == nil {
		t.Fatal("the pack has built-in checks, so their score must be reported")
	}
	for _, cand := range result.DetectorBaseline.Candidates {
		if fmt.Sprint(cand["mechanism"]) == "regime_shift" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected regime_shift from later series table, got %#v", result.DetectorBaseline)
	}
}

// brokenThenProvider answers with a script that cannot run, and then with good.
func brokenThenProvider(script string, good map[string]any) *recordingDiscoveryProvider {
	return &recordingDiscoveryProvider{handler: func(n int, req providers.Request) (providers.Response, error) {
		plan := map[string]any{"kind": "starlark", "starlark": script, "measure": "sales_qty"}
		if req.Purpose != "discovery_specialist" {
			plan = map[string]any{"answer": "complete"}
		} else if n > 1 && good != nil {
			plan = good
		}
		raw, _ := json.Marshal(plan)
		return providers.Response{Text: string(raw), Parsed: plan}, nil
	}}
}

func TestDiscoverySpecialistRecoversInvalidStarlark(t *testing.T) {
	f := openFactory(t)
	d := defineDiscoveryDomain(t, f, model.PatternVocab{SliceKeys: []string{"store_id", "sku"}, Mechanisms: []string{"phantom_inventory"}})
	run := func(good map[string]any) (engine.DiscoveryQueryPlan, int, error) {
		prov := brokenThenProvider("import statistics\nresult = statistics.mean(records)", good)
		f.Provider, f.Roles.Worker = prov, prov
		plan, found, err := f.RunDiscoverySpecialist(context.Background(), d, engine.InvestigationRequest{Question: "find phantom inventory", Measures: []string{"sales_qty"}, GroupBy: []string{"store_id", "sku"}}, discoveryStarlarkFixtureRecords(), "all")
		return plan, len(found), err
	}
	// The general scan flags the planted slice, but a scan is not an answer.
	if plan, found, err := run(nil); err == nil || found != 0 || !strings.Contains(err.Error(), "starlark preflight") {
		t.Fatalf("an agent that never ran anything found nothing: %d findings, %v, %#v", found, err, plan)
	}
	plan, found, err := run(map[string]any{"findings": []any{map[string]any{"mechanism": "phantom_inventory", "slice": map[string]any{"store_id": "S2", "sku": "SKU-G1"}, "measure": "sales_qty"}}})
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Recovered || plan.Recovery != "repair_retry" || plan.Path != "repair_retry" || found != 1 {
		t.Fatalf("the next answer must recover the run: %d findings, %#v", found, plan)
	}
	events, err := f.Store.Events()
	if err != nil {
		t.Fatal(err)
	}
	seen := false
	for _, event := range events {
		seen = seen || event.Kind == "discovery_plan_recovered"
	}
	if !seen {
		t.Fatal("recovery must be recorded as a discovery_plan_recovered event")
	}
}

type errorDiscoveryProvider struct{}

func (errorDiscoveryProvider) Name() string { return "error-discovery" }

func (errorDiscoveryProvider) Complete(_ context.Context, req providers.Request) (providers.Response, error) {
	if req.Purpose == "discovery_specialist" {
		return providers.Response{}, fmt.Errorf("discovery model unavailable")
	}
	return providers.Response{Parsed: map[string]any{"answer": "complete"}}, nil
}

func discoveryStarlarkFixtureRecords() []map[string]any {
	var records []map[string]any
	for i := 0; i < 16; i++ {
		qty := 4.0
		if i >= 4 {
			qty = 0
		}
		records = append(records, map[string]any{"id": fmt.Sprintf("r%d", i), "store_id": "S2", "sku": "SKU-G1", "sales_qty": qty, "ts": fmt.Sprintf("2026-03-01T%02d:00:00Z", i)})
		records = append(records, map[string]any{"id": fmt.Sprintf("c%d", i), "store_id": "S1", "sku": "SKU-D1", "sales_qty": 5.0, "ts": fmt.Sprintf("2026-03-01T%02d:00:00Z", i)})
	}
	return records
}

func TestSwarmInvestigationRecoversInvalidDiscoveryPlan(t *testing.T) {
	f := openFactory(t)
	prov := brokenThenProvider("try:\n    result = []", map[string]any{"findings": []any{}})
	f.Provider, f.Roles.Worker = prov, prov
	d := defineDiscoveryDomain(t, f, model.PatternVocab{SliceKeys: []string{"store_id", "sku"}, Mechanisms: []string{"phantom_inventory"}})
	run, err := f.StartInvestigation(engine.InvestigationRequest{
		DomainID: d.ID, Question: "recover swarm", Records: discoveryStarlarkFixtureRecords(),
		Measures: []string{"sales_qty"}, Swarm: true, Wait: true, MaxRounds: 1, Intake: boolPtr(false),
	})
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != model.InvestigationCompleted {
		t.Fatalf("recovered swarm should complete, status=%s error=%s stop=%s", run.Status, run.Error, run.StopReason)
	}
	if run.NoPattern && len(run.ConfirmedPatterns) == 0 && len(run.FailedPartitions) > 0 {
		t.Fatalf("recovered swarm reported no_pattern after execution failure: %#v", run)
	}
}

func TestSwarmInvestigationDistinguishesExecutionFailureFromNoPattern(t *testing.T) {
	f := openFactory(t)
	prov := errorDiscoveryProvider{}
	f.Provider = prov
	f.Roles.Worker = prov
	d := defineDiscoveryDomain(t, f, model.PatternVocab{SliceKeys: []string{"store_id", "sku"}})
	run, err := f.StartInvestigation(engine.InvestigationRequest{
		DomainID: d.ID, Question: "failed swarm", Records: discoveryStarlarkFixtureRecords(),
		Measures: []string{"sales_qty"}, Swarm: true, Wait: true, MaxRounds: 1, Intake: boolPtr(false),
	})
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != model.InvestigationFailed {
		t.Fatalf("execution failure must not complete as no_pattern: status=%s no_pattern=%v stop=%s error=%s", run.Status, run.NoPattern, run.StopReason, run.Error)
	}
	if run.NoPattern {
		t.Fatal("failed discovery must not report no_pattern")
	}
	if run.StopReason != "execution_error" {
		t.Fatalf("stop_reason=%s", run.StopReason)
	}
	results, err := f.InvestigationResults(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if results["status"] != model.InvestigationFailed || results["no_pattern"] != false {
		t.Fatalf("results %#v", results)
	}
}
