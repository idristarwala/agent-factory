package engine

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/store"
)

func TestObservationStoreRoundTrip(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	rec := ObservationRecord{ID: "obs_" + strings.Repeat("a", 64), CaseID: "c1", DomainID: "d", SHA256: strings.Repeat("a", 64), Body: "hello", CreatedAt: "2026-01-01T00:00:00.000000000Z"}
	if err := st.PutObservation(rec); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetObservation("c1", rec.SHA256)
	if err != nil || got == nil || got.Body != "hello" {
		t.Fatalf("%#v %v", got, err)
	}
}
