package store_test

import (
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/secrets"
	"github.com/idristarwala/agent-factory/internal/store"
)

func TestAThrowawayStoreDoesNotTakeOverTheEncryptionKey(t *testing.T) {
	t.Setenv(secrets.MasterKeyEnv, "0123456789abcdef0123456789abcdef")
	secrets.ResetDEKCacheForTest()
	t.Cleanup(secrets.ResetDEKCacheForTest)
	home, err := store.Open(filepath.Join(t.TempDir(), "home.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = home.Close() })
	_, before, _, err := home.ActiveEncryptionKey()
	if err != nil || before == "" {
		t.Fatalf("the home store has no key: %v", err)
	}
	scratch, err := store.OpenThrowaway(filepath.Join(t.TempDir(), "scratch.db"))
	if err != nil {
		t.Fatal(err)
	}
	var wait int
	if err := scratch.DB().QueryRow(`PRAGMA synchronous`).Scan(&wait); err != nil || wait != 0 {
		t.Fatalf("a throwaway store waits for the disk: %d %v", wait, err)
	}
	if err := scratch.Close(); err != nil {
		t.Fatal(err)
	}
	// The process loads its key from the home store again, not from the one that is gone.
	secrets.ResetDEKCacheForTest()
	if err := secrets.EnsureProcessDEK(); err != nil {
		t.Fatalf("the key is looked for in the deleted store: %v", err)
	}
	if _, after, _, err := home.ActiveEncryptionKey(); err != nil || after != before {
		t.Fatalf("the home store's key changed: %v", err)
	}
}

func TestAThrowawayStoreIsACompleteStoreOfItsOwn(t *testing.T) {
	tables := func(st *store.Store) (names string) {
		t.Helper()
		if err := st.DB().QueryRow(`SELECT group_concat(type || ' ' || name || ' ' || coalesce(sql, ''), ';') FROM (SELECT * FROM sqlite_master ORDER BY type, name)`).Scan(&names); err != nil {
			t.Fatal(err)
		}
		return names
	}
	home, err := store.OpenRaw(filepath.Join(t.TempDir(), "home.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = home.Close() })
	if err := home.Migrate(); err != nil {
		t.Fatal(err)
	}
	first, second := filepath.Join(t.TempDir(), "first.db"), filepath.Join(t.TempDir(), "second.db")
	for _, step := range []struct {
		path string
		want int
	}{{first, 0}, {second, 0}, {first, 1}} {
		scratch, err := store.OpenThrowaway(step.path)
		if err != nil {
			t.Fatal(err)
		}
		if tables(scratch) != tables(home) {
			t.Fatal("a throwaway store has other tables than a store of its own")
		}
		if status, err := scratch.MigrationStatus(); err != nil || len(status.Pending) != 0 {
			t.Fatalf("%+v %v", status, err)
		}
		if cases, err := scratch.List("case", 0, 0); err != nil || len(cases) != step.want {
			t.Fatalf("%d cases, want %d: %v", len(cases), step.want, err)
		}
		if err := scratch.Put("case", "c1", map[string]any{"id": "c1"}); err != nil {
			t.Fatal(err)
		}
		if err := scratch.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
