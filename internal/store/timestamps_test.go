package store_test

import (
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/store"
)

func TestMigrationV8NormalizesTimestamps(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.Put("case", "case-ts-"+dsn[len(dsn)-4:], map[string]any{
			"id": "case-ts", "created_at": "2026-01-01T00:00:00Z", "updated_at": "2026-01-01T00:00:00.5Z",
		}); err != nil {
			t.Fatal(err)
		}
		query := `UPDATE records SET body = ? WHERE kind = ? AND id = ?`
		if strings.HasPrefix(dsn, "postgres") {
			query = `UPDATE records SET body = $1 WHERE kind = $2 AND id = $3`
		}
		if _, err := st.DB().Exec(query,
			`{"id":"case-ts","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00.5Z"}`,
			"case", "case-ts-"+dsn[len(dsn)-4:]); err != nil {
			t.Fatal(err)
		}
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		st, err = store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.DB().Exec(`DELETE FROM schema_migrations WHERE version = 13`); err != nil {
			t.Fatal(err)
		}
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		st, err = store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		got, err := st.Get("case", "case-ts-"+dsn[len(dsn)-4:])
		if err != nil || got == nil {
			t.Fatalf("%s get %#v %v", dsn, got, err)
		}
		if got["created_at"] != "2026-01-01T00:00:00.000000000Z" {
			t.Fatalf("%s created_at=%v", dsn, got["created_at"])
		}
		if got["updated_at"] != "2026-01-01T00:00:00.500000000Z" {
			t.Fatalf("%s updated_at=%v", dsn, got["updated_at"])
		}
		if clock.Compare(got["created_at"].(string), got["updated_at"].(string)) >= 0 {
			t.Fatalf("%s parsed order failed", dsn)
		}
		_ = st.Close()
	}
}
