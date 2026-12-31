package store_test

import (
	"path/filepath"
	"strconv"
	"testing"

	"github.com/idristarwala/agent-factory/internal/store"
)

func TestEveryMigrationUpAndDown(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		marker := "keep-" + filepath.Base(dsn) + "-" + t.Name()
		if err := st.Put("domain", marker, map[string]any{"id": marker, "kept": true}); err != nil {
			t.Fatal(err)
		}
		current, err := strconv.Atoi(store.CurrentSchemaVersion)
		if err != nil {
			t.Fatal(err)
		}
		for version := current; version >= 5; version-- {
			if err := st.Rollback(version - 1); err != nil {
				t.Fatalf("%s rollback to %d: %v", dsn, version-1, err)
			}
			got, err := st.SchemaVersion()
			if err != nil || got != strconv.Itoa(version-1) {
				t.Fatalf("%s after rollback want %d got %s %v", dsn, version-1, got, err)
			}
			if err := st.Migrate(); err != nil {
				t.Fatalf("%s remigrate from %d: %v", dsn, version-1, err)
			}
			got, err = st.SchemaVersion()
			if err != nil || got != store.CurrentSchemaVersion {
				t.Fatalf("%s after remigrate %s %v", dsn, got, err)
			}
			body, err := st.Get("domain", marker)
			if err != nil || body == nil || body["kept"] != true {
				t.Fatalf("%s data lost at version %d: %#v %v", dsn, version, body, err)
			}
			if err := st.Rollback(version - 1); err != nil {
				t.Fatalf("%s second rollback to %d: %v", dsn, version-1, err)
			}
		}
		if err := st.Migrate(); err != nil {
			t.Fatal(err)
		}
		_ = st.Close()
	}
}
