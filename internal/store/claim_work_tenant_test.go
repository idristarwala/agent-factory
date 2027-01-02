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

func TestClaimWorkHonorsProcessTenantEnv(t *testing.T) {
	for _, dsn := range backends(t) {
		suffix := filepath.Base(dsn) + "-" + t.Name() + "-" + fmt.Sprintf("%d", time.Now().UnixNano())
		tenant := "acme-" + suffix
		other := "beta-" + suffix
		t.Setenv("AGENT_FACTORY_TENANT_ID", tenant)
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		mine := st.For(store.WithTenant(context.Background(), tenant))
		theirs := st.For(store.WithTenant(context.Background(), other))
		own := model.WorkItem{ID: "work-own-" + suffix, CaseID: "case-own-" + suffix, Kind: "advance", Status: "ready", CreatedAt: "2026-01-01T00:00:00.000000000Z"}
		foreign := model.WorkItem{ID: "work-foreign-" + suffix, CaseID: "case-foreign-" + suffix, Kind: "advance", Status: "ready", CreatedAt: "2026-01-01T00:00:00.000000000Z"}
		if err := mine.Tx(func(tx *sql.Tx) error { return mine.EnqueueWork(tx, own) }); err != nil {
			_ = st.Close()
			t.Fatal(err)
		}
		if err := theirs.Tx(func(tx *sql.Tx) error { return theirs.EnqueueWork(tx, foreign) }); err != nil {
			_ = st.Close()
			t.Fatal(err)
		}
		claimed, err := st.ClaimWork("worker-env", "fence-env", own.CreatedAt, "2099-01-01T00:00:00.000000000Z")
		if err != nil {
			_ = st.Close()
			t.Fatal(err)
		}
		if claimed == nil || claimed.ID != own.ID {
			_ = st.Close()
			t.Fatalf("%s process tenant claimed %#v", dsn, claimed)
		}
		if claimed.TenantID != tenant {
			_ = st.Close()
			t.Fatalf("%s claimed tenant %q", dsn, claimed.TenantID)
		}
		again, err := st.ClaimWork("worker-env-2", "fence-env-2", own.CreatedAt, "2099-01-01T00:00:00.000000000Z")
		if err != nil {
			_ = st.Close()
			t.Fatal(err)
		}
		if again != nil && again.ID == foreign.ID {
			_ = st.Close()
			t.Fatalf("%s process tenant claimed another tenant's job", dsn)
		}
		if _, err := mine.CompleteWork(own.ID, "fence-env", map[string]any{"ok": true}); err != nil {
			_ = st.Close()
			t.Fatal(err)
		}
		foreignClaim, err := theirs.ClaimWork("worker-foreign", "fence-foreign", foreign.CreatedAt, "2099-01-01T00:00:00.000000000Z")
		if err != nil || foreignClaim == nil || foreignClaim.ID != foreign.ID {
			_ = st.Close()
			t.Fatalf("%s cleanup claim %#v %v", dsn, foreignClaim, err)
		}
		if _, err := theirs.CompleteWork(foreign.ID, "fence-foreign", map[string]any{"ok": true}); err != nil {
			_ = st.Close()
			t.Fatal(err)
		}
		_ = st.Close()
	}
}
