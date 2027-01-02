package store_test

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

func TestUnboundClaimWorkTakesNamedTenantJob(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		suffix := filepath.Base(dsn) + "-" + t.Name() + "-" + fmt.Sprintf("%d", time.Now().UnixNano())
		named := st.For(store.WithTenant(context.Background(), "tenant-claim-"+suffix))
		empty := st.For(store.WithTenant(context.Background(), ""))
		item := model.WorkItem{ID: "work-named-" + suffix, CaseID: "case-named-" + suffix, Kind: "advance", Status: "ready", CreatedAt: "2026-01-01T00:00:00.000000000Z"}
		if err := named.Tx(func(tx *sql.Tx) error { return named.EnqueueWork(tx, item) }); err != nil {
			_ = st.Close()
			t.Fatal(err)
		}

		blocked, err := empty.ClaimWork("worker-empty", "fence-empty", item.CreatedAt, "2099-01-01T00:00:00.000000000Z")
		if err != nil {
			_ = st.Close()
			t.Fatal(err)
		}
		if blocked != nil && blocked.ID == item.ID {
			_ = st.Close()
			t.Fatalf("%s empty tenant claimed named work", dsn)
		}

		claimed, err := st.ClaimWork("worker-root", "fence-root", item.CreatedAt, "2099-01-01T00:00:00.000000000Z")
		if err != nil || claimed == nil || claimed.ID != item.ID {
			_ = st.Close()
			t.Fatalf("%s root claim %#v %v", dsn, claimed, err)
		}
		if claimed.TenantID != "tenant-claim-"+suffix {
			_ = st.Close()
			t.Fatalf("%s tenant %q", dsn, claimed.TenantID)
		}
		ok, err := named.CompleteWork(claimed.ID, "fence-root", map[string]any{"ok": true})
		_ = st.Close()
		if err != nil || !ok {
			t.Fatalf("%s complete in tenant scope ok=%v err=%v", dsn, ok, err)
		}
	}
}
