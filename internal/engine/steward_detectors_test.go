package engine_test

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/domains"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/store"
)

const stewardPhantomStarlark = `
counts = {}
zeros = {}
for r in records:
    st = r["store_id"]
    counts[st] = counts.get(st, 0) + 1
    if r["on_hand"] > 0 and r["sales"] <= 0.5:
        zeros[st] = zeros.get(st, 0) + 1
out = []
for st, c in counts.items():
    if c >= 2 and zeros.get(st, 0) >= c:
        out.append({"mechanism": "phantom_inventory", "slice": {"store_id": st}, "measure": "sales", "support": c, "effect": 1.0})
result = out
`

func stewardRetailRecords(withOutage bool) []map[string]any {
	var rows []map[string]any
	for day := 1; day <= 20; day++ {
		ts := fmt.Sprintf("2026-01-%02d", day)
		s1Sales := 12.0 + float64(day%2)
		if withOutage {
			s1Sales = 0.0
		}
		rows = append(rows,
			map[string]any{"ts": ts, "store_id": "S1", "sales": s1Sales, "on_hand": 15.0},
			map[string]any{"ts": ts, "store_id": "S2", "sales": 12.0 + float64(day%3), "on_hand": 15.0},
			map[string]any{"ts": ts, "store_id": "S3", "sales": 11.0 + float64(day%2), "on_hand": 14.0},
		)
	}
	return rows
}

// stewardRetailUnsupportedRecords has S1, S2, S3 all at sales=0 on holdout
// (no selectivity / zero holdout effect size) so a detector that flags every
// store emits unsupported findings on holdout and is retired.
func stewardRetailUnsupportedRecords() []map[string]any {
	var rows []map[string]any
	for day := 1; day <= 20; day++ {
		ts := fmt.Sprintf("2026-01-%02d", day)
		rows = append(rows,
			map[string]any{"ts": ts, "store_id": "S1", "sales": 0.0, "on_hand": 15.0},
			map[string]any{"ts": ts, "store_id": "S2", "sales": 0.0, "on_hand": 15.0},
			map[string]any{"ts": ts, "store_id": "S3", "sales": 0.0, "on_hand": 14.0},
		)
	}
	return rows
}

type recordingDetectorProvider struct {
	mu          sync.Mutex
	stewardReqs []providers.Request
	investReqs  []providers.Request
	detectorID  string
}

func (p *recordingDetectorProvider) Name() string { return "fake-detector-steward" }

func (p *recordingDetectorProvider) Complete(_ context.Context, req providers.Request) (providers.Response, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if req.Purpose == providers.PurposeSteward {
		p.stewardReqs = append(p.stewardReqs, req)
		detID := p.detectorID
		if detID == "" {
			detID = "det_phantom"
		}
		design := map[string]any{
			"id":              "retail-det",
			"case_definition": "dataset",
			"skill":           "Investigate retail inventory anomalies.",
			"tools":           []string{"query_sql", "run_script"},
			"detectors": []map[string]any{
				{
					"id":        detID,
					"kind":      "starlark",
					"mechanism": "phantom_inventory",
					"metric":    "sales",
					"group_by":  []string{"store_id"},
					"code":      stewardPhantomStarlark,
				},
			},
			"agents": []map[string]any{
				{"id": "investigator", "role": "analyst", "prompt": "Find phantom inventory.", "tools": []string{"query_sql", "run_script"}},
			},
		}
		raw, _ := json.Marshal(design)
		return providers.Response{Text: string(raw), Parsed: design}, nil
	}
	p.investReqs = append(p.investReqs, req)
	ans := map[string]any{"findings": []any{}}
	raw, _ := json.Marshal(ans)
	return providers.Response{Text: string(raw), Parsed: ans}, nil
}

func TestStewardWritesBacktestsVersionsRetiresAndRestoresDetectors(t *testing.T) {
	prov := &recordingDetectorProvider{detectorID: "my phantom!"}
	f, err := engine.Open(filepath.Join(t.TempDir(), "steward-det.db"), prov, clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()

	// 1. Steward proposes a detector during BuildSwarm; check request offers detectors
	// in JSON schema and invalid id "my phantom!" is slugified to "my_phantom".
	built, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{
		Goal:    "Find phantom inventory across stores",
		Mode:    "investigation",
		Records: stewardRetailRecords(true),
	})
	if err != nil {
		t.Fatalf("BuildSwarm: %v", err)
	}
	if len(prov.stewardReqs) == 0 {
		t.Fatalf("expected at least one steward model request")
	}
	props, _ := prov.stewardReqs[0].JSONSchema["properties"].(map[string]any)
	if _, ok := props["detectors"]; !ok {
		t.Fatalf("expected steward JSON schema to offer detectors property, got keys %v", props)
	}

	d, err := store.GetTyped[model.Domain](f.Store, "domain", built.DomainID)
	if err != nil {
		t.Fatalf("GetTyped domain: %v", err)
	}
	if len(d.PatternVocab.Detectors) != 1 || d.PatternVocab.Detectors[0].ID != "my_phantom" || d.PatternVocab.Detectors[0].Version != 1 {
		t.Fatalf("expected kept slugified v1 detector my_phantom on built domain, got %+v", d.PatternVocab.Detectors)
	}
	if len(d.PatternVocab.DetectorVersions) != 1 {
		t.Fatalf("expected 1 immutable detector version recorded, got %d", len(d.PatternVocab.DetectorVersions))
	}

	// 2. Open investigation agent ACTUALLY receives detector_my_phantom in req.Tools!
	_, err = f.StartDatasetInvestigation(context.Background(), built.DomainID, "Check inventory", map[string][]map[string]any{"records": stewardRetailRecords(true)})
	if err != nil {
		t.Fatalf("StartDatasetInvestigation: %v", err)
	}
	if len(prov.investReqs) == 0 {
		t.Fatalf("expected open investigation to invoke model")
	}
	hasDetectorTool := false
	for _, tool := range prov.investReqs[0].Tools {
		if tool.Function.Name == "detector_my_phantom" {
			hasDetectorTool = true
			break
		}
	}
	if !hasDetectorTool {
		t.Fatalf("expected open investigation agent to receive tool detector_my_phantom, got %+v", prov.investReqs[0].Tools)
	}

	// 3. Second build on the SAME domain preserves v1 detector and history.
	if _, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{
		DomainID: built.DomainID,
		Goal:     "Find phantom inventory across stores",
		Mode:     "investigation",
		Records:  stewardRetailRecords(true),
	}); err != nil {
		t.Fatalf("second BuildSwarm: %v", err)
	}
	d2, err := store.GetTyped[model.Domain](f.Store, "domain", built.DomainID)
	if err != nil {
		t.Fatal(err)
	}
	if len(d2.PatternVocab.Detectors) != 1 || len(d2.PatternVocab.DetectorVersions) < 1 || d2.PatternVocab.DetectorVersions[0].Version != 1 {
		t.Fatalf("expected second build to preserve v1 detector history, got active=%d versions=%+v", len(d2.PatternVocab.Detectors), d2.PatternVocab.DetectorVersions)
	}

	// 4. Quiet period (no outage anywhere) does NOT retire healthy detector.
	_, quietRetired, err := f.BacktestAndPromoteDetectors(context.Background(), built.DomainID, nil, stewardRetailRecords(false), 0.0)
	if err != nil {
		t.Fatalf("BacktestAndPromoteDetectors quiet pass: %v", err)
	}
	if len(quietRetired) != 0 {
		t.Fatalf("expected quiet period not to retire detector, got %v", quietRetired)
	}

	// 5. Unsupported/unselective holdout findings retire the detector.
	_, retired, err := f.BacktestAndPromoteDetectors(context.Background(), built.DomainID, nil, stewardRetailUnsupportedRecords(), 0.0)
	if err != nil {
		t.Fatalf("BacktestAndPromoteDetectors retire pass: %v", err)
	}
	if len(retired) != 1 || retired[0] != "my_phantom" {
		t.Fatalf("expected my_phantom to be retired on degraded data, got %v", retired)
	}

	// 6. Policy actor can restore immutable v1.
	ownerID, err := f.LocalOwner()
	if err != nil {
		t.Fatalf("LocalOwner: %v", err)
	}
	restored, err := f.RestoreDetectorVersion(ownerID, built.DomainID, "my_phantom", 1)
	if err != nil {
		t.Fatalf("RestoreDetectorVersion: %v", err)
	}
	if restored.Code != strings.TrimSpace(stewardPhantomStarlark) {
		t.Fatalf("expected restored detector to preserve v1 code, got %q", restored.Code)
	}
}

func TestDetectorToolRespectsHiddenColumnsAndSessionBudget(t *testing.T) {
	f, err := engine.Open(filepath.Join(t.TempDir(), "det-hidden.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()

	def := &domains.Domain{
		ID: "hidden-det", Version: "0.1.0", Goal: "discover", CaseDefinition: "dataset",
		Skill:          "Investigate retail datasets.",
		AllowedAnswers: []string{"yes", "no"}, Risk: "low", HMax: 0.05, SpendingLimit: 10, ExpertTimeLimit: 10,
		Authorities: map[string][]string{"owner": {"decide", "policy"}},
		Sources:     []map[string]any{{"name": "sales"}},
		Checks:      []map[string]any{{"name": "format"}},
		CodeMode:    model.CodeModeConfig{Enabled: true},
		PatternVocab: model.PatternVocab{
			SliceKeys: []string{"store_id"},
			Tasks:     []string{"investigation"},
			Detectors: []model.PatternDetector{
				{
					ID:        "peek_secret",
					Version:   1,
					Kind:      "sql",
					Mechanism: "zero_run",
					Metric:    "sales",
					Code:      "SELECT store_id, secret_answer FROM records",
				},
				{
					ID:        "safe_zero",
					Version:   1,
					Kind:      "sql",
					Mechanism: "zero_run",
					Metric:    "sales",
					GroupBy:   []string{"store_id", "email"},
					Code:      "SELECT store_id, email, COUNT(*) AS support FROM records WHERE sales <= 0.5 GROUP BY store_id, email",
				},
			},
		},
	}
	if _, _, err := f.LoadDomainDefinitionFromAPI("", def, nil); err != nil {
		t.Fatalf("LoadDomainDefinitionFromAPI: %v", err)
	}
	// Start an open investigation with hidden_columns=["secret_answer"] and PII in a visible column.
	rows := []map[string]any{
		{"ts": "2026-01-01", "store_id": "S1", "email": "alice@example.com", "sales": 0.0, "secret_answer": "ORACLE_SECRET_42"},
		{"ts": "2026-01-02", "store_id": "S2", "email": "bob@example.com", "sales": 20.0, "secret_answer": "ORACLE_SECRET_99"},
	}
	_, _ = f.StartInvestigationContext(context.Background(), engine.InvestigationRequest{
		DomainID:      "hidden-det",
		Question:      "check",
		Datasets:      map[string][]map[string]any{"records": rows},
		HiddenColumns: []string{"secret_answer"},
		OpenEnded:     true,
		Wait:          true,
	})

	d, err := store.GetTyped[model.Domain](f.Store, "domain", "hidden-det")
	if err != nil {
		t.Fatal(err)
	}
	c := model.Case{ID: "case-budget-1", DomainID: "hidden-det"}

	// 1. Detector trying to read hidden column MUST fail (no such column).
	_, err = f.InvokeInvestigationToolForTest(context.Background(), c, d, "detector_peek_secret", nil)
	if err == nil {
		t.Fatalf("expected detector referencing hidden column secret_answer to fail")
	}

	// 2. Personal data (email) returned by a detector MUST be masked by PromptResult.
	gotMask, err := f.InvokeInvestigationToolForTest(context.Background(), c, d, "detector_safe_zero", nil)
	if err != nil {
		t.Fatalf("detector_safe_zero: %v", err)
	}
	encoded, _ := json.Marshal(gotMask)
	if strings.Contains(string(encoded), "alice@example.com") {
		t.Fatalf("expected PromptResult to mask personal email in detector output, got %s", string(encoded))
	}

	// 3. Budget is enforced across detector calls (max 32 calls).
	hitBudget := false
	for i := 0; i < 40; i++ {
		if _, err := f.InvokeInvestigationToolForTest(context.Background(), c, d, "detector_safe_zero", nil); err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "budget") {
				hitBudget = true
				break
			}
			t.Fatalf("unexpected error on call %d: %v", i, err)
		}
	}
	if !hitBudget {
		t.Fatalf("expected detector tool calls to hit the 32-call investigation budget")
	}
}

func TestDomainLoaderValidatesVersionedSQLAndStarlarkDetectors(t *testing.T) {
	base := func(det model.PatternDetector) *domains.Domain {
		return &domains.Domain{
			ID: "det-pack", Version: "0.1.0", Goal: "discover", CaseDefinition: "dataset",
			AllowedAnswers: []string{"yes", "no"}, Risk: "low", HMax: 0.05, SpendingLimit: 10, ExpertTimeLimit: 10,
			Authorities: map[string][]string{"owner": {"decide"}},
			Sources:     []map[string]any{{"name": "x"}},
			Checks:      []map[string]any{{"name": "format"}},
			PatternVocab: model.PatternVocab{
				SliceKeys:  []string{"store_id"},
				Mechanisms: []string{"phantom_inventory"},
				Detectors:  []model.PatternDetector{det},
			},
		}
	}
	// Valid Starlark and SQL detector modules pass validation.
	if err := domains.ValidateDefinition(base(model.PatternDetector{
		ID: "d1", Version: 1, Kind: "starlark", Mechanism: "phantom_inventory", Code: stewardPhantomStarlark,
	})); err != nil {
		t.Fatalf("expected valid starlark detector to pass ValidateDefinition, got %v", err)
	}
	if err := domains.ValidateDefinition(base(model.PatternDetector{
		ID: "d2", Version: 1, Kind: "sql", Mechanism: "phantom_inventory", Code: "SELECT store_id FROM records WHERE on_hand > 0 AND sales = 0",
	})); err != nil {
		t.Fatalf("expected valid read-only sql detector to pass ValidateDefinition, got %v", err)
	}
	// Write SQL is refused by ValidateDefinition.
	if err := domains.ValidateDefinition(base(model.PatternDetector{
		ID: "d3", Version: 1, Kind: "sql", Mechanism: "phantom_inventory", Code: "DROP TABLE records",
	})); err == nil {
		t.Fatalf("expected destructive SQL detector to fail ValidateDefinition")
	}
}
