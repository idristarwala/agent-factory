package store_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/store"
)

func TestSchemaV23ObservationAndFacts(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "v23.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	version, err := st.SchemaVersion()
	if err != nil || version != store.CurrentSchemaVersion {
		t.Fatalf("schema %s %v", version, err)
	}
	rec := store.ObservationRecord{
		ID: "obs_" + strings.Repeat("b", 64), CaseID: "c", DomainID: "d",
		SHA256: strings.Repeat("b", 64), Body: "raw", CreatedAt: "2026-01-01T00:00:00.000000000Z",
	}
	if err := st.PutObservation(rec); err != nil {
		t.Fatal(err)
	}
	if err := st.PutObservation(rec); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetObservation("c", rec.SHA256)
	if err != nil || got == nil || got.Body != "raw" {
		t.Fatalf("%#v %v", got, err)
	}
	if err := st.PutModelFact("openai", "tiny", "tools", `{"capability":"tools"}`, rec.CreatedAt); err != nil {
		t.Fatal(err)
	}
	if err := st.Rollback(22); err != nil {
		t.Fatal(err)
	}
	if err := st.Migrate(); err != nil {
		t.Fatal(err)
	}
}
