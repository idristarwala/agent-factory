package store_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

func TestListAndRetryDeadLetterQueue(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		item := model.WorkItem{ID: "work-queue-" + t.Name() + "-" + filepath.Base(dsn), CaseID: "case-1", Kind: "advance", Status: "ready", CreatedAt: "2026-01-01T00:00:00.000000000Z"}
		if err := st.Tx(func(tx *sql.Tx) error { return st.EnqueueWork(tx, item) }); err != nil {
			_ = st.Close()
			t.Fatal(err)
		}
		claimed, err := st.ClaimWork("w1", "fence-1", item.CreatedAt, "2026-01-01T00:01:00.000000000Z")
		if err != nil || claimed == nil {
			_ = st.Close()
			t.Fatalf("claim %#v %v", claimed, err)
		}
		if err := st.DeadLetterWork(claimed.ID, "fence-1"); err != nil {
			_ = st.Close()
			t.Fatal(err)
		}
		dead, err := st.ListWorkQueue("dead", 10, 0)
		if err != nil || len(dead) != 1 || dead[0].ID != item.ID {
			_ = st.Close()
			t.Fatalf("dlq %#v %v", dead, err)
		}
		if err := st.RetryDeadWork(item.ID); err != nil {
			_ = st.Close()
			t.Fatal(err)
		}
		ready, err := st.ListWorkQueue("ready", 10, 0)
		_ = st.Close()
		if err != nil || len(ready) != 1 {
			t.Fatalf("ready %#v %v", ready, err)
		}
	}
}
