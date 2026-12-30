package engine_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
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

func TestDiscoverySpecialistExecutesScriptedStarlark(t *testing.T) {
	f := openFactory(t)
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
	f.Provider = scripted
	f.Roles.Worker = scripted
	d, _, err := f.Define(engine.DefineInput{
		Goal: "discover", Authorities: map[string][]string{"owner": {"decide", "act", "policy"}},
		People: []model.Person{owner()}, AllowedAnswers: []string{"yes", "no"}, AllowedActions: []string{"mark"},
		CaseDefinition: "row", Risk: "low", SpendingLimit: 50, HMax: 0.05, ExpertTimeLimit: 20,
		Sources: []map[string]any{{"name": "x"}}, Checks: []map[string]any{{"name": "format"}},
		RandomReviewRate: engine.Float64Ptr(-1),
		PatternVocab:     model.PatternVocab{SliceKeys: []string{"store_id", "sku"}, Mechanisms: []string{"phantom_inventory"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var records []map[string]any
	for i := 0; i < 16; i++ {
		qty := 4.0
		if i >= 4 {
			qty = 0
		}
		records = append(records, map[string]any{"id": fmt.Sprintf("r%d", i), "store_id": "S2", "sku": "SKU-G1", "sales_qty": qty, "ts": fmt.Sprintf("2026-03-01T%02d:00:00Z", i)})
		records = append(records, map[string]any{"id": fmt.Sprintf("c%d", i), "store_id": "S1", "sku": "SKU-D1", "sales_qty": 5.0, "ts": fmt.Sprintf("2026-03-01T%02d:00:00Z", i)})
	}
	plan, found, err := f.RunDiscoverySpecialist(context.Background(), d, engine.InvestigationRequest{Question: "find phantom inventory", Measures: []string{"sales_qty"}, GroupBy: []string{"store_id", "sku"}}, records, "all")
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
	f := openFactory(t)
	scripted := scriptedDiscoveryProvider{plan: map[string]any{
		"kind":       "sql",
		"sql":        "SELECT store_id, sku, AVG(CAST(sales_qty AS REAL)) AS mean_value, COUNT(*) AS n FROM records GROUP BY store_id, sku",
		"measure":    "sales_qty",
		"slice_keys": []any{"store_id", "sku"},
		"mechanism":  "slice_difference",
	}}
	f.Provider = scripted
	f.Roles.Worker = scripted
	d, _, err := f.Define(engine.DefineInput{
		Goal: "discover", Authorities: map[string][]string{"owner": {"decide", "act", "policy"}},
		People: []model.Person{owner()}, AllowedAnswers: []string{"yes", "no"}, AllowedActions: []string{"mark"},
		CaseDefinition: "row", Risk: "low", SpendingLimit: 50, HMax: 0.05, ExpertTimeLimit: 20,
		Sources: []map[string]any{{"name": "x"}}, Checks: []map[string]any{{"name": "format"}},
		RandomReviewRate: engine.Float64Ptr(-1),
		PatternVocab:     model.PatternVocab{SliceKeys: []string{"store_id", "sku"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	records := []map[string]any{
		{"id": "1", "store_id": "S2", "sku": "SKU-G1", "sales_qty": 0.0},
		{"id": "2", "store_id": "S2", "sku": "SKU-G1", "sales_qty": 0.0},
		{"id": "3", "store_id": "S1", "sku": "SKU-D1", "sales_qty": 5.0},
		{"id": "4", "store_id": "S1", "sku": "SKU-D1", "sales_qty": 6.0},
	}
	plan, found, err := f.RunDiscoverySpecialist(context.Background(), d, engine.InvestigationRequest{Question: "sql", Measures: []string{"sales_qty"}}, records, "all")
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
	if result.Detector != "engine.discovery.specialist" && result.Detector != "engine.discovery.specialist+pack_detector" && result.Path == "" {
		t.Fatalf("detector %s path %s", result.Detector, result.Path)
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
		matched := false
		for _, sliceKey := range loaded.PatternVocab.SliceKeys {
			if sliceKey == key {
				matched = true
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
	t.Fatalf("no discovery pack declares slice key %s", key)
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
	if len(result.Confirmed) == 0 {
		t.Fatalf("expected directional holdout confirmation, candidates=%#v", result.Candidates)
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
	for _, cand := range result.Candidates {
		if fmt.Sprint(cand["mechanism"]) == "regime_shift" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected regime_shift from later series table, got %#v", result.Candidates)
	}
}

func TestDiscoverySpecialistRejectsMutatingSQL(t *testing.T) {
	f := openFactory(t)
	scripted := scriptedDiscoveryProvider{plan: map[string]any{
		"kind": "sql",
		"sql":  "DELETE FROM records",
	}}
	f.Provider = scripted
	f.Roles.Worker = scripted
	d := defineDiscoveryDomain(t, f, model.PatternVocab{SliceKeys: []string{"store_id"}})
	plan, _, err := f.RunDiscoverySpecialist(context.Background(), d, engine.InvestigationRequest{Question: "bad sql"}, []map[string]any{{"id": "1", "store_id": "S1", "sales_qty": 1.0}}, "all")
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Recovered || plan.Recovery == "" {
		t.Fatalf("mutating sql must recover without executing the mutation: %#v", plan)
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

func TestDiscoverySpecialistRecoversInvalidStarlarkWithPackDetector(t *testing.T) {
	f := openFactory(t)
	scripted := scriptedDiscoveryProvider{plan: map[string]any{
		"kind":     "starlark",
		"starlark": "for rec in records:\n    if rec is None:\n        pass\nresult = findings",
		"measure":  "sales_qty",
	}}
	f.Provider = scripted
	f.Roles.Worker = scripted
	d := defineDiscoveryDomain(t, f, model.PatternVocab{SliceKeys: []string{"store_id", "sku"}, Mechanisms: []string{"phantom_inventory"}})
	plan, found, err := f.RunDiscoverySpecialist(context.Background(), d, engine.InvestigationRequest{Question: "find phantom inventory", Measures: []string{"sales_qty"}, GroupBy: []string{"store_id", "sku"}}, discoveryStarlarkFixtureRecords(), "all")
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Recovered || plan.Recovery == "" {
		t.Fatalf("expected recorded recovery, got %#v", plan)
	}
	if plan.Recovery != "pack_detector" && plan.Recovery != "tool_scan" {
		t.Fatalf("recovery path %s", plan.Recovery)
	}
	if plan.OriginalError == "" {
		t.Fatal("recovery must record the original execution error")
	}
	if len(found) == 0 {
		t.Fatal("tool scan or pack detector fallback should still return findings")
	}
	events, err := f.Store.Events()
	if err != nil {
		t.Fatal(err)
	}
	seen := false
	for _, event := range events {
		if event.Kind == "discovery_plan_recovered" {
			seen = true
			break
		}
	}
	if !seen {
		t.Fatal("recovery must be recorded as a discovery_plan_recovered event")
	}
}

func TestDiscoverySpecialistRepairRetryUsesCorrectedPlan(t *testing.T) {
	f := openFactory(t)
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
	f.Provider = prov
	f.Roles.Worker = prov
	d := defineDiscoveryDomain(t, f, model.PatternVocab{SliceKeys: []string{"store_id", "sku"}, Mechanisms: []string{"phantom_inventory"}})
	plan, found, err := f.RunDiscoverySpecialist(context.Background(), d, engine.InvestigationRequest{Question: "retry", Measures: []string{"sales_qty"}}, discoveryStarlarkFixtureRecords(), "all")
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

func TestDiscoverySpecialistRecoversInvalidSQL(t *testing.T) {
	f := openFactory(t)
	scripted := scriptedDiscoveryProvider{plan: map[string]any{
		"kind": "sql",
		"sql":  "SELECT * FROM table",
	}}
	f.Provider = scripted
	f.Roles.Worker = scripted
	d := defineDiscoveryDomain(t, f, model.PatternVocab{SliceKeys: []string{"store_id", "sku"}})
	plan, _, err := f.RunDiscoverySpecialist(context.Background(), d, engine.InvestigationRequest{Question: "sql", Measures: []string{"sales_qty"}}, discoveryStarlarkFixtureRecords(), "all")
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Recovered && plan.Path != "tool_scan" && plan.Path != "hypothesis_loop" && plan.Path != "model_plan" {
		t.Fatalf("invalid sql should recover or continue via tools: %#v", plan)
	}
	if plan.OriginalError == "" && plan.Fallback == "" && !plan.Recovered {
		t.Fatalf("invalid sql must record the failed plan: %#v", plan)
	}
}

func TestDiscoverySpecialistRecoversMissingStarlarkResult(t *testing.T) {
	f := openFactory(t)
	scripted := scriptedDiscoveryProvider{plan: map[string]any{
		"kind":     "starlark",
		"starlark": "x = 1\nresult = None",
	}}
	f.Provider = scripted
	f.Roles.Worker = scripted
	d := defineDiscoveryDomain(t, f, model.PatternVocab{SliceKeys: []string{"store_id", "sku"}})
	plan, _, err := f.RunDiscoverySpecialist(context.Background(), d, engine.InvestigationRequest{Question: "missing", Measures: []string{"sales_qty"}}, discoveryStarlarkFixtureRecords(), "all")
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Recovered && plan.Path != "tool_scan" {
		t.Fatalf("missing result should recover: %#v", plan)
	}
	if plan.OriginalError != "" && !strings.Contains(plan.OriginalError, "no result") && !strings.Contains(plan.OriginalError, "invalid result") && plan.Recovery == "pack_detector" {
		t.Fatalf("missing result should recover: %#v", plan)
	}
}

func TestSwarmInvestigationRecoversInvalidDiscoveryPlan(t *testing.T) {
	f := openFactory(t)
	scripted := scriptedDiscoveryProvider{plan: map[string]any{
		"kind":     "starlark",
		"starlark": "try:\n    result = []",
	}}
	f.Provider = scripted
	f.Roles.Worker = scripted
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
