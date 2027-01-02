package discovery

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func phantomRecordsChronological() []map[string]any {
	var rows []map[string]any
	for day := 1; day <= 20; day++ {
		ts := fmt.Sprintf("2026-01-%02d", day)
		// S1 has phantom inventory: high on_hand=15 with zero sales.
		rows = append(rows,
			map[string]any{"ts": ts, "store_id": "S1", "sku": "SKU-A", "sales": 0.0, "on_hand": 15.0},
			map[string]any{"ts": ts, "store_id": "S2", "sku": "SKU-A", "sales": 12.0 + float64(day%3), "on_hand": 15.0},
			map[string]any{"ts": ts, "store_id": "S3", "sku": "SKU-A", "sales": 11.0 + float64(day%2), "on_hand": 14.0},
		)
	}
	return rows
}

func phantomRecordsEntityOnly() []map[string]any {
	var rows []map[string]any
	for i := 0; i < 6; i++ {
		for _, st := range []struct {
			id    string
			sales float64
		}{
			{"S1", 0.0}, {"S2", 12.0}, {"S3", 11.0}, {"S4", 0.0}, {"S5", 13.0},
			{"S6", 0.0}, {"S7", 12.0}, {"S8", 0.0}, {"S9", 11.5}, {"S10", 12.5},
		} {
			rows = append(rows, map[string]any{
				"store_id": st.id,
				"sales":    st.sales + float64(i%2)*0.1,
				"on_hand":  15.0,
			})
		}
	}
	return rows
}

const validPhantomStarlark = `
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

const validPhantomSQL = `
SELECT store_id, COUNT(*) AS support, AVG(sales) AS effect
FROM records
WHERE on_hand > 0 AND sales <= 0.5
GROUP BY store_id
HAVING COUNT(*) >= 2
`

func TestDetectorModuleSandboxDryRunExecutesNotOnlyParses(t *testing.T) {
	d := model.Domain{ID: "retail", PatternVocab: model.PatternVocab{SliceKeys: []string{"store_id"}, TimeFields: []string{"ts"}}}
	// Syntactically valid Starlark that fails at runtime (division by zero).
	runtimeBroken := model.PatternDetector{
		ID:        "det_broken",
		Kind:      "starlark",
		Mechanism: "phantom_inventory",
		Metric:    "sales",
		Code:      "x = 1 / 0\nresult = []",
	}
	if _, err := ValidateDetectorModule(context.Background(), runtimeBroken, d, phantomRecordsChronological()); err == nil {
		t.Fatalf("expected runtime-broken starlark detector to fail sandbox dry-run execution")
	}

	// Candidate code cannot write data via SQL or load() external files/network.
	writeSQL := model.PatternDetector{
		ID:        "det_write",
		Kind:      "sql",
		Mechanism: "phantom_inventory",
		Code:      "DELETE FROM records WHERE store_id = 'S1'",
	}
	if _, err := ValidateDetectorModule(context.Background(), writeSQL, d, phantomRecordsChronological()); err == nil {
		t.Fatalf("expected write SQL detector to be refused")
	}

	loadStar := model.PatternDetector{
		ID:        "det_load",
		Kind:      "starlark",
		Mechanism: "phantom_inventory",
		Code:      `load("net.star", "fetch")`,
	}
	if _, err := ValidateDetectorModule(context.Background(), loadStar, d, phantomRecordsChronological()); err == nil {
		t.Fatalf("expected load() starlark detector to be refused")
	}
}

func TestDetectorModuleAntiLeakageAndFaithfulness(t *testing.T) {
	d := model.Domain{ID: "retail", PatternVocab: model.PatternVocab{SliceKeys: []string{"store_id"}, TimeFields: []string{"ts"}}}
	rows := phantomRecordsChronological()
	rows[0]["record_id"] = "planted_rec_999999"

	// 1. Ignores records (returns hardcoded hit on empty input).
	ignores := model.PatternDetector{
		Kind:      "starlark",
		Mechanism: "phantom_inventory",
		Metric:    "sales",
		Code:      `# on_hand sales records\nresult = [{"mechanism": "phantom_inventory", "slice": {"store_id": "S1"}, "measure": "sales", "support": 5, "effect": 1.0}]`,
	}
	if err := CheckDetectorLeakage(context.Background(), ignores, d, rows); err == nil {
		t.Fatalf("expected detector that ignores records to fail anti-leakage check")
	}

	// 2. Embeds a specific record ID constant.
	embedsID := model.PatternDetector{
		Kind:      "starlark",
		Mechanism: "phantom_inventory",
		Metric:    "sales",
		Code:      `result = [{"mechanism": "phantom_inventory", "slice": {"store_id": r["store_id"]}, "measure": "sales"} for r in records if r.get("record_id") == "planted_rec_999999" and r["on_hand"] > 0]`,
	}
	if err := CheckDetectorLeakage(context.Background(), embedsID, d, rows); err == nil {
		t.Fatalf("expected detector embedding specific record id to fail anti-leakage check")
	}

	// 3. References forbidden oracle/label token.
	oracle := model.PatternDetector{
		Kind:      "starlark",
		Mechanism: "phantom_inventory",
		Metric:    "sales",
		Code:      `result = [{"mechanism": "phantom_inventory", "slice": {"store_id": r["store_id"]}} for r in records if r.get("ground_truth")]`,
	}
	if err := CheckDetectorLeakage(context.Background(), oracle, d, rows); err == nil {
		t.Fatalf("expected detector referencing ground_truth to fail anti-leakage check")
	}

	// 4. Faithfulness: claims phantom_inventory but ignores inventory/on_hand.
	unfaithful := model.PatternDetector{
		Kind:      "starlark",
		Mechanism: "phantom_inventory",
		Metric:    "sales",
		Code:      `result = [{"mechanism": "phantom_inventory", "slice": {"store_id": r["store_id"]}, "measure": "sales"} for r in records if r["sales"] > 5]`,
	}
	if err := CheckDetectorFaithfulness(unfaithful); err == nil {
		t.Fatalf("expected phantom_inventory detector ignoring inventory/on_hand to fail faithfulness check")
	}
}

func TestDetectorModuleBacktestChronologicalAndEntityHoldout(t *testing.T) {
	d := model.Domain{ID: "retail", PatternVocab: model.PatternVocab{SliceKeys: []string{"store_id"}, TimeFields: []string{"ts"}}}

	// 1. Chronological holdout with Starlark detector.
	starDet := model.PatternDetector{
		ID:        "det_phantom_star",
		Kind:      "starlark",
		Mechanism: "phantom_inventory",
		Metric:    "sales",
		GroupBy:   []string{"store_id"},
		Code:      validPhantomStarlark,
	}
	res, err := BacktestDetectorModule(context.Background(), starDet, d, phantomRecordsChronological(), 0.0, "2027-01-02T00:00:00Z")
	if err != nil {
		t.Fatalf("BacktestDetectorModule chronological: %v", err)
	}
	if !res.Kept || res.Score.HoldoutSplit != DetectorSplitChronological || res.Score.HoldoutScore <= 0 {
		t.Fatalf("expected chronological backtest to keep valid phantom detector, got %+v", res)
	}

	// 2. Chronological holdout with SQL detector.
	sqlDet := model.PatternDetector{
		ID:        "det_phantom_sql",
		Kind:      "sql",
		Mechanism: "phantom_inventory",
		Metric:    "sales",
		GroupBy:   []string{"store_id"},
		Code:      validPhantomSQL,
	}
	sqlRes, err := BacktestDetectorModule(context.Background(), sqlDet, d, phantomRecordsChronological(), 0.0, "2027-01-02T00:00:00Z")
	if err != nil {
		t.Fatalf("BacktestDetectorModule sql: %v", err)
	}
	if !sqlRes.Kept || sqlRes.Score.HoldoutSplit != DetectorSplitChronological {
		t.Fatalf("expected SQL phantom detector to pass chronological backtest, got %+v", sqlRes)
	}

	// 3. Entity-block holdout when no timestamps exist (never interleaved).
	dNoTime := model.Domain{ID: "retail", PatternVocab: model.PatternVocab{SliceKeys: []string{"store_id"}}}
	entRes, err := BacktestDetectorModule(context.Background(), starDet, dNoTime, phantomRecordsEntityOnly(), 0.0, "2027-01-02T00:00:00Z")
	if err != nil {
		t.Fatalf("BacktestDetectorModule entity-block: %v", err)
	}
	if entRes.Score.HoldoutSplit != DetectorSplitEntityBlock {
		t.Fatalf("expected entity_block holdout split, got %q", entRes.Score.HoldoutSplit)
	}
	if !entRes.Kept {
		t.Fatalf("expected entity-block backtest to keep valid phantom detector, got %+v", entRes)
	}

	// 4. Candidate without holdout lift (baseline >= holdout score) is not kept.
	noLift, err := BacktestDetectorModule(context.Background(), starDet, d, phantomRecordsChronological(), 1.0, "2027-01-02T00:00:00Z")
	if err != nil {
		t.Fatalf("BacktestDetectorModule no-lift: %v", err)
	}
	if noLift.Kept || !strings.Contains(noLift.Reason, "insufficient holdout lift") {
		t.Fatalf("expected candidate without lift to be rejected, got %+v", noLift)
	}
}

func TestDetectorVersioningRetireRestoreAndDedupe(t *testing.T) {
	vocab := &model.PatternVocab{SliceKeys: []string{"store_id"}}
	v1, err := PromoteDetectorVersion(vocab, model.PatternDetector{
		ID: "det_1", Kind: "starlark", Mechanism: "phantom_inventory", Metric: "sales", Code: validPhantomStarlark,
	}, model.DetectorScore{HoldoutScore: 0.7, Lift: 0.7, Kept: true}, "2027-01-01T00:00:00Z")
	if err != nil || v1.Version != 1 {
		t.Fatalf("expected v1 promoted, got %+v, err=%v", v1, err)
	}

	// Duplicate active detector with different ID is refused.
	if _, err := PromoteDetectorVersion(vocab, model.PatternDetector{
		ID: "det_dup", Kind: "starlark", Mechanism: "phantom_inventory", Metric: "sales", Code: validPhantomStarlark,
	}, model.DetectorScore{HoldoutScore: 0.7, Lift: 0.7, Kept: true}, "2027-01-01T01:00:00Z"); err == nil {
		t.Fatalf("expected duplicate active detector to be refused")
	}

	// Promote v2 for det_1; v1 in DetectorVersions must remain immutable.
	v2Code := validPhantomStarlark + "\n# v2"
	v2, err := PromoteDetectorVersion(vocab, model.PatternDetector{
		ID: "det_1", Kind: "starlark", Mechanism: "phantom_inventory", Metric: "sales", Code: v2Code,
	}, model.DetectorScore{HoldoutScore: 0.85, Lift: 0.85, Kept: true}, "2027-01-02T00:00:00Z")
	if err != nil || v2.Version != 2 {
		t.Fatalf("expected v2 promoted, got %+v, err=%v", v2, err)
	}
	if vocab.DetectorVersions[0].Version != 1 || vocab.DetectorVersions[0].Code != validPhantomStarlark {
		t.Fatalf("expected v1 snapshot to stay immutable, got %+v", vocab.DetectorVersions[0])
	}

	// Retire det_1 and verify it is removed from active Detectors.
	if err := RetireDetector(vocab, "det_1", "lost lift"); err != nil {
		t.Fatalf("RetireDetector: %v", err)
	}
	if len(vocab.Detectors) != 0 {
		t.Fatalf("expected active Detectors to be empty after retirement, got %d", len(vocab.Detectors))
	}

	// Restore v1 and verify its exact code is active again.
	restored, err := RestoreDetectorVersion(vocab, "det_1", 1, "2027-01-03T00:00:00Z")
	if err != nil {
		t.Fatalf("RestoreDetectorVersion: %v", err)
	}
	if restored.Code != validPhantomStarlark || len(vocab.Detectors) != 1 || vocab.Detectors[0].ID != "det_1" {
		t.Fatalf("expected restored v1 code to be active, got %+v", restored)
	}
}
