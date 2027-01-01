package store_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/store"
)

func TestSchemaV16ProveItTablesAndTenantIsolation(t *testing.T) {
	dsns := []string{filepath.Join(t.TempDir(), "v16.db")}
	if dsn := os.Getenv("DATABASE_URL"); dsn != "" {
		dsns = append(dsns, dsn)
	}
	for _, dsn := range dsns {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		version, err := st.SchemaVersion()
		if err != nil || version != store.CurrentSchemaVersion {
			t.Fatalf("schema %s %v", version, err)
		}
		a := st.For(store.WithTenant(context.Background(), "tenant-a"))
		b := st.For(store.WithTenant(context.Background(), "tenant-b"))
		run := store.ProveItRun{
			ID: "pit-a", Kind: "baseline", DomainID: "pattern-discovery", Status: "recorded",
			Body: map[string]any{"lift": 0.1}, CreatedAt: "2026-01-01T00:00:00.000000000Z", UpdatedAt: "2026-01-01T00:00:00.000000000Z",
		}
		if err := a.PutProveItRun(run); err != nil {
			t.Fatal(err)
		}
		got, err := a.GetProveItRun("pit-a")
		if err != nil || got == nil || got.Kind != "baseline" {
			t.Fatalf("get %#v %v", got, err)
		}
		hidden, err := b.GetProveItRun("pit-a")
		if err != nil {
			t.Fatal(err)
		}
		if hidden != nil {
			t.Fatalf("tenant leak %#v", hidden)
		}
		if err := a.PutReleaseFreeze(store.ReleaseFreeze{
			ID: "frz-a", ReleaseID: "v1.3.0", ConfigHash: "abc", Status: "frozen",
			Body: map[string]any{"ok": true}, CreatedAt: run.CreatedAt, UpdatedAt: run.UpdatedAt,
		}); err != nil {
			t.Fatal(err)
		}
		if err := a.PutSealedHoldoutAccess(store.SealedHoldoutAccess{
			ID: "acc-a", DomainID: "pattern-discovery", SplitID: "holdout", ActorID: "owner-1",
			Purpose: "release_eval", Body: map[string]any{"status": "granted"}, CreatedAt: run.CreatedAt,
		}); err != nil {
			t.Fatal(err)
		}
		if dsn == dsns[0] {
			if err := st.Rollback(15); err != nil {
				t.Fatal(err)
			}
			if err := st.Migrate(); err != nil {
				t.Fatal(err)
			}
		}
		_ = st.Close()
	}
}
