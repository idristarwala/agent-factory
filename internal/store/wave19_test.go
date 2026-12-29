package store_test

import (
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

func TestSchemaV19TriageAndIntake(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		version, err := st.SchemaVersion()
		if err != nil || version != store.CurrentSchemaVersion {
			t.Fatalf("schema %s %v", version, err)
		}
		run := model.TriageRun{
			ID: "tri-1", DomainID: "catalog", Status: model.TriageStatusCompleted,
			ItemsIn: 2, CreatedAt: "2026-01-01T00:00:00.000000000Z",
			AuditSample: []model.TriageAuditSample{{RunID: "tri-1", StageID: "deterministic", ItemID: "junk-1", Seed: 13}},
		}
		if err := st.PutTriageRun(run); err != nil {
			t.Fatal(err)
		}
		got, err := st.GetTriageRun("tri-1")
		if err != nil || got == nil || got.ItemsIn != 2 || len(got.AuditSample) != 1 {
			t.Fatalf("triage %#v %v", got, err)
		}
		intake := model.IntakeRecord{
			ID: "in-1", DomainID: "catalog", SubjectKind: "case", SubjectID: "case-1",
			Status: model.IntakeStatusPending, Restatement: "group listings",
			Questions: []model.IntakeQuestion{{ID: "goal", Topic: "goal", Prompt: "What is the goal?"}},
			CreatedAt: "2026-01-01T00:00:00.000000000Z", UpdatedAt: "2026-01-01T00:00:00.000000000Z",
		}
		if err := st.PutIntakeRecord(intake); err != nil {
			t.Fatal(err)
		}
		loaded, err := st.GetIntakeForSubject("case", "case-1")
		if err != nil || loaded == nil || loaded.Restatement != "group listings" {
			t.Fatalf("intake %#v %v", loaded, err)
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
	if err := a.PutTriageRun(model.TriageRun{ID: "shared-tri", DomainID: "d", Status: model.TriageStatusCompleted, CreatedAt: "2026-01-01T00:00:00.000000000Z"}); err != nil {
		t.Fatal(err)
	}
	got, err := b.GetTriageRun("shared-tri")
	if err != nil {
		t.Fatal(err)
	}
	if got != nil {
		t.Fatalf("tenant b saw tenant a triage run: %#v", got)
	}
	if err := a.PutIntakeRecord(model.IntakeRecord{ID: "shared-in", DomainID: "d", SubjectKind: "case", SubjectID: "c", Status: model.IntakeStatusPending, CreatedAt: "2026-01-01T00:00:00.000000000Z", UpdatedAt: "2026-01-01T00:00:00.000000000Z"}); err != nil {
		t.Fatal(err)
	}
	intake, err := b.GetIntakeRecord("shared-in")
	if err != nil {
		t.Fatal(err)
	}
	if intake != nil {
		t.Fatalf("tenant b saw tenant a intake: %#v", intake)
	}
}
