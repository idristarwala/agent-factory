package store

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLegacyHotColumnBackfillReadsBodyTenant(t *testing.T) {
	dsns := []string{filepath.Join(t.TempDir(), "backfill.db")}
	if dsn := getenvDatabaseURL(); dsn != "" {
		dsns = append(dsns, dsn)
	}
	for _, dsn := range dsns {
		st, err := Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		id := "legacy-" + t.Name() + "-" + filepath.Base(dsn) + "-" + fmt.Sprintf("%d", time.Now().UnixNano())
		body := `{"id":"` + id + `","tenant_id":"tenant-legacy","domain_id":"dom-legacy"}`
		if _, err := st.DB().Exec(st.q(`INSERT INTO records(kind, id, body, tenant_id) VALUES (?, ?, ?, ?)`), "case", id, body, ""); err != nil {
			_ = st.Close()
			t.Fatal(err)
		}
		if err := st.backfillRecordHotColumns(); err != nil {
			_ = st.Close()
			t.Fatal(err)
		}
		var tenant, domain string
		if err := st.DB().QueryRow(st.q(`SELECT tenant_id, COALESCE(domain_id, '') FROM records WHERE kind = ? AND id = ? AND tenant_id = ?`), "case", id, "tenant-legacy").Scan(&tenant, &domain); err != nil {
			_ = st.Close()
			t.Fatalf("%s backfill did not keep body tenant: %v", dsn, err)
		}
		if tenant != "tenant-legacy" || domain != "dom-legacy" {
			_ = st.Close()
			t.Fatalf("%s backfill tenant=%s domain=%s", dsn, tenant, domain)
		}
		_ = st.Close()
	}
}

func getenvDatabaseURL() string {
	return os.Getenv("DATABASE_URL")
}
