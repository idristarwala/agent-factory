package engine_test

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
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

type detectorStewardProvider struct{}

func (detectorStewardProvider) Name() string { return "fake-detector-steward" }

func (detectorStewardProvider) Complete(_ context.Context, _ providers.Request) (providers.Response, error) {
	design := map[string]any{
		"id":              "retail-det",
		"case_definition": "dataset",
		"skill":           "Investigate retail inventory anomalies.",
		"tools":           []string{"query_sql", "run_script"},
		"detectors": []map[string]any{
			{
				"id":        "det_phantom",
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

func TestStewardWritesBacktestsVersionsRetiresAndRestoresDetectors(t *testing.T) {
	f, err := engine.Open(filepath.Join(t.TempDir(), "steward-det.db"), detectorStewardProvider{}, clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()

	// 1. Steward proposes a detector during BuildSwarm; it is backtested, versioned, and stored.
	built, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{
		Goal:    "Find phantom inventory across stores",
		Mode:    "investigation",
		Records: stewardRetailRecords(true),
	})
	if err != nil {
		t.Fatalf("BuildSwarm: %v", err)
	}
	d, err := store.GetTyped[model.Domain](f.Store, "domain", built.DomainID)
	if err != nil {
		t.Fatalf("GetTyped domain: %v", err)
	}
	if len(d.PatternVocab.Detectors) != 1 || d.PatternVocab.Detectors[0].ID != "det_phantom" || d.PatternVocab.Detectors[0].Version != 1 {
		t.Fatalf("expected kept v1 detector det_phantom on built domain, got %+v", d.PatternVocab.Detectors)
	}
	if len(d.PatternVocab.DetectorVersions) != 1 {
		t.Fatalf("expected 1 immutable detector version recorded, got %d", len(d.PatternVocab.DetectorVersions))
	}

	// 2. Kept detector is callable as a read-only sandbox tool.
	found, err := f.RunDetectorTool(context.Background(), d, engine.DetectorToolName("det_phantom"), stewardRetailRecords(true))
	if err != nil || len(found) == 0 {
		t.Fatalf("expected RunDetectorTool to return findings, got %+v, err=%v", found, err)
	}

	// 3. When fresh data has no outage (detector loses holdout lift), re-evaluation retires it.
	_, retired, err := f.BacktestAndPromoteDetectors(context.Background(), built.DomainID, nil, stewardRetailRecords(false), 0.0)
	if err != nil {
		t.Fatalf("BacktestAndPromoteDetectors retire pass: %v", err)
	}
	if len(retired) != 1 || retired[0] != "det_phantom" {
		t.Fatalf("expected det_phantom to be retired after losing lift, got %v", retired)
	}

	// 4. Policy actor can restore immutable v1.
	ownerID, err := f.LocalOwner()
	if err != nil {
		t.Fatalf("LocalOwner: %v", err)
	}
	restored, err := f.RestoreDetectorVersion(ownerID, built.DomainID, "det_phantom", 1)
	if err != nil {
		t.Fatalf("RestoreDetectorVersion: %v", err)
	}
	if restored.Code != strings.TrimSpace(stewardPhantomStarlark) {
		t.Fatalf("expected restored detector to preserve v1 code, got %q", restored.Code)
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
