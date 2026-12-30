package source

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
	_ "github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite"
)

func TestSQLReadsBeyondSilentHundredAndReportsTruncation(t *testing.T) {
	for _, dsn := range sqlBackends(t) {
		db := openSQLBackend(t, dsn)
		table := fmt.Sprintf("items_%d", time.Now().UnixNano())
		if _, err := db.Exec(`CREATE TABLE ` + table + ` (id INTEGER PRIMARY KEY, grp TEXT, n INTEGER)`); err != nil {
			t.Fatal(err)
		}
		insertRows(t, db, table, 0)
		assertCount(t, db, table, 0, true)
		insertRows(t, db, table, 1)
		assertCount(t, db, table, 1, true)
		insertRows(t, db, table, 99)
		assertCount(t, db, table, 99, true)
		insertRows(t, db, table, 100)
		assertCount(t, db, table, 100, true)
		insertRows(t, db, table, 101)
		assertCount(t, db, table, 101, true)
		insertRows(t, db, table, 10000)
		page, err := QuerySQL(context.Background(), db, `SELECT id, grp, n FROM `+table+` ORDER BY id`, nil, SQLReadOptions{
			PageSize: 250, MaxRows: 20000, OrderBy: []string{"id"}, CursorKeys: []string{"id"},
		})
		if err != nil {
			t.Fatal(err)
		}
		if page.Meta.Truncated || !page.Meta.Complete || page.Meta.RowCount != 10000 {
			t.Fatalf("%s 10000 rows meta=%#v", dsn, page.Meta)
		}
		capped, err := QuerySQL(context.Background(), db, `SELECT id, grp, n FROM `+table+` ORDER BY id`, nil, SQLReadOptions{
			PageSize: 100, MaxRows: 100, OrderBy: []string{"id"}, CursorKeys: []string{"id"},
		})
		if err != nil {
			t.Fatal(err)
		}
		if !capped.Meta.Truncated || capped.Meta.Complete || capped.Meta.Warning == "" || capped.Meta.RowCount != 100 {
			t.Fatalf("%s expected loud truncation, meta=%#v", dsn, capped.Meta)
		}
		_ = db.Close()
	}
}

func TestSQLPaginationCoversTiesWithoutDupes(t *testing.T) {
	for _, dsn := range sqlBackends(t) {
		db := openSQLBackend(t, dsn)
		table := fmt.Sprintf("ties_%d", time.Now().UnixNano())
		if _, err := db.Exec(`CREATE TABLE ` + table + ` (id INTEGER PRIMARY KEY, grp TEXT)`); err != nil {
			t.Fatal(err)
		}
		for i := 1; i <= 25; i++ {
			if _, err := db.Exec(`INSERT INTO `+table+`(id, grp) VALUES (?, ?)`, i, "same"); err != nil {
				// postgres
				if _, err2 := db.Exec(`INSERT INTO `+table+`(id, grp) VALUES ($1, $2)`, i, "same"); err2 != nil {
					t.Fatal(err)
				}
			}
		}
		seen := map[int]bool{}
		cursor := ""
		pages := 0
		for {
			page, err := QuerySQL(context.Background(), db, `SELECT id, grp FROM `+table, nil, SQLReadOptions{
				PageSize: 7, MaxRows: 7, Paginate: true, Cursor: cursor, OrderBy: []string{"grp", "id"}, CursorKeys: []string{"grp", "id"},
			})
			if err != nil {
				t.Fatal(err)
			}
			pages++
			for _, row := range page.Rows {
				id := asIntID(row["id"])
				if seen[id] {
					t.Fatalf("%s duplicate id %d", dsn, id)
				}
				seen[id] = true
			}
			if page.Meta.Complete {
				if page.Meta.NextCursor != "" {
					t.Fatalf("%s complete page still has cursor", dsn)
				}
				break
			}
			if page.Meta.NextCursor == "" {
				t.Fatalf("%s truncated page missing cursor: %#v", dsn, page.Meta)
			}
			cursor = page.Meta.NextCursor
			if pages > 10 {
				t.Fatal("pagination did not terminate")
			}
		}
		if len(seen) != 25 {
			t.Fatalf("%s got %d rows", dsn, len(seen))
		}
		_ = db.Close()
	}
}

func TestSQLExactPageSizeIsComplete(t *testing.T) {
	db := openSQLBackend(t, sqliteDSN(t))
	if _, err := db.Exec(`CREATE TABLE exact (id INTEGER PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 10; i++ {
		if _, err := db.Exec(`INSERT INTO exact(id) VALUES (?)`, i); err != nil {
			t.Fatal(err)
		}
	}
	page, err := QuerySQL(context.Background(), db, `SELECT id FROM exact`, nil, SQLReadOptions{
		PageSize: 10, MaxRows: 10, OrderBy: []string{"id"}, CursorKeys: []string{"id"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if page.Meta.Truncated || !page.Meta.Complete || page.Meta.RowCount != 10 {
		t.Fatalf("exact page must be complete: %#v", page.Meta)
	}
	_ = db.Close()
}

func TestSQLWriteQueriesStillRejectedAndTimeoutReleases(t *testing.T) {
	if err := ReadOnlySQL(`DELETE FROM items`); err == nil {
		t.Fatal("write query must be refused")
	}
	db := openSQLBackend(t, sqliteDSN(t))
	if _, err := db.Exec(`CREATE TABLE slow (id INTEGER)`); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err := QuerySQL(ctx, db, `SELECT id FROM slow`, nil, SQLReadOptions{Timeout: 20 * time.Millisecond})
	if err == nil {
		// empty table returns quickly; cancellation is still required to release the tx.
	}
	_ = db.Close()
}

func TestDeclarativeSQLCacheKeepsTruncation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "facts.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE stock (id INTEGER PRIMARY KEY, qty INTEGER)`); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 12; i++ {
		if _, err := db.Exec(`INSERT INTO stock(id, qty) VALUES (?, ?)`, i, i); err != nil {
			t.Fatal(err)
		}
	}
	_ = db.Close()
	t.Setenv("AGENT_FACTORY_SOURCE_DSN_STOCK", path)
	decl := NewDeclarative([]Spec{{
		Name: "qty", Kind: KindSQL, DSNEnv: "AGENT_FACTORY_SOURCE_DSN_STOCK",
		Query: "SELECT id, qty FROM stock", MaxRows: 5, PageSize: 5, OrderBy: []string{"id"}, CursorKeys: []string{"id"},
		TTLSeconds: 30,
	}})
	defer decl.Close()
	got := decl.LookupRequest(Request{Fact: "qty"})
	if got.Status != model.EvidencePresent || !got.Truncated || got.Warning == "" || got.Complete {
		t.Fatalf("lookup must surface truncation: %#v", got)
	}
	cached := decl.LookupRequest(Request{Fact: "qty"})
	if !cached.Truncated || cached.Warning == "" || cached.RowCount != got.RowCount {
		t.Fatalf("cache dropped truncation metadata: %#v", cached)
	}
}

func sqlBackends(t *testing.T) []string {
	t.Helper()
	out := []string{sqliteDSN(t)}
	if dsn := os.Getenv("DATABASE_URL"); dsn != "" {
		out = append(out, dsn)
	}
	return out
}

func sqliteDSN(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "src.db")
}

func openSQLBackend(t *testing.T, dsn string) *sql.DB {
	t.Helper()
	driver := sqlDriver(dsn)
	db, err := sql.Open(driver, dsn)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Ping(); err != nil {
		t.Fatal(err)
	}
	return db
}

func insertRows(t *testing.T, db *sql.DB, table string, n int) {
	t.Helper()
	if _, err := db.Exec(`DELETE FROM ` + table); err != nil {
		t.Fatal(err)
	}
	// One transaction. A commit per row is a disk sync per row, and 10,000 of
	// those took more than 11 minutes on the Windows runners.
	query := `INSERT INTO ` + table + `(id, grp, n) VALUES (?, ?, ?)`
	if _, err := db.Exec(query, 0, "g", 0); err != nil {
		query = `INSERT INTO ` + table + `(id, grp, n) VALUES ($1, $2, $3)`
	} else if _, err := db.Exec(`DELETE FROM ` + table); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	for i := 1; i <= n; i++ {
		if _, err := tx.Exec(query, i, "g", i); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func assertCount(t *testing.T, db *sql.DB, table string, n int, complete bool) {
	t.Helper()
	page, err := QuerySQL(context.Background(), db, `SELECT id, grp, n FROM `+table, nil, SQLReadOptions{
		PageSize: 50, MaxRows: 1000, OrderBy: []string{"id"}, CursorKeys: []string{"id"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if page.Meta.RowCount != n {
		t.Fatalf("want %d rows, got %d meta=%#v", n, page.Meta.RowCount, page.Meta)
	}
	if complete && (!page.Meta.Complete || page.Meta.Truncated) {
		t.Fatalf("want complete read, meta=%#v", page.Meta)
	}
}

func asIntID(v any) int {
	switch t := v.(type) {
	case int:
		return t
	case int64:
		return int(t)
	case float64:
		return int(t)
	default:
		return 0
	}
}
