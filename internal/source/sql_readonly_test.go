package source

import (
	"context"
	"database/sql"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite"
)

func TestReadOnlySQLIgnoresMarkersInsideLiterals(t *testing.T) {
	allowed := []string{
		`SELECT '-- drop table students' AS note FROM records`,
		`SELECT '/* delete from t */' AS note FROM records`,
		`SELECT 'a;b' AS note FROM records`,
		`SELECT "delete" FROM records`,
		`SELECT 'it''s; drop' AS note FROM records`,
		"SELECT `replace` FROM records",
		`SELECT [note';drop] FROM records`,
	}
	for _, query := range allowed {
		if err := ReadOnlySQL(query); err != nil {
			t.Fatalf("literal confused the checker: %v (%s)", err, query)
		}
	}
	pg := []string{
		"SELECT $$insert into t values (1)$$ AS note FROM records",
		"SELECT $tag$ update t set x = 1 $tag$ AS note FROM records",
		`SELECT E'it\'s; drop' AS note FROM records`,
	}
	for _, query := range pg {
		if err := ReadOnlySQLPostgres(query); err != nil {
			t.Fatalf("postgres literal confused the checker: %v (%s)", err, query)
		}
	}
}

func TestReadOnlySQLStillRefusesRealWritesAndComments(t *testing.T) {
	refused := []string{
		`DELETE FROM records`,
		`SELECT 1; DROP TABLE records`,
		`SELECT 1 -- keep
; DELETE FROM records`,
		`SELECT 1 /* hidden */; DELETE FROM records`,
		`INSERT INTO records(id) VALUES (1)`,
		`SELECT * FROM records INTO backup`,
		`SELECT 'abc FROM records`,
		`SELECT [abc FROM records`,
	}
	for _, query := range refused {
		if err := ReadOnlySQL(query); err == nil {
			t.Fatalf("expected refusal: %s", query)
		}
	}
}

func TestStripSQLCommentsLeavesLiteralMarkers(t *testing.T) {
	query := `SELECT '-- not a comment', '/* still text */' FROM records -- real comment`
	got := stripSQLComments(query)
	if got != `SELECT '-- not a comment', '/* still text */' FROM records ` {
		t.Fatalf("stripped = %q", got)
	}
	query = `SELECT 1 /* drop table x */ FROM records`
	got = stripSQLComments(query)
	if got != `SELECT 1   FROM records` {
		t.Fatalf("block comment strip = %q", got)
	}
}

func TestPostgresDialectUsesDollarQuotes(t *testing.T) {
	db, err := sql.Open("pgx", "postgres://127.0.0.1:1/none")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	query := "SELECT $$delete from secrets$$ AS note"
	if err := readOnlySQLForDB(db, query, ""); err != nil {
		t.Fatalf("pgx connection used SQLite rules: %v", err)
	}
	if err := readOnlySQLForDB(db, query, "postgres"); err != nil {
		t.Fatalf("explicit postgres dialect refused a dollar quote: %v", err)
	}
	sqlite, err := sql.Open("sqlite", "file:dialect-check?mode=memory")
	if err != nil {
		t.Fatal(err)
	}
	defer sqlite.Close()
	if err := readOnlySQLForDB(sqlite, query, ""); err == nil {
		t.Fatal("sqlite should see delete outside a dollar quote")
	}
}

func TestQuerySQLDirectHonorsCancelAndRowGuard(t *testing.T) {
	db := openSQLBackend(t, sqliteDSN(t))
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE guard (id INTEGER)`); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 5; i++ {
		if _, err := db.Exec(`INSERT INTO guard(id) VALUES (?)`, i); err != nil {
			t.Fatal(err)
		}
	}
	page, err := QuerySQLDirect(context.Background(), db, `SELECT id FROM guard ORDER BY id`, nil, SQLReadOptions{MaxRows: 3, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if !page.Meta.Truncated || page.Meta.Complete || page.Meta.RowCount != 3 || page.Meta.Warning == "" {
		t.Fatalf("row guard was silent: %#v", page.Meta)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := QuerySQLDirect(ctx, db, `SELECT id FROM guard`, nil, SQLReadOptions{Timeout: time.Second}); err == nil {
		t.Fatal("cancelled query should fail")
	}
}
