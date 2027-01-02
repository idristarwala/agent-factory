package store_test

import (
	"bytes"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/secrets"
	"github.com/idristarwala/agent-factory/internal/store"
)

func TestTheStreamSigningKeyIsSealedAndSurvivesAKeyRotation(t *testing.T) {
	const first = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	const second = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
	path := filepath.Join(t.TempDir(), "sign.db")
	t.Cleanup(secrets.ResetDEKCacheForTest)
	open := func(master, previous string) *store.Store {
		t.Helper()
		t.Setenv(secrets.MasterKeyEnv, master)
		t.Setenv(secrets.PreviousMasterKeyEnv, previous)
		secrets.ResetDEKCacheForTest()
		st, err := store.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	key := func(st *store.Store) []byte {
		t.Helper()
		got, err := st.StreamSigningKey()
		if err != nil || len(got) != 32 {
			t.Fatalf("key of %d bytes, %v", len(got), err)
		}
		return got
	}
	st := open(first, "")
	want := key(st)
	var stored string
	if err := st.DB().QueryRow(`SELECT value FROM meta WHERE key = 'stream_signing_key'`).Scan(&stored); err != nil || !secrets.IsSealed(stored) {
		t.Fatalf("stored as %q, %v", stored, err)
	}
	_ = st.Close()
	st = open(second, first)
	if _, err := st.RotateSecrets(); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	st = open(second, "")
	defer st.Close()
	if !bytes.Equal(key(st), want) {
		t.Fatal("the key changed")
	}
	if err := st.SetMeta("stream_signing_key", "damaged"); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	st = open(second, "")
	if _, err := st.StreamSigningKey(); err == nil {
		t.Fatal("a damaged key was accepted")
	}
}
