package store_test

import (
	"compress/gzip"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/store"
)

func TestRetainArchiveMasksPersonalData(t *testing.T) {
	st, err := store.Open(t.TempDir() + "/store.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	email := "archive.person@example.com"
	if err := st.AppendEvent("2020-01-01T00:00:00.000000000Z", "investigation_completed", map[string]any{
		"customer_email": email, "sales_qty": 4, "order_id": int64(9007199254740993),
	}); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	results, err := st.Retain(store.RetentionPolicy{EventsTTL: 24 * time.Hour, ArchiveDir: dir}, time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	var dest string
	for _, item := range results {
		if item.Kind == "events" {
			dest = item.Destination
		}
	}
	if dest == "" {
		t.Fatalf("missing events archive: %#v", results)
	}
	raw, err := os.Open(dest)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	gz, err := gzip.NewReader(raw)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(gz)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), email) {
		t.Fatalf("archive stored personal data: %s", body)
	}
	if !strings.Contains(string(body), "sales_qty") {
		t.Fatalf("archive lost analytical fields: %s", body)
	}
	if !strings.Contains(string(body), "9007199254740993") {
		t.Fatalf("archive lost exact integer: %s", body)
	}
}
