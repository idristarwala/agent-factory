package store_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/store"
)

func TestNoGoroutineTenantLookupsRemain(t *testing.T) {
	raw, err := os.ReadFile("tenant.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, banned := range []string{"runtime.Stack", "goroutineID", "requestTenants"} {
		if strings.Contains(text, banned) {
			t.Fatalf("tenant isolation still uses %s", banned)
		}
	}
}

func TestChildGoroutineKeepsBoundTenant(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "tenant-child.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := store.WithTenant(context.Background(), "tenant-a")
	scoped := st.For(ctx)
	done := make(chan string, 1)
	go func() {
		done <- scoped.CurrentTenant()
	}()
	if got := <-done; got != "tenant-a" {
		t.Fatalf("child goroutine tenant=%q, want tenant-a", got)
	}
}

func TestTenantsCannotOverwriteSharedRecordIDs(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "tenant-overwrite.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	a := st.For(store.WithTenant(context.Background(), "tenant-a"))
	b := st.For(store.WithTenant(context.Background(), "tenant-b"))
	if err := a.Put("case", "shared", map[string]any{"id": "shared", "owner": "a"}); err != nil {
		t.Fatal(err)
	}
	if err := b.Put("case", "shared", map[string]any{"id": "shared", "owner": "b"}); err != nil {
		t.Fatal(err)
	}
	got, err := a.Get("case", "shared")
	if err != nil || got == nil || got["owner"] != "a" {
		t.Fatalf("tenant A record lost: %#v %v", got, err)
	}
	other, err := b.Get("case", "shared")
	if err != nil || other == nil || other["owner"] != "b" {
		t.Fatalf("tenant B record missing: %#v %v", other, err)
	}
}

func TestTenantsCannotShareDurableStreamEvents(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "tenant-stream.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	a := st.For(store.WithTenant(context.Background(), "tenant-a"))
	b := st.For(store.WithTenant(context.Background(), "tenant-b"))
	if _, _, err := a.EnsureStream("events", "application/json", "2026-12-29T00:00:00.000000000Z"); err != nil {
		t.Fatal(err)
	}
	got, err := b.GetStream("events")
	if err != nil {
		t.Fatal(err)
	}
	if got != nil {
		t.Fatalf("tenant B saw tenant A stream: %#v", got)
	}
	if _, _, err := b.EnsureStream("events", "application/json", "2026-12-29T00:00:00.000000000Z"); err != nil {
		t.Fatal(err)
	}
}
