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
