package source

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"
)

func TestSQLUnsafeKeysAreRefused(t *testing.T) {
	db := openSQLBackend(t, sqliteDSN(t))
	defer db.Close()
	for _, key := range []string{"id) OR (1=1", "id; DROP TABLE x", "id DESC, 1", "(SELECT 1)", "id -- x"} {
		for name, opt := range map[string]SQLReadOptions{
			"cursor_keys": {CursorKeys: []string{key}}, "order_by": {OrderBy: []string{key}},
		} {
			if _, err := QuerySQL(context.Background(), db, `SELECT 1 AS id`, nil, opt); err == nil {
				t.Errorf("%s %q was accepted", name, key)
			}
		}
		if _, err := ParseSpec(map[string]any{
			"name": "s", "kind": "sql", "query": "SELECT 1 AS id", "dsn_env": "AGENT_FACTORY_SOURCE_DSN_S", "cursor_keys": []any{key},
		}); err == nil {
			t.Errorf("spec with cursor key %q was accepted", key)
		}
	}
	if _, err := QuerySQL(context.Background(), db, `SELECT 1 AS id UNION SELECT 2`, nil, SQLReadOptions{PageSize: 1, CursorKeys: []string{"missing"}}); err == nil {
		t.Error("a cursor key outside the query was accepted")
	}
}

// TestSQLPagesMatchOneRead walks every page of several sort orders and compares
// the rows with a single unpaged read.
func TestSQLPagesMatchOneRead(t *testing.T) {
	for _, dsn := range sqlBackends(t) {
		db := openSQLBackend(t, dsn)
		table := fmt.Sprintf("keyset_%d", time.Now().UnixNano())
		if _, err := db.Exec(`CREATE TABLE ` + table + ` (id BIGINT PRIMARY KEY, created_at TIMESTAMP, grp TEXT, score DOUBLE PRECISION)`); err != nil {
			t.Fatal(err)
		}
		const base = int64(9007199254740992) // ids above 2^53 lose precision as floats
		for i := 0; i < 23; i++ {
			grp, created := fmt.Sprintf("'g%d'", i%3), fmt.Sprintf("'2026-01-%02d 08:30:00.25'", 1+i/2)
			if i%5 == 0 {
				grp = "NULL"
			}
			if i%7 == 0 {
				created = "NULL"
			}
			if _, err := db.Exec(fmt.Sprintf(`INSERT INTO %s VALUES (%d, %s, %s, %d.5)`, table, base+int64(i), created, grp, i%4)); err != nil {
				t.Fatal(err)
			}
		}
		query := `SELECT id, created_at, grp, score FROM ` + table
		for name, opt := range map[string]SQLReadOptions{
			"id":                     {CursorKeys: []string{"id"}},
			"id desc":                {CursorKeys: []string{"id DESC"}},
			"order_by only":          {OrderBy: []string{"created_at DESC", "id"}},
			"direction from order":   {OrderBy: []string{"created_at DESC", "id DESC"}, CursorKeys: []string{"created_at", "id"}},
			"time and null":          {CursorKeys: []string{"created_at", "id"}},
			"null text desc":         {CursorKeys: []string{"grp DESC", "id"}},
			"float":                  {CursorKeys: []string{"score DESC", "id DESC"}},
			"order differs from key": {OrderBy: []string{"grp"}, CursorKeys: []string{"id"}},
		} {
			t.Run(sqlDriver(dsn)+" "+name, func(t *testing.T) {
				whole, err := QuerySQL(context.Background(), db, query, nil, opt)
				if err != nil {
					t.Fatal(err)
				}
				want := rowIDs(whole.Rows)
				if len(want) != 23 {
					t.Fatalf("whole read returned %d rows", len(want))
				}
				auto := opt
				auto.PageSize = 4
				paged, err := QuerySQL(context.Background(), db, query, nil, auto)
				if err != nil {
					t.Fatal(err)
				}
				if got := rowIDs(paged.Rows); !slices.Equal(got, want) {
					t.Fatalf("auto paging got %v want %v", got, want)
				}
				if len(paged.Rows[0]) != 4 {
					t.Fatalf("helper columns leaked: %v", paged.Rows[0])
				}
				for _, maxBytes := range []int{0, 250} {
					step := opt
					step.PageSize, step.Paginate, step.MaxBytes = 4, true, maxBytes
					var got []int64
					for pages := 0; pages < 30; pages++ {
						page, err := QuerySQL(context.Background(), db, query, nil, step)
						if err != nil {
							t.Fatal(err)
						}
						got = append(got, rowIDs(page.Rows)...)
						if page.Meta.Complete {
							break
						}
						step.Cursor = page.Meta.NextCursor
					}
					if !slices.Equal(got, want) {
						t.Fatalf("max_bytes=%d cursor paging got %v want %v", maxBytes, got, want)
					}
				}
			})
		}
		if _, err := db.Exec(`DROP TABLE ` + table); err != nil {
			t.Fatal(err)
		}
		_ = db.Close()
	}
}

func TestPostgresPlaceholdersForEveryPage(t *testing.T) {
	order := sqlOrder{keys: []sqlKey{{column: "created_at", desc: true}, {column: "id"}}, keyset: true, postgres: true}
	cursor := encodeSQLCursor([]any{"2026-01-01", 7}, 5)
	for name, tc := range map[string]struct {
		query string
		args  []any
		want  string
	}{
		"no parameters": {`SELECT * FROM t`, nil,
			`SELECT * FROM (SELECT * FROM t) AS af_src WHERE (created_at < $1) OR (created_at = $2 AND (id > $3 OR id IS NULL)) ORDER BY created_at DESC, id LIMIT 6`},
		"numbered": {`SELECT * FROM t WHERE a = $1`, []any{"x"},
			`SELECT * FROM (SELECT * FROM t WHERE a = $1) AS af_src WHERE (created_at < $2) OR (created_at = $3 AND (id > $4 OR id IS NULL)) ORDER BY created_at DESC, id LIMIT 6`},
		"jsonb operator": {`SELECT * FROM t WHERE a ? key`, nil,
			`SELECT * FROM (SELECT * FROM t WHERE a ? key) AS af_src WHERE (created_at < $1) OR (created_at = $2 AND (id > $3 OR id IS NULL)) ORDER BY created_at DESC, id LIMIT 6`},
	} {
		got, args, err := wrapSQLPage(tc.query, tc.args, order, cursor, 6)
		if err != nil || got != tc.want || len(args) != len(tc.args)+3 {
			t.Errorf("%s: %v args=%v\n got %s\nwant %s", name, err, args, got, tc.want)
		}
	}
}

func rowIDs(rows []map[string]any) []int64 {
	out := make([]int64, 0, len(rows))
	for _, row := range rows {
		id, _ := row["id"].(int64)
		out = append(out, id)
	}
	return out
}
