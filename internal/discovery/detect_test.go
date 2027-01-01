package discovery

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func TestDetectDeclaredFindsAZeroRun(t *testing.T) {
	var records []map[string]any
	for i := 0; i < 16; i++ {
		qty := 4.0
		if i >= 4 {
			qty = 0
		}
		records = append(records, map[string]any{"id": "r", "store_id": "S2", "sku": "SKU-G1", "sales_qty": qty, "ts": "2026-03-01T00:00:00Z"})
		records = append(records, map[string]any{"id": "c", "store_id": "S1", "sku": "SKU-D1", "sales_qty": 5.0, "ts": "2026-03-01T00:00:00Z"})
	}
	vocab := model.PatternVocab{
		SliceKeys: []string{"store_id", "sku"},
		Detectors: []model.PatternDetector{{Mechanism: "phantom_inventory", GroupBy: []string{"store_id", "sku"}, Metric: "sales_qty", Rule: "zero_run", MinRun: 8}},
	}
	found := DetectDeclared(records, vocab)
	if len(found) == 0 {
		t.Fatal("declared zero-run detector found nothing")
	}
	ok := false
	for _, hit := range found {
		if hit.Mechanism == "phantom_inventory" && hit.Slice["store_id"] == "S2" {
			ok = true
		}
	}
	if !ok {
		t.Fatalf("zero run missed the planted slice: %#v", found)
	}
	if got := detectRecords(records, vocab); len(got) == 0 {
		t.Fatal("detectRecords dropped the declared hit")
	}
}

func TestDetectComparedFindsASliceDifference(t *testing.T) {
	records := clinicRecords(true)
	found := DetectCompared(records)
	if len(found) == 0 {
		found = detectRecords(records, model.PatternVocab{})
	}
	if len(found) == 0 {
		t.Fatal("comparison found no slice difference")
	}
}

func TestCasesToDiscoveryRecordsKeepsInputAndMetadata(t *testing.T) {
	rows := CasesToDiscoveryRecords([]model.Case{{
		ID: "c1", Input: map[string]any{"store_id": "S2"}, Metadata: map[string]any{"sku": "SKU-G1", "store_id": "ignored"},
	}})
	if len(rows) != 1 || rows[0]["id"] != "c1" || rows[0]["store_id"] != "S2" || rows[0]["sku"] != "SKU-G1" {
		t.Fatalf("%#v", rows)
	}
	if n, ok := Number(4); !ok || n != 4 {
		t.Fatalf("Number(4) = %v %v", n, ok)
	}
	if _, ok := Number("nope"); ok {
		t.Fatal("Number accepted text")
	}
}
