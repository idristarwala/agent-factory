package discovery

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/source"
)

func TestDiscoverySQLRefusesEveryWrite(t *testing.T) {
	rows := []map[string]any{{"id": "1", "store": "s1", "qty": 2}, {"id": "2", "store": "s2", "qty": 5}}
	for name, query := range map[string]string{
		"semicolon":             "SELECT 1; DELETE FROM records",
		"semicolon, no spaces":  "SELECT 1;DELETE FROM records;",
		"newline":               "SELECT 1;\nDELETE\nFROM records",
		"tab":                   "WITH x AS (SELECT 1)\tDELETE\tFROM records",
		"newline after with":    "WITH x AS (SELECT 1)\nUPDATE\nrecords SET qty = 0",
		"comment":               "WITH x AS (SELECT 1)/**/INSERT/**/INTO records(id) SELECT 3",
		"line comment":          "WITH x AS (SELECT 1) -- harmless\nDELETE -- this\nFROM records",
		"comment before":        "/* SELECT */ DROP TABLE records",
		"attach":                "ATTACH'/tmp/other.db'AS other",
		"attach after a select": "SELECT 1;ATTACH\"/tmp/other.db\"AS other",
		"attach in a comment":   "SELECT 1;/**/ATTACH/**/'/tmp/other.db'/**/AS/**/other",
		"detach":                "SELECT 1;\tDETACH\tmain",
		"pragma":                "SELECT 1;\nPRAGMA\nquery_only=OFF",
		"pragma alone":          "PRAGMA query_only(0)",
		"create":                "SELECT 1;CREATE\nTABLE t(x)",
	} {
		if _, err := executeDiscoverySQL(query, rows, 100); err == nil {
			t.Errorf("%s was accepted: %q", name, query)
		}
	}
	for name, query := range map[string]string{
		"select":             "SELECT store, SUM(qty) AS n FROM records GROUP BY store",
		"with":               "WITH big AS (SELECT * FROM records WHERE qty > 1)\nSELECT\tstore FROM big",
		"trailing semicolon": "SELECT store FROM records;",
		"comment":            "-- count by store\nSELECT store /* not a delete */ FROM records",
		"word in a literal":  "SELECT store, '; drop table records' AS note FROM records",
		"word inside a name": "SELECT store AS updated_store FROM records",
	} {
		got, err := executeDiscoverySQL(query, rows, 100)
		if err != nil || len(got) != 2 {
			t.Errorf("%s: %d rows, %v", name, len(got), err)
		}
	}
}

// The check on the text is the first guard. The database is the second one.
func TestDiscoveryDatabaseItselfRefusesWrites(t *testing.T) {
	catalog, err := source.LoadCatalog([]map[string]any{{"id": "1", "qty": 2}}, source.CatalogSchema{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer catalog.Close()
	for _, query := range []string{
		"DELETE FROM records", "UPDATE records SET qty = 0", "DROP TABLE records", "CREATE TABLE t(x)",
		"ATTACH DATABASE ':memory:' AS other",
	} {
		if _, err := catalog.DB.Exec(query); err == nil {
			t.Errorf("the database ran %q", query)
		}
	}
}
