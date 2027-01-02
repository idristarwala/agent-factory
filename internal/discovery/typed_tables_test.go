package discovery

import (
	"context"
	"fmt"
	"math"
	"os"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/source"
)

func TestDiscoverySQLJoinsNamedRetailTables(t *testing.T) {
	records := []map[string]any{
		{"id": "s1", "table": "sales", "store_id": "S1", "sku_id": "K1", "qty": 3, "sold_on": "2026-03-03"},
		{"id": "s2", "table": "sales", "store_id": "S1", "sku_id": "K1", "qty": 5, "sold_on": "2026-03-04"},
		{"id": "s3", "table": "sales", "store_id": "S2", "sku_id": "K2", "qty": 1, "sold_on": "2026-03-04"},
		{"id": "p1", "table": "promotions", "store_id": "S1", "sku_id": "K1", "start_on": "2026-03-01", "end_on": "2026-03-07"},
		{"id": "i1", "table": "inventory", "store_id": "S1", "sku_id": "K1", "on_hand": 2, "counted_on": "2026-03-04"},
	}
	query := `
SELECT sales.store_id AS store_id, SUM(sales.qty) AS qty, MAX(inventory.on_hand) AS on_hand
FROM sales
JOIN promotions ON sales.store_id = promotions.store_id AND sales.sku_id = promotions.sku_id
JOIN inventory ON inventory.store_id = sales.store_id AND inventory.sku_id = sales.sku_id
GROUP BY sales.store_id`
	rows, err := executeDiscoverySQL(query, records, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || asString(rows[0]["store_id"]) != "S1" {
		t.Fatalf("join result = %#v", rows)
	}
}

func TestDiscoverySQLNumericAndDateFiltersAreTyped(t *testing.T) {
	records := []map[string]any{
		{"id": "a", "qty": 9, "sold_on": "2026-03-02"},
		{"id": "b", "qty": 10, "sold_on": "2026-03-11"},
	}
	rows, err := executeDiscoverySQL(`SELECT id FROM records WHERE qty > 9`, records, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || asString(rows[0]["id"]) != "b" {
		t.Fatalf("numeric filter = %#v", rows)
	}
	rows, err = executeDiscoverySQL(`SELECT id FROM records WHERE sold_on >= '2026-03-10'`, records, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || asString(rows[0]["id"]) != "b" {
		t.Fatalf("date filter = %#v", rows)
	}
}

func TestDiscoverySQLQueriesPastTwentyThousandRows(t *testing.T) {
	records := make([]map[string]any, 0, 20050)
	for i := 0; i < 20050; i++ {
		records = append(records, map[string]any{"id": fmt.Sprintf("r%d", i), "qty": i})
	}
	rows, err := executeDiscoverySQL(`SELECT COUNT(*) AS n FROM records`, records, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || asString(rows[0]["n"]) != "20050" {
		t.Fatalf("full count = %#v", rows)
	}
}

func TestDiscoverySQLUsesSourceReadOnlyCatalog(t *testing.T) {
	raw, err := os.ReadFile("agent.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if strings.Contains(text, `sql.Open("sqlite"`) || strings.Contains(text, "CREATE TABLE records") {
		t.Fatal("discovery still builds its own SQLite loader")
	}
	if !strings.Contains(text, "loadDiscoveryCatalog") || !strings.Contains(mustRead(t, "catalog_cache.go"), "source.LoadCatalog") {
		t.Fatal("discovery SQL does not load through internal/source")
	}
	if !strings.Contains(mustRead(t, "preflight.go"), "source.ReadOnlySQL") {
		t.Fatal("discovery SQL does not keep source.ReadOnlySQL")
	}
	if strings.Contains(text, "db.Query(") {
		t.Fatal("discovery still uses db.Query without a context")
	}
	if err := source.ReadOnlySQL(`DELETE FROM records`); err == nil {
		t.Fatal("source ReadOnlySQL should refuse DELETE")
	}
	if _, err := executeDiscoverySQL(`DELETE FROM records`, []map[string]any{{"id": "1"}}, 20); err == nil {
		t.Fatal("discovery should refuse mutating SQL")
	}
}

func TestDiscoverySchemaRecordsTimestampAndEntityKeys(t *testing.T) {
	schema, err := SQLSchemaFrom([]map[string]any{
		{"id": "1", "table": "sales", "store_id": "S1", "sku_id": "K1", "supplier_id": "P1", "ts": "2026-03-01T00:00:00Z", "qty": 2},
	})
	if err != nil {
		t.Fatal(err)
	}
	sales, ok := schema.Catalog.SchemaByName("sales")
	if !ok || !sales.TimestampKnown || sales.TimestampColumn != "ts" {
		t.Fatalf("timestamp metadata = %#v", schema.Catalog)
	}
	if !sales.EntityKeysKnown {
		t.Fatalf("entity keys missing: %#v", sales)
	}
	blank, err := SQLSchemaFrom([]map[string]any{{"note": "x"}})
	if err != nil {
		t.Fatal(err)
	}
	table, _ := blank.Catalog.SchemaByName("records")
	if table.TimestampKnown || table.TimestampWarning == "" || table.EntityKeysKnown || table.EntityKeysWarning == "" {
		t.Fatalf("missing metadata was not reported: %#v", table)
	}
}

func TestDiscoverySQLLoadsCatalogOncePerDataset(t *testing.T) {
	loop := &Loop{RetainCatalogs: true}
	records := []map[string]any{{"id": "1", "qty": 2}, {"id": "2", "qty": 3}}
	before := source.CatalogLoads()
	if _, err := executeDiscoverySQLOnLoop(context.Background(), loop, `SELECT COUNT(*) AS n FROM records`, records, 20, SQLSchema{}); err != nil {
		t.Fatal(err)
	}
	if _, err := executeDiscoverySQLOnLoop(context.Background(), loop, `SELECT qty FROM records WHERE id = '1'`, records, 20, SQLSchema{}); err != nil {
		t.Fatal(err)
	}
	if source.CatalogLoads() != before+1 {
		t.Fatalf("catalog loads = %d, want one load for two queries", source.CatalogLoads()-before)
	}
	loop.CloseCatalogs()
	if loop.CatalogCount() != 0 {
		t.Fatal("catalogs were not closed")
	}
}

func TestDiscoveryCatalogCacheSeparatesSchemas(t *testing.T) {
	loop := &Loop{RetainCatalogs: true}
	defer loop.CloseCatalogs()
	holdout := []map[string]any{
		{"id": "h1", "group": "a", "value": 1.0},
		{"id": "h2", "group": "b", "value": 2.0},
	}
	schemaA, err := SQLSchemaFrom([]map[string]any{{"id": "a", "group": "a", "value": 1.0}})
	if err != nil {
		t.Fatal(err)
	}
	schemaB, err := SQLSchemaFrom([]map[string]any{{"id": "b", "group": "b", "sql_group": "taken", "rush": 1, "value": 2.0}})
	if err != nil {
		t.Fatal(err)
	}
	if schemaA.Aliases["group"] != "sql_group" || schemaB.Aliases["group"] != "sql_group_2" {
		t.Fatalf("aliases A=%#v B=%#v", schemaA.Aliases, schemaB.Aliases)
	}
	if _, err := executeDiscoverySQLOnLoop(context.Background(), loop, `SELECT sql_group FROM records`, holdout, 20, schemaA); err != nil {
		t.Fatal(err)
	}
	rows, err := executeDiscoverySQLOnLoop(context.Background(), loop, `SELECT sql_group_2 AS g, COUNT(rush) AS n FROM records GROUP BY 1`, holdout, 20, schemaB)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) == 0 {
		t.Fatal("schema B query returned no rows")
	}
	if loop.CatalogCount() != 2 {
		t.Fatalf("catalogs = %d, want one per schema", loop.CatalogCount())
	}
}

func TestDiscoveryCatalogCacheDistinguishesNaNRows(t *testing.T) {
	loop := &Loop{RetainCatalogs: true}
	defer loop.CloseCatalogs()
	first := []map[string]any{{"id": "1", "q": 1.0, "bad": math.NaN()}}
	second := []map[string]any{{"id": "1", "q": 5.0, "bad": math.NaN()}}
	rows, err := executeDiscoverySQLOnLoop(context.Background(), loop, `SELECT SUM(q) AS n FROM records`, first, 20, SQLSchema{})
	if err != nil {
		t.Fatal(err)
	}
	if asString(rows[0]["n"]) != "1" {
		t.Fatalf("first sum = %#v", rows)
	}
	rows, err = executeDiscoverySQLOnLoop(context.Background(), loop, `SELECT SUM(q) AS n FROM records`, second, 20, SQLSchema{})
	if err != nil {
		t.Fatal(err)
	}
	if asString(rows[0]["n"]) != "5" {
		t.Fatalf("NaN rows reused the first catalog: %#v", rows)
	}
}

func TestDiscoveryCatalogCacheDoesNotMixEqualIDs(t *testing.T) {
	loop := &Loop{RetainCatalogs: true}
	defer loop.CloseCatalogs()
	first := []map[string]any{{"id": "1", "qty": 1}, {"id": "2", "qty": 2}}
	second := []map[string]any{{"id": "1", "qty": 100}, {"id": "2", "qty": 200}}
	rows, err := executeDiscoverySQLOnLoop(context.Background(), loop, `SELECT SUM(qty) AS n FROM records`, first, 20, SQLSchema{})
	if err != nil {
		t.Fatal(err)
	}
	if asString(rows[0]["n"]) != "3" {
		t.Fatalf("first sum = %#v", rows)
	}
	rows, err = executeDiscoverySQLOnLoop(context.Background(), loop, `SELECT SUM(qty) AS n FROM records`, second, 20, SQLSchema{})
	if err != nil {
		t.Fatal(err)
	}
	if asString(rows[0]["n"]) != "300" {
		t.Fatalf("second dataset reused the first catalog: %#v", rows)
	}
}

func TestDiscoveryCatalogCloseDoesNotAffectAnotherLoop(t *testing.T) {
	left := &Loop{RetainCatalogs: true}
	right := &Loop{RetainCatalogs: true}
	defer right.CloseCatalogs()
	records := []map[string]any{{"id": "1", "qty": 4}}
	if _, err := executeDiscoverySQLOnLoop(context.Background(), left, `SELECT SUM(qty) AS n FROM records`, records, 20, SQLSchema{}); err != nil {
		t.Fatal(err)
	}
	if _, err := executeDiscoverySQLOnLoop(context.Background(), right, `SELECT SUM(qty) AS n FROM records`, records, 20, SQLSchema{}); err != nil {
		t.Fatal(err)
	}
	left.CloseCatalogs()
	rows, err := executeDiscoverySQLOnLoop(context.Background(), right, `SELECT SUM(qty) AS n FROM records`, records, 20, SQLSchema{})
	if err != nil {
		t.Fatal(err)
	}
	if asString(rows[0]["n"]) != "4" {
		t.Fatalf("other loop catalog = %#v", rows)
	}
}

func TestDiscoveryPriceComparisonsStayNumeric(t *testing.T) {
	records := []map[string]any{
		{"id": "a", "price": "9.50"},
		{"id": "b", "price": "10.00"},
		{"id": "c", "price": "100.25"},
	}
	rows, err := executeDiscoverySQL(`SELECT MAX(price) AS price FROM records`, records, 20)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(rows[0]["price"]) != "100.25" {
		t.Fatalf("MAX(price) = %#v", rows)
	}
	if !SliceMatches(map[string]any{"price": 9.5}, records[0]) {
		t.Fatal("9.5 should match the row with 9.50")
	}
}

func TestDiscoveryFindingKeepsCodeAndTimeValues(t *testing.T) {
	records := []map[string]any{}
	for i := 0; i < 20; i++ {
		code := "007"
		if i >= 10 {
			code = "008"
		}
		records = append(records, map[string]any{"id": fmt.Sprintf("r%d", i), "code": code, "flag": "true", "seen": "2024-01-02 10:00:00", "qty": 1})
	}
	rows, err := executeDiscoverySQL(`SELECT code, flag, seen, COUNT(*) AS n FROM records GROUP BY code, flag, seen`, records, 20)
	if err != nil {
		t.Fatal(err)
	}
	matched := 0
	for _, row := range rows {
		slice := map[string]any{"code": row["code"], "flag": row["flag"], "seen": row["seen"]}
		for _, rec := range records {
			if SliceMatches(slice, rec) {
				matched++
			}
		}
	}
	if matched != len(records) {
		t.Fatalf("typed findings matched %d of %d rows: %#v", matched, len(records), rows)
	}
}

func TestStarlarkReceivesTypedNamedTables(t *testing.T) {
	records := []map[string]any{
		{"id": "s1", "table": "sales", "store_id": "S1", "qty": 4},
		{"id": "i1", "table": "inventory", "store_id": "S1", "on_hand": 1},
	}
	found, err := (&Loop{}).ExecuteDiscoveryPlan(context.Background(), DiscoveryQueryPlan{
		Kind: "starlark",
		Starlark: `
rows = tables["sales"]
result = [{"mechanism": "slice_difference", "slice": {"store_id": rows[0]["store_id"]}, "measure": "qty", "support": len(rows), "effect": float(rows[0]["qty"])}]
`,
		Measure:   "qty",
		SliceKeys: []string{"store_id"},
	}, model.Domain{}, Request{}, records)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) == 0 {
		t.Fatal("starlark tables produced no findings")
	}
}

func mustRead(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}
