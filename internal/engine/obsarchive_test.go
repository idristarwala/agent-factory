package engine

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/store"
)

func TestObservationArchiveRecallAndDedupe(t *testing.T) {
	dir := t.TempDir()
	f, err := Open(filepath.Join(dir, "factory.db"), providers.NewOffline(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	c := model.Case{ID: "case-obs", DomainID: "dom"}
	body := "row-α\nrow-β\n" + strings.Repeat("payload ", 20)
	first := f.archiveObservation(c, "sql", body)
	second := f.archiveObservation(c, "sql", body)
	if first.ID != second.ID || !strings.HasPrefix(first.ID, "obs_") {
		t.Fatalf("dedupe failed %#v %#v", first, second)
	}
	page, err := f.recallObservation(c, first.ID, 0, 5)
	if err != nil {
		t.Fatal(err)
	}
	if page["slice"] != string([]rune(body)[:5]) {
		t.Fatalf("unicode page %#v", page)
	}
	other := model.Case{ID: "case-other", DomainID: "dom"}
	if _, err := f.recallObservation(other, first.ID, 0, 5); err == nil {
		t.Fatal("cross-case recall must fail")
	}
	if _, err := f.recallObservation(c, "obs_short", 0, 5); err == nil {
		t.Fatal("invalid id must fail")
	}
}

func TestEdgeCompressCacheIsByteStable(t *testing.T) {
	dir := t.TempDir()
	f, err := Open(filepath.Join(dir, "factory.db"), providers.NewOffline(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	calls := 0
	f.EdgeCompressor = func(ctx context.Context, tool, raw string) (string, error) {
		calls++
		return "compressed:" + tool, nil
	}
	d := model.Domain{ID: "dom", EdgeCompress: EdgeCompressConfig{Enabled: true, ByteThreshold: 8}}
	raw := strings.Repeat("verbose tool output ", 4)
	a := f.compressToolOutput(nil, d, "fetch", raw)
	b := f.compressToolOutput(nil, d, "fetch", raw)
	if a != b || a != "compressed:fetch" {
		t.Fatalf("%q %q", a, b)
	}
	if calls != 1 {
		t.Fatalf("cache missed, calls=%d", calls)
	}
}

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
