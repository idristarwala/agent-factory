package discovery

import (
	"encoding/csv"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/domains"
	"github.com/idristarwala/agent-factory/internal/model"
)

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

func loadDiscoveryPack(t *testing.T, keys ...string) model.Domain {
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
		found := true
		for _, key := range keys {
			has := false
			for _, sliceKey := range loaded.PatternVocab.SliceKeys {
				if sliceKey == key {
					has = true
					break
				}
			}
			if !has {
				found = false
				break
			}
		}
		if !found {
			continue
		}
		hasShift := false
		for _, detector := range loaded.PatternVocab.Detectors {
			if detector.Mechanism == "regime_shift" && detector.Metric == "value" {
				hasShift = true
				break
			}
		}
		if hasShift {
			return model.Domain{ID: loaded.ID, PatternVocab: loaded.PatternVocab}
		}
	}
	t.Fatalf("no discovery pack declares slice keys %v", keys)
	return model.Domain{}
}

func loadPhase13Fixture(t *testing.T, scenario string) ([]map[string]any, []map[string]any) {
	t.Helper()
	root := filepath.Join("..", "..", "benchmarks", "phase13", "fixtures", scenario)
	return loadPhase13Dir(t, filepath.Join(root, "agent")), loadPhase13Dir(t, filepath.Join(root, "heldout"))
}

func loadPhase13Dir(t *testing.T, dir string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, table := range []string{"sales", "inventory", "deliveries", "tickets", "promotions", "series"} {
		path := filepath.Join(dir, table+".csv")
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		rows, err := csv.NewReader(f).ReadAll()
		_ = f.Close()
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) < 2 {
			continue
		}
		header := rows[0]
		for i, row := range rows[1:] {
			item := map[string]any{"id": fmt.Sprintf("%s-%s-%d", filepath.Base(dir), table, i+1), "table": table}
			for j, col := range header {
				if j < len(row) {
					item[col] = row[j]
				}
			}
			out = append(out, item)
		}
	}
	return out
}

func recoveredEvent(host *fakeHost) bool {
	for _, event := range host.events {
		if event["kind"] == "discovery_plan_recovered" {
			return true
		}
	}
	return false
}
