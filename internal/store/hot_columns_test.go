package store_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/store"
)

func TestSchemaV13HotColumnsBackupAndRetention(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		var version string
		if err := st.DB().QueryRow(`SELECT value FROM meta WHERE key = 'schema_version'`).Scan(&version); err != nil {
			t.Fatal(err)
		}
		if version != store.CurrentSchemaVersion {
			t.Fatalf("%s schema_version=%s", dsn, version)
		}
		id := "case-hot-" + t.Name()
		if err := st.Put("case", id, map[string]any{
			"id": id, "domain_id": "dom-hot", "condition": "waiting_for_person",
			"created_at": "2026-01-01T00:00:00.000000000Z",
		}); err != nil {
			t.Fatal(err)
		}
		var domainID, state, caseID string
		if err := st.DB().QueryRow(stQ(st, `SELECT domain_id, state, case_id FROM records WHERE kind = ? AND id = ?`), "case", id).Scan(&domainID, &state, &caseID); err != nil {
			t.Fatal(err)
		}
		if domainID != "dom-hot" || state != "waiting_for_person" || caseID != id {
			t.Fatalf("%s hot columns domain=%s state=%s case=%s", dsn, domainID, state, caseID)
		}
		found, err := st.Find("case", "domain_id", "dom-hot")
		if err != nil || len(found) == 0 {
			t.Fatalf("%s find hot %#v %v", dsn, found, err)
		}
		if err := st.AppendEvent("2020-01-01T00:00:00.000000000Z", "old", map[string]any{"n": 1}); err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		results, err := st.Retain(store.RetentionPolicy{EventsTTL: 24 * time.Hour, ArchiveDir: dir}, time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC))
		if err != nil {
			t.Fatal(err)
		}
		archived := 0
		for _, item := range results {
			if item.Kind == "events" {
				archived = item.Rows
			}
		}
		if archived < 1 {
			t.Fatalf("%s expected archived events, got %#v", dsn, results)
		}
		backup := filepath.Join(dir, "backup.db")
		if st.Dialect() == store.Postgres {
			backup = filepath.Join(dir, "backup.jsonl")
		}
		if err := st.Backup(backup); err != nil {
			t.Fatalf("%s backup: %v", dsn, err)
		}
		if _, err := os.Stat(backup); err != nil {
			t.Fatalf("%s backup missing: %v", dsn, err)
		}
		if err := st.MigrateDownV13(); err != nil {
			t.Fatalf("%s down: %v", dsn, err)
		}
		_ = st.Close()
		st, err = store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.DB().QueryRow(`SELECT value FROM meta WHERE key = 'schema_version'`).Scan(&version); err != nil {
			t.Fatal(err)
		}
		if version != store.CurrentSchemaVersion {
			t.Fatalf("%s schema_version=%s after reopen", dsn, version)
		}
		_ = st.Close()
	}
}

func TestPostgresMigratesTextBodyToJSONB(t *testing.T) {
	dsn := ""
	for _, item := range backends(t) {
		if len(item) >= 8 && (item[:8] == "postgres" || item[:8] == "Postgres") {
			dsn = item
		}
	}
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	st, err := store.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var dataType string
	if err := st.DB().QueryRow(`SELECT data_type FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = 'records' AND column_name = 'body'`).Scan(&dataType); err != nil {
		t.Fatal(err)
	}
	if dataType != "jsonb" {
		t.Fatalf("body type=%s", dataType)
	}
	if err := st.Put("case", "jsonb-migrate", map[string]any{"id": "jsonb-migrate", "domain_id": "dom"}); err != nil {
		t.Fatal(err)
	}
	for _, idx := range []string{"idx_records_kind_proposal", "idx_records_kind_case", "idx_records_kind_domain", "idx_records_kind_action", "idx_records_kind_state"} {
		if _, err := st.DB().Exec(`DROP INDEX IF EXISTS ` + idx); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.DB().Exec(`ALTER TABLE records ALTER COLUMN body TYPE TEXT USING body::text`); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	st, err = store.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.DB().QueryRow(`SELECT data_type FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = 'records' AND column_name = 'body'`).Scan(&dataType); err != nil {
		t.Fatal(err)
	}
	if dataType != "jsonb" {
		t.Fatalf("after migrate body type=%s", dataType)
	}
	got, err := st.Get("case", "jsonb-migrate")
	if err != nil || got["domain_id"] != "dom" {
		t.Fatalf("jsonb row %#v %v", got, err)
	}
}

func TestTenantIsolationOptional(t *testing.T) {
	t.Setenv("AGENT_FACTORY_TENANT_ID", "tenant-a")
	dsn := filepath.Join(t.TempDir(), "tenant.db")
	st, err := store.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Put("case", "c-a", map[string]any{"id": "c-a", "domain_id": "d"}); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	t.Setenv("AGENT_FACTORY_TENANT_ID", "tenant-b")
	st, err = store.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	got, err := st.Get("case", "c-a")
	if err != nil {
		t.Fatal(err)
	}
	if got != nil {
		t.Fatalf("tenant-b should not read tenant-a row: %#v", got)
	}
	_ = st.Close()
}

func stQ(st *store.Store, query string) string {
	if st.Dialect() == store.Postgres {
		n := 1
		out := make([]byte, 0, len(query)+8)
		for i := 0; i < len(query); i++ {
			if query[i] == '?' {
				out = append(out, '$')
				out = append(out, byte('0'+n))
				n++
				continue
			}
			out = append(out, query[i])
		}
		return string(out)
	}
	return query
}
