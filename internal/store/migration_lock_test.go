package store

import (
	"path/filepath"
	"testing"
	"time"
)

func TestMigrationLockWaitsForOtherWriters(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "busy.db")
	st, err := Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	other, err := Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	// Without SQLite's own wait, every meeting of the two writers is an error.
	if _, err := st.db.Exec(`PRAGMA busy_timeout=0`); err != nil {
		t.Fatal(err)
	}
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			select {
			case <-stop:
				return
			default:
			}
			if tx, err := other.db.Begin(); err == nil {
				time.Sleep(3 * time.Millisecond)
				_ = tx.Rollback()
			}
			time.Sleep(3 * time.Millisecond)
		}
	}()
	defer func() { close(stop); <-stopped }()
	for i := 0; i < 60; i++ {
		if err := st.withMigrationLock(func() error { return nil }); err != nil {
			t.Fatalf("round %d: %v", i, err)
		}
		var left int
		if err := st.db.QueryRow(`SELECT COUNT(*) FROM meta WHERE key = 'migration_lock'`).Scan(&left); err != nil || left != 0 {
			t.Fatalf("round %d left the lock behind: %d, %v", i, left, err)
		}
	}
}
