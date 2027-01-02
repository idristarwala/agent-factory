package source

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInferCatalogTypesTimestampAndEntityKeys(t *testing.T) {
	records := []map[string]any{
		{"id": "s1", "table": "sales", "store_id": "S1", "sku_id": "K1", "qty": 9.0, "sold_on": "2026-03-02", "promo": true},
		{"id": "s2", "table": "sales", "store_id": "S1", "sku_id": "K1", "qty": 10.0, "sold_on": "2026-03-11", "promo": false},
		{"id": "p1", "table": "promotions", "store_id": "S1", "sku_id": "K1", "start_on": "2026-03-01", "end_on": "2026-03-07"},
	}
	catalog, err := InferCatalog(records, nil)
	if err != nil {
		t.Fatal(err)
	}
	sales, ok := catalog.SchemaByName("sales")
	if !ok {
		t.Fatalf("missing sales: %#v", catalog)
	}
	if !sales.TimestampKnown || sales.TimestampColumn != "sold_on" {
		t.Fatalf("sales timestamp = %#v", sales)
	}
	if !sales.EntityKeysKnown || !containsAll(sales.EntityKeys, "id", "store_id", "sku_id") {
		t.Fatalf("sales entity keys = %#v", sales.EntityKeys)
	}
	qty := columnType(sales, "qty")
	if qty != TypeInteger && qty != TypeReal {
		t.Fatalf("qty type = %s", qty)
	}
	if columnType(sales, "sold_on") != TypeDate {
		t.Fatalf("sold_on type = %s", columnType(sales, "sold_on"))
	}
	if columnType(sales, "promo") != TypeBoolean {
		t.Fatalf("promo type = %s", columnType(sales, "promo"))
	}
}

func TestInferCatalogReportsMissingTimestampAndKeys(t *testing.T) {
	schema := InferTable("notes", []map[string]any{{"note": "hello"}, {"note": "world"}}, nil)
	if schema.TimestampKnown || schema.TimestampWarning == "" {
		t.Fatalf("expected missing timestamp report: %#v", schema)
	}
	if schema.EntityKeysKnown || schema.EntityKeysWarning == "" {
		t.Fatalf("expected missing entity key report: %#v", schema)
	}
}

func TestInferColumnFallsBackToTextWithWarning(t *testing.T) {
	schema := InferTable("sales", []map[string]any{
		{"id": "1", "qty": 4},
		{"id": "2", "qty": "many"},
	}, nil)
	if columnType(schema, "qty") != TypeText {
		t.Fatalf("mixed qty should be TEXT: %#v", schema)
	}
	if len(schema.Warnings) == 0 || !strings.Contains(strings.Join(schema.Warnings, " "), "qty") {
		t.Fatalf("missing TEXT fallback warning: %#v", schema.Warnings)
	}
}

func TestCatalogNumericAndDateComparisonsAreTyped(t *testing.T) {
	records := []map[string]any{
		{"id": "a", "table": "sales", "qty": 9, "sold_on": "2026-03-02"},
		{"id": "b", "table": "sales", "qty": 10, "sold_on": "2026-03-11"},
	}
	catalog, err := LoadCatalog(records, CatalogSchema{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer catalog.Close()
	page, err := catalog.Query(context.Background(), `SELECT id FROM sales WHERE qty > 9`, CatalogQueryOptions(20))
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Rows) != 1 || fmt.Sprint(page.Rows[0]["id"]) != "b" {
		t.Fatalf("numeric comparison was lexical: %#v", page.Rows)
	}
	page, err = catalog.Query(context.Background(), `SELECT id FROM sales WHERE sold_on >= '2026-03-10'`, CatalogQueryOptions(20))
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Rows) != 1 || fmt.Sprint(page.Rows[0]["id"]) != "b" {
		t.Fatalf("date range failed: %#v", page.Rows)
	}
}

func TestCatalogJoinAndAggregateNamedTables(t *testing.T) {
	records := []map[string]any{
		{"id": "s1", "table": "sales", "store_id": "S1", "sku_id": "K1", "qty": 3, "sold_on": "2026-03-03"},
		{"id": "s2", "table": "sales", "store_id": "S1", "sku_id": "K1", "qty": 4, "sold_on": "2026-03-04"},
		{"id": "s3", "table": "sales", "store_id": "S2", "sku_id": "K9", "qty": 1, "sold_on": "2026-03-04"},
		{"id": "p1", "table": "promotions", "store_id": "S1", "sku_id": "K1", "start_on": "2026-03-01", "end_on": "2026-03-07"},
		{"id": "i1", "table": "inventory", "store_id": "S1", "sku_id": "K1", "on_hand": 2, "counted_on": "2026-03-04"},
	}
	catalog, err := LoadCatalog(records, CatalogSchema{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer catalog.Close()
	query := `
SELECT sales.store_id, SUM(sales.qty) AS qty, MAX(inventory.on_hand) AS on_hand
FROM sales
JOIN promotions ON sales.store_id = promotions.store_id AND sales.sku_id = promotions.sku_id
  AND sales.sold_on >= promotions.start_on AND sales.sold_on <= promotions.end_on
JOIN inventory ON inventory.store_id = sales.store_id AND inventory.sku_id = sales.sku_id
GROUP BY sales.store_id`
	page, err := catalog.Query(context.Background(), query, CatalogQueryOptions(20))
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Rows) != 1 {
		t.Fatalf("join rows = %#v", page.Rows)
	}
	if fmt.Sprint(page.Rows[0]["store_id"]) != "S1" {
		t.Fatalf("join store = %#v", page.Rows[0])
	}
}

func TestCatalogQueriesMoreThanTwentyThousandRows(t *testing.T) {
	records := make([]map[string]any, 0, 20050)
	for i := 0; i < 20050; i++ {
		records = append(records, map[string]any{"id": fmt.Sprintf("r%d", i), "table": "sales", "qty": i})
	}
	catalog, err := LoadCatalog(records, CatalogSchema{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer catalog.Close()
	page, err := catalog.Query(context.Background(), `SELECT COUNT(*) AS n FROM sales`, CatalogQueryOptions(0))
	if err != nil {
		t.Fatal(err)
	}
	if page.Meta.Truncated || !page.Meta.Complete {
		t.Fatalf("count truncated: %#v", page.Meta)
	}
	if fmt.Sprint(page.Rows[0]["n"]) != "20050" {
		t.Fatalf("count = %#v", page.Rows)
	}
}

func TestCatalogQueryStaysReadOnlyAndHonorsLimits(t *testing.T) {
	records := []map[string]any{{"id": "1", "qty": 1}, {"id": "2", "qty": 2}, {"id": "3", "qty": 3}}
	catalog, err := LoadCatalog(records, CatalogSchema{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer catalog.Close()
	if _, err := catalog.Query(context.Background(), `DELETE FROM records`, CatalogQueryOptions(20)); err == nil {
		t.Fatal("mutating SQL should be refused")
	}
	page, err := catalog.Query(context.Background(), `SELECT id FROM records ORDER BY id`, CatalogQueryOptions(2))
	if err != nil {
		t.Fatal(err)
	}
	if !page.Meta.Truncated || page.Meta.Complete || page.Meta.Warning == "" || page.Meta.RowCount != 2 {
		t.Fatalf("limit was silent: %#v", page.Meta)
	}
}

func TestInferKeepsTrailingZeroPricesNumeric(t *testing.T) {
	schema := InferTable("sales", []map[string]any{
		{"id": "1", "price": "9.50"},
		{"id": "2", "price": "10.00"},
		{"id": "3", "price": "100.25"},
	}, nil)
	if columnType(schema, "price") != TypeReal {
		t.Fatalf("price type = %s", columnType(schema, "price"))
	}
	catalog, err := LoadCatalog([]map[string]any{
		{"id": "1", "price": "9.50"},
		{"id": "2", "price": "10.00"},
		{"id": "3", "price": "100.25"},
	}, CatalogSchema{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer catalog.Close()
	page, err := catalog.Query(context.Background(), `SELECT MAX(price) AS price FROM records`, CatalogQueryOptions(5))
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(page.Rows[0]["price"]) != "100.25" {
		t.Fatalf("MAX(price) = %#v", page.Rows)
	}
}

func TestInferKeepsCodesAndOriginalTimesAsText(t *testing.T) {
	schema := InferTable("sales", []map[string]any{
		{"id": "1", "code": "007", "sci": "1e3", "wide": "12345678901234567890", "flag": "true", "seen": "2024-01-02 10:00:00"},
		{"id": "2", "code": "008", "sci": "1e3", "wide": "12345678901234567891", "flag": "true", "seen": "2024-01-02 10:00:00"},
	}, nil)
	for _, name := range []string{"code", "sci", "wide", "flag", "seen"} {
		if columnType(schema, name) != TypeText && !(name == "seen" && (columnType(schema, name) == TypeTimestamp || columnType(schema, name) == TypeText)) {
			t.Fatalf("%s type = %s", name, columnType(schema, name))
		}
	}
	catalog, err := LoadCatalog([]map[string]any{
		{"id": "1", "code": "007", "flag": "true", "seen": "2024-01-02 10:00:00"},
	}, CatalogSchema{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer catalog.Close()
	page, err := catalog.Query(context.Background(), `SELECT code, flag, seen FROM records`, CatalogQueryOptions(5))
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(page.Rows[0]["code"]) != "007" || fmt.Sprint(page.Rows[0]["flag"]) != "true" || fmt.Sprint(page.Rows[0]["seen"]) != "2024-01-02 10:00:00" {
		t.Fatalf("values changed: %#v", page.Rows[0])
	}
}

func TestCatalogCannotReadOrChangeAnotherDatabase(t *testing.T) {
	dir := t.TempDir()
	other := filepath.Join(dir, "other.db")
	db, err := sql.Open("sqlite", other)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE secrets (id INTEGER, note TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO secrets(id, note) VALUES (1, 'keep')`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	catalog, err := LoadCatalog([]map[string]any{{"id": "1", "qty": 1}}, CatalogSchema{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer catalog.Close()
	if _, err := catalog.Query(context.Background(), `ATTACH DATABASE '`+other+`' AS other`, CatalogQueryOptions(5)); err == nil {
		t.Fatal("attach should be refused")
	}
	if _, err := catalog.Query(context.Background(), `SELECT note FROM other.secrets`, CatalogQueryOptions(5)); err == nil {
		t.Fatal("attached table should not be readable")
	}
	check, err := sql.Open("sqlite", other)
	if err != nil {
		t.Fatal(err)
	}
	defer check.Close()
	var note string
	if err := check.QueryRow(`SELECT note FROM secrets WHERE id = 1`).Scan(&note); err != nil {
		t.Fatal(err)
	}
	if note != "keep" {
		t.Fatalf("other database changed: %s", note)
	}
}

func TestLoadTableFilesJSONLAndCSV(t *testing.T) {
	dir := t.TempDir()
	sales := filepath.Join(dir, "sales.csv")
	if err := os.WriteFile(sales, []byte("id,store_id,qty,sold_on\ns1,S1,9,2026-03-02\ns2,S1,10,2026-03-11\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	promos := filepath.Join(dir, "promotions.jsonl")
	if err := os.WriteFile(promos, []byte("{\"id\":\"p1\",\"store_id\":\"S1\",\"start_on\":\"2026-03-01\"}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rows, err := LoadTableFiles([]string{sales, promos})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 {
		t.Fatalf("rows = %#v", rows)
	}
	if tableNameOf(rows[0]) != "sales" || tableNameOf(rows[2]) != "promotions" {
		t.Fatalf("table names = %#v", rows)
	}
	if _, _, err := LoadTableFile(filepath.Join(dir, "x.parquet")); err == nil {
		t.Fatal("parquet should be refused")
	}
}

func columnType(schema TableSchema, name string) string {
	for _, col := range schema.Columns {
		if strings.EqualFold(col.Name, name) {
			return col.Type
		}
	}
	return ""
}

func containsAll(have []string, want ...string) bool {
	set := map[string]bool{}
	for _, item := range have {
		set[strings.ToLower(item)] = true
	}
	for _, item := range want {
		if !set[strings.ToLower(item)] {
			return false
		}
	}
	return true
}
