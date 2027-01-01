package store_test

import (
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

func TestSchemaV19ReplicationAndEvaluatorLocks(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		version, err := st.SchemaVersion()
		if err != nil || version != store.CurrentSchemaVersion {
			t.Fatalf("schema %s %v", version, err)
		}
		gate := model.ReplicationGate{
			ID: "rep-1", DomainID: "catalog", SubjectKind: "lesson", SubjectID: "les-1",
			N: 3, Threshold: 1, Worst: 1, Mean: 1, Passed: true, CreatedAt: "2026-01-01T00:00:00.000000000Z",
			Runs: []model.ReplicationRun{{Index: 0, Seed: 1, SessionID: "s0", Score: 1, Passed: true, DoneOK: true}},
		}
		if err := st.PutReplicationGate(gate); err != nil {
			t.Fatal(err)
		}
		got, err := st.GetReplicationGate("rep-1")
		if err != nil || got == nil || !got.Passed || got.N != 3 {
			t.Fatalf("gate %#v %v", got, err)
		}
		rows, err := st.ListReplicationGates("lesson", "les-1")
		if err != nil || len(rows) != 1 {
			t.Fatalf("list %#v %v", rows, err)
		}
		lock := model.EvaluatorLock{
			ID: "lock-1", RunKind: "eval", RunID: "run-1", Hash: "abc", Status: "locked",
			CreatedAt: "2026-01-01T00:00:00.000000000Z",
			Files:     []model.EvaluatorFile{{Path: "scoring.json", SHA256: "def"}},
		}
		if err := st.PutEvaluatorLock(lock); err != nil {
			t.Fatal(err)
		}
		loaded, err := st.GetEvaluatorLock("lock-1")
		if err != nil || loaded == nil || loaded.Hash != "abc" {
			t.Fatalf("lock %#v %v", loaded, err)
		}
		byRun, err := st.GetEvaluatorLockByRun("eval", "run-1")
		if err != nil || byRun == nil || byRun.ID != "lock-1" {
			t.Fatalf("by run %#v %v", byRun, err)
		}
		if err := st.Rollback(18); err != nil {
			t.Fatal(err)
		}
		if err := st.Migrate(); err != nil {
			t.Fatal(err)
		}
		_ = st.Close()
	}
}

func TestWave19TenantIsolation(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "tenant19.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	a := st.For(store.WithTenant(nil, "tenant-a"))
	b := st.For(store.WithTenant(nil, "tenant-b"))
	if err := a.PutReplicationGate(model.ReplicationGate{ID: "shared", DomainID: "d", SubjectKind: "pattern", SubjectID: "p", CreatedAt: "2026-01-01T00:00:00.000000000Z"}); err != nil {
		t.Fatal(err)
	}
	got, err := b.GetReplicationGate("shared")
	if err != nil {
		t.Fatal(err)
	}
	if got != nil {
		t.Fatalf("tenant b saw tenant a gate: %#v", got)
	}
	if err := a.PutEvaluatorLock(model.EvaluatorLock{ID: "elock", RunKind: "eval", RunID: "r", Hash: "h", Status: "locked", CreatedAt: "2026-01-01T00:00:00.000000000Z"}); err != nil {
		t.Fatal(err)
	}
	lock, err := b.GetEvaluatorLock("elock")
	if err != nil {
		t.Fatal(err)
	}
	if lock != nil {
		t.Fatalf("tenant leak %#v", lock)
	}
}
