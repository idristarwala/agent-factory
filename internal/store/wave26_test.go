package store_test

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

func TestOutcomeAuditChainAndTamper(t *testing.T) {
	dsns := []string{filepath.Join(t.TempDir(), "audit.db")}
	if dsn := getenvDatabaseURL(); dsn != "" {
		dsns = append(dsns, dsn)
	}
	for _, dsn := range dsns {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		st = st.For(store.WithTenant(context.Background(), "audit-chain-"+filepath.Base(t.TempDir())))
		first, err := st.AppendOutcomeAudit(model.OutcomeAuditEntry{
			ID: "aud-1", DomainID: "dom-a", Kind: "score", FindingType: "forecast", CreatedAt: "2026-01-01T00:00:00.000000000Z",
		})
		if err != nil {
			_ = st.Close()
			t.Fatal(err)
		}
		second, err := st.AppendOutcomeAudit(model.OutcomeAuditEntry{
			ID: "aud-2", DomainID: "dom-a", Kind: "trust", FindingType: "forecast", TrustFrom: "canary", TrustTo: "limited", CreatedAt: "2026-01-01T00:00:01.000000000Z",
		})
		if err != nil {
			_ = st.Close()
			t.Fatal(err)
		}
		if first.Seq != 1 || second.PrevHash != first.Hash || second.Hash == "" {
			_ = st.Close()
			t.Fatalf("%s chain %#v %#v", dsn, first, second)
		}
		if err := st.VerifyOutcomeAudit("dom-a"); err != nil {
			_ = st.Close()
			t.Fatalf("%s verify: %v", dsn, err)
		}
		if err := st.TamperOutcomeAuditForTest(2, "00"); err != nil {
			_ = st.Close()
			t.Fatal(err)
		}
		if err := st.VerifyOutcomeAudit("dom-a"); err == nil {
			_ = st.Close()
			t.Fatalf("%s tamper was not detected", dsn)
		}
		_ = st.Close()
	}
}

func TestOutcomeAuditConcurrentAppends(t *testing.T) {
	dsns := []string{filepath.Join(t.TempDir(), "audit-concurrent.db")}
	if dsn := getenvDatabaseURL(); dsn != "" {
		dsns = append(dsns, dsn)
	}
	for _, dsn := range dsns {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		st = st.For(store.WithTenant(context.Background(), "audit-concurrent-"+filepath.Base(t.TempDir())))
		const n = 8
		domainID := "dom-concurrent-" + filepath.Base(t.TempDir())
		var wg sync.WaitGroup
		errs := make(chan error, n)
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				_, err := st.AppendOutcomeAudit(model.OutcomeAuditEntry{
					ID: domainID + "-aud-" + string(rune('a'+i)), DomainID: domainID, Kind: "score", CreatedAt: "2026-01-01T00:00:00.000000000Z",
				})
				errs <- err
			}(i)
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				_ = st.Close()
				t.Fatalf("%s concurrent append: %v", dsn, err)
			}
		}
		rows, err := st.ListOutcomeAudit(domainID)
		if err != nil {
			_ = st.Close()
			t.Fatal(err)
		}
		if len(rows) != n {
			_ = st.Close()
			t.Fatalf("%s kept %d concurrent audit rows, want %d", dsn, len(rows), n)
		}
		if err := st.VerifyOutcomeAudit(domainID); err != nil {
			_ = st.Close()
			t.Fatalf("%s verify: %v", dsn, err)
		}
		_ = st.Close()
	}
}

func getenvDatabaseURL() string {
	return os.Getenv("DATABASE_URL")
}
