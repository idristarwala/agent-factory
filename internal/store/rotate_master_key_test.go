package store_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/secrets"
	"github.com/idristarwala/agent-factory/internal/store"
)

func TestStoreOpensAfterThePreviousMasterKeyIsRetired(t *testing.T) {
	const first = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	const second = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
	dsns := map[string]string{"sqlite": filepath.Join(t.TempDir(), "rotate.db")}
	if dsn := os.Getenv("DATABASE_URL"); dsn != "" {
		dsns["postgres"] = dsn
	}
	for name, dsn := range dsns {
		t.Run(name, func(t *testing.T) {
			secrets.ResetDEKCacheForTest()
			t.Cleanup(secrets.ResetDEKCacheForTest)
			t.Setenv(secrets.PreviousMasterKeyEnv, "")
			t.Setenv(secrets.MasterKeyEnv, first)
			open := func() *store.Store {
				t.Helper()
				secrets.ResetDEKCacheForTest()
				st, err := store.Open(dsn)
				if err != nil {
					t.Fatal(err)
				}
				return st
			}
			if name == "postgres" {
				// The shared test database may hold a key from another test.
				t.Setenv(secrets.MasterKeyEnv, "")
				st := open()
				if _, err := st.DB().Exec(`DELETE FROM encryption_keys`); err != nil {
					t.Fatal(err)
				}
				_ = st.Close()
				t.Setenv(secrets.MasterKeyEnv, first)
				t.Cleanup(func() {
					if st, err := store.Open(dsn); err == nil {
						_, _ = st.DB().Exec(`DELETE FROM encryption_keys`)
						_, _ = st.DB().Exec(`DELETE FROM connector_secrets WHERE name = 'rotate-master'`)
						_ = st.Close()
					}
				})
			}
			st := open()
			if err := st.PutConnectorSecret("action_target", "rotate-master", "token", "super-secret-token"); err != nil {
				t.Fatal(err)
			}
			_ = st.Close()

			t.Setenv(secrets.PreviousMasterKeyEnv, first)
			t.Setenv(secrets.MasterKeyEnv, second)
			st = open()
			if _, err := st.RotateSecrets(); err != nil {
				t.Fatal(err)
			}
			_ = st.Close()

			t.Setenv(secrets.PreviousMasterKeyEnv, "")
			st = open()
			defer st.Close()
			got, err := st.GetConnectorSecret("action_target", "rotate-master", "token")
			if err != nil || got != "super-secret-token" {
				t.Fatalf("after retiring the previous key: %q %v", got, err)
			}
		})
	}
}
