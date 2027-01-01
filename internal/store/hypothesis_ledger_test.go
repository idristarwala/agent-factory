package store_test

import (
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

func TestSchemaV15HypothesisLedger(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "v15.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	version, err := st.SchemaVersion()
	if err != nil || version != store.CurrentSchemaVersion {
		t.Fatalf("schema %s %v", version, err)
	}
	rec := model.HypothesisRecord{
		ID: "hyp-1", DomainID: "dom", InvestigationID: "inv", Fingerprint: "fp", SnapshotHash: "snap",
		Status: model.HypothesisProposed, CreatedAt: "2026-01-01T00:00:00.000000000Z", UpdatedAt: "2026-01-01T00:00:00.000000000Z",
	}
	got, inserted, err := st.InsertHypothesis(rec)
	if err != nil || !inserted || got.ID != "hyp-1" {
		t.Fatalf("insert %#v %v %v", got, inserted, err)
	}
	again, inserted, err := st.InsertHypothesis(model.HypothesisRecord{
		ID: "hyp-2", DomainID: "dom", InvestigationID: "inv", Fingerprint: "fp", SnapshotHash: "snap",
		Status: model.HypothesisProposed, CreatedAt: rec.CreatedAt, UpdatedAt: rec.UpdatedAt,
	})
	if err != nil || inserted || again.ID != "hyp-1" {
		t.Fatalf("dedup %#v inserted=%v %v", again, inserted, err)
	}
	if err := st.Rollback(14); err != nil {
		t.Fatal(err)
	}
	if err := st.Migrate(); err != nil {
		t.Fatal(err)
	}
}
