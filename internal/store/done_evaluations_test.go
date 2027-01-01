package store_test

import (
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

func TestSchemaV18DoneEvaluations(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		version, err := st.SchemaVersion()
		if err != nil || version != store.CurrentSchemaVersion {
			t.Fatalf("schema %s %v", version, err)
		}
		rec := model.DoneEvaluation{
			ID: "done-1", DomainID: "catalog", SubjectKind: "case", SubjectID: "case-1",
			Status: model.DoneStatusPassed, Passed: true, CreatedAt: "2026-01-01T00:00:00.000000000Z",
			Results: []model.DoneCheckResult{{CheckID: "acc", Kind: model.DoneCheckMetric, Expected: "holdout_accuracy >= 0.9", Observed: "0.91", Passed: true, Timestamp: "2026-01-01T00:00:00.000000000Z"}},
		}
		if err := st.PutDoneEvaluation(rec); err != nil {
			t.Fatal(err)
		}
		got, err := st.GetDoneEvaluation("done-1")
		if err != nil || got == nil || !got.Passed || len(got.Results) != 1 {
			t.Fatalf("evaluation %#v %v", got, err)
		}
		rows, err := st.ListDoneEvaluations("case", "case-1")
		if err != nil || len(rows) != 1 {
			t.Fatalf("list %#v %v", rows, err)
		}
		if err := st.Rollback(17); err != nil {
			t.Fatal(err)
		}
		if err := st.Migrate(); err != nil {
			t.Fatal(err)
		}
		_ = st.Close()
	}
}

func TestWave18TenantIsolation(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "tenant18.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	a := st.For(store.WithTenant(nil, "tenant-a"))
	b := st.For(store.WithTenant(nil, "tenant-b"))
	rec := model.DoneEvaluation{ID: "shared", DomainID: "d", SubjectKind: "case", SubjectID: "c", Status: model.DoneStatusFailed, CreatedAt: "2026-01-01T00:00:00.000000000Z"}
	if err := a.PutDoneEvaluation(rec); err != nil {
		t.Fatal(err)
	}
	got, err := b.GetDoneEvaluation("shared")
	if err != nil {
		t.Fatal(err)
	}
	if got != nil {
		t.Fatalf("tenant b saw tenant a evaluation: %#v", got)
	}
	rows, err := b.ListDoneEvaluations("case", "c")
	if err != nil || len(rows) != 0 {
		t.Fatalf("tenant leak %#v %v", rows, err)
	}
}
