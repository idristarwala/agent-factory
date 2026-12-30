package store_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/store"
)

func TestSchemaV24CompositeTenantKeys(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		version, err := st.SchemaVersion()
		if err != nil || version != store.CurrentSchemaVersion {
			t.Fatalf("schema %s %v", version, err)
		}
		assertCompositePK(t, st, "records", []string{"tenant_id", "kind", "id"})
		assertCompositePK(t, st, "credentials", []string{"tenant_id", "actor_id"})
		assertCompositePK(t, st, "durable_streams", []string{"tenant_id", "id"})
		assertCompositePK(t, st, "budget", []string{"tenant_id", "domain_id"})
		assertCompositePK(t, st, "connector_secrets", []string{"tenant_id", "kind", "name", "field"})
		if err := st.Rollback(22); err != nil {
			t.Fatal(err)
		}
		if err := st.Migrate(); err != nil {
			t.Fatal(err)
		}
		_ = st.Close()
	}
}

func TestSchemaV24RollbackAfterSharedTenantIDs(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		a := st.For(store.WithTenant(context.Background(), "tenant-a"))
		b := st.For(store.WithTenant(context.Background(), "tenant-b"))
		if err := a.Put("domain", "shared", map[string]any{"id": "shared", "owner": "a"}); err != nil {
			t.Fatal(err)
		}
		if err := b.Put("domain", "shared", map[string]any{"id": "shared", "owner": "b"}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := a.EnsureStream("events", "application/json", "2026-12-29T00:00:00.000000000Z"); err != nil {
			t.Fatal(err)
		}
		if _, _, err := b.EnsureStream("events", "application/json", "2026-12-29T00:00:00.000000000Z"); err != nil {
			t.Fatal(err)
		}
		if err := a.AppendEvent("2026-12-29T00:00:00.000000000Z", "created", map[string]any{"id": "a"}); err != nil {
			t.Fatal(err)
		}
		if err := b.AppendEvent("2026-12-29T00:00:00.000000000Z", "created", map[string]any{"id": "b"}); err != nil {
			t.Fatal(err)
		}
		if err := st.Rollback(22); err != nil {
			t.Fatalf("%s rollback: %v", dsn, err)
		}
		if err := st.Migrate(); err != nil {
			t.Fatalf("%s remigrate: %v", dsn, err)
		}
		got, err := a.Get("domain", "shared")
		if err != nil || got == nil || got["owner"] != "a" {
			t.Fatalf("%s tenant A after remigrate %#v %v", dsn, got, err)
		}
		_ = st.Close()
	}
}

func TestRetainKeepsTenantFilterBeforeOrderBy(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.AppendEvent("2020-01-01T00:00:00.000000000Z", "old", map[string]any{"n": 1}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.Retain(store.RetentionPolicy{EventsTTL: 24 * time.Hour, ArchiveDir: t.TempDir()}, time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)); err != nil {
			t.Fatalf("%s retain: %v", dsn, err)
		}
		_ = st.Close()
	}
}

func TestSchemaV24UpgradeFromV23(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "upgrade.db")
	st, err := store.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Put("domain", "catalog", map[string]any{"id": "catalog"}); err != nil {
		t.Fatal(err)
	}
	if err := st.Rollback(22); err != nil {
		t.Fatal(err)
	}
	version, err := st.SchemaVersion()
	if err != nil || version != "22" {
		t.Fatalf("rollback version %s %v", version, err)
	}
	if err := st.Migrate(); err != nil {
		t.Fatal(err)
	}
	got, err := st.Get("domain", "catalog")
	if err != nil || got == nil || got["id"] != "catalog" {
		t.Fatalf("migrated record %#v %v", got, err)
	}
	_ = st.Close()
}

func TestCompositeKeysIsolateIdenticalIDs(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		a := st.For(store.WithTenant(context.Background(), "tenant-a"))
		b := st.For(store.WithTenant(context.Background(), "tenant-b"))
		if err := a.Put("domain", "shared", map[string]any{"id": "shared", "owner": "a"}); err != nil {
			t.Fatal(err)
		}
		if err := b.Put("domain", "shared", map[string]any{"id": "shared", "owner": "b"}); err != nil {
			t.Fatal(err)
		}
		if err := a.PutCredential("owner-1", "hash-a", "2026-01-01T00:00:00.000000000Z"); err != nil {
			t.Fatal(err)
		}
		if err := b.PutCredential("owner-1", "hash-b", "2026-01-01T00:00:00.000000000Z"); err != nil {
			t.Fatal(err)
		}
		if _, _, err := a.EnsureStream("events", "application/json", "2026-12-29T00:00:00.000000000Z"); err != nil {
			t.Fatal(err)
		}
		if _, _, err := b.EnsureStream("events", "application/json", "2026-12-29T00:00:00.000000000Z"); err != nil {
			t.Fatal(err)
		}
		streamA, err := a.GetStream("events")
		if err != nil || streamA == nil {
			t.Fatalf("tenant a stream %#v %v", streamA, err)
		}
		streamB, err := b.GetStream("events")
		if err != nil || streamB == nil {
			t.Fatalf("tenant b stream %#v %v", streamB, err)
		}
		got, err := a.Get("domain", "shared")
		if err != nil || got["owner"] != "a" {
			t.Fatalf("tenant a %#v %v", got, err)
		}
		other, err := b.Get("domain", "shared")
		if err != nil || other["owner"] != "b" {
			t.Fatalf("tenant b %#v %v", other, err)
		}
		actor, err := a.ActorByTokenHash("hash-a")
		if err != nil || actor != "owner-1" {
			t.Fatalf("actor a %s %v", actor, err)
		}
		leaked, err := b.ActorByTokenHash("hash-a")
		if err != nil || leaked != "" {
			t.Fatalf("tenant b saw tenant a credential %q %v", leaked, err)
		}
		sessions, err := b.ListSessions("")
		if err != nil {
			t.Fatal(err)
		}
		if err := a.PutSession("ses-1", "owner-1", "tok", "2099-01-01T00:00:00.000000000Z", "2026-01-01T00:00:00.000000000Z"); err != nil {
			t.Fatal(err)
		}
		sessions, err = b.ListSessions("")
		if err != nil || len(sessions) != 0 {
			t.Fatalf("session leak %#v %v", sessions, err)
		}
		if _, err := a.Lookup("idem-1"); err != nil {
			t.Fatal(err)
		}
		if _, err := a.Remember("idem-1", map[string]any{"ok": true}); err != nil {
			t.Fatal(err)
		}
		gotIdem, err := b.Lookup("idem-1")
		if err != nil || gotIdem != nil {
			t.Fatalf("idempotency leak %#v %v", gotIdem, err)
		}
		_ = st.Close()
	}
}

func TestConnectorSecretsStaySealed(t *testing.T) {
	t.Setenv("AGENT_FACTORY_MASTER_KEY", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	st, err := store.Open(filepath.Join(t.TempDir(), "vault.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.PutConnectorSecret("action_target", "warehouse", "token", "super-secret-token"); err != nil {
		t.Fatal(err)
	}
	plain, err := st.GetConnectorSecret("action_target", "warehouse", "token")
	if err != nil || plain != "super-secret-token" {
		t.Fatalf("open %q %v", plain, err)
	}
	var stored string
	if err := st.DB().QueryRow(`SELECT ciphertext FROM connector_secrets WHERE name = 'warehouse'`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored == "super-secret-token" || !strings.HasPrefix(stored, "enc:") {
		t.Fatalf("plaintext persisted: %s", stored)
	}
	n, err := st.RotateSecrets()
	if err != nil || n < 1 {
		t.Fatalf("rotate %d %v", n, err)
	}
	plain, err = st.GetConnectorSecret("action_target", "warehouse", "token")
	if err != nil || plain != "super-secret-token" {
		t.Fatalf("after rotate %q %v", plain, err)
	}
}

func TestConnectorSecretsFailClosedWithoutKey(t *testing.T) {
	t.Setenv("AGENT_FACTORY_MASTER_KEY", "")
	t.Setenv("AGENT_FACTORY_KMS_KEY_ID", "")
	st, err := store.Open(filepath.Join(t.TempDir(), "vault-plain.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.PutConnectorSecret("mcp_oauth", "d/s", "refresh_token", "refresh-plain"); err == nil {
		t.Fatal("expected fail closed without master key")
	}
}

func assertCompositePK(t *testing.T, st *store.Store, table string, want []string) {
	t.Helper()
	if st.Dialect() == store.Postgres {
		rows, err := st.DB().Query(`
			SELECT a.attname
			FROM pg_index i
			JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = ANY(i.indkey)
			WHERE i.indrelid = $1::regclass AND i.indisprimary
			ORDER BY array_position(i.indkey, a.attnum)`, table)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var got []string
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				t.Fatal(err)
			}
			got = append(got, name)
		}
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Fatalf("%s pk %v want %v", table, got, want)
		}
		return
	}
	rows, err := st.DB().Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	type pkcol struct {
		name string
		pk   int
	}
	var keyed []pkcol
	for rows.Next() {
		var cid, notnull, pk int
		var name, ctype string
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			t.Fatal(err)
		}
		if pk > 0 {
			keyed = append(keyed, pkcol{name, pk})
		}
		if name == "tenant_id" && notnull == 0 {
			t.Fatalf("%s tenant_id is nullable", table)
		}
	}
	for i := 0; i < len(keyed); i++ {
		for j := i + 1; j < len(keyed); j++ {
			if keyed[j].pk < keyed[i].pk {
				keyed[i], keyed[j] = keyed[j], keyed[i]
			}
		}
	}
	var got []string
	for _, item := range keyed {
		got = append(got, item.name)
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("%s pk %v want %v", table, got, want)
	}
}
