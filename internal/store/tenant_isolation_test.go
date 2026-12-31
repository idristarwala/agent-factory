package store_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

func modelAddon(id string) model.InstalledAddon {
	return model.InstalledAddon{ID: id, Name: "pack", Version: "1.0.0", Checksum: "abc", InstalledAt: "2026-01-01T00:00:00.000000000Z"}
}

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
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		ctx := store.WithTenant(context.Background(), "tenant-a")
		scoped := st.For(ctx)
		done := make(chan string, 1)
		go func() {
			done <- scoped.CurrentTenant()
		}()
		if got := <-done; got != "tenant-a" {
			t.Fatalf("%s child goroutine tenant=%q, want tenant-a", dsn, got)
		}
		_ = st.Close()
	}
}

func TestTenantsCannotOverwriteSharedRecordIDs(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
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
			t.Fatalf("%s tenant A record lost: %#v %v", dsn, got, err)
		}
		other, err := b.Get("case", "shared")
		if err != nil || other == nil || other["owner"] != "b" {
			t.Fatalf("%s tenant B record missing: %#v %v", dsn, other, err)
		}
		_ = st.Close()
	}
}

func TestTenantsCannotShareDurableStreamEvents(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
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
			t.Fatalf("%s tenant B saw tenant A stream: %#v", dsn, got)
		}
		if _, _, err := b.EnsureStream("events", "application/json", "2026-12-29T00:00:00.000000000Z"); err != nil {
			t.Fatal(err)
		}
		_ = st.Close()
	}
}

func TestTenantsCannotDeleteEachOthersAddonsOrClaims(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		a := st.For(store.WithTenant(context.Background(), "tenant-a"))
		b := st.For(store.WithTenant(context.Background(), "tenant-b"))
		if err := a.PutAddon(modelAddon("addon-a")); err != nil {
			t.Fatal(err)
		}
		if err := b.DeleteAddon("pack", "1.0.0"); err != nil {
			t.Fatal(err)
		}
		got, err := a.GetAddon("pack", "1.0.0")
		if err != nil || got == nil {
			t.Fatalf("%s tenant A addon deleted by tenant B: %#v %v", dsn, got, err)
		}
		if err := a.PutReviewClaim(store.ReviewClaim{CaseID: "case-shared", ClaimedBy: "ann", ClaimedUntil: "2099-01-01T00:00:00.000000000Z", ClaimedAt: "2026-01-01T00:00:00.000000000Z"}); err != nil {
			t.Fatal(err)
		}
		if err := b.DeleteReviewClaim("case-shared"); err != nil {
			t.Fatal(err)
		}
		claim, err := a.GetReviewClaim("case-shared")
		if err != nil || claim == nil || claim.ClaimedBy != "ann" {
			t.Fatalf("%s tenant A claim deleted by tenant B: %#v %v", dsn, claim, err)
		}
		tokens, err := b.ListAPITokens("")
		if err != nil {
			t.Fatal(err)
		}
		if err := a.PutAPIToken(store.APIToken{ID: "tok-shared", ActorID: "owner", Name: "a", TokenHash: "hash-shared-a", CreatedAt: "2026-01-01T00:00:00.000000000Z", TenantID: "tenant-a"}); err != nil {
			t.Fatal(err)
		}
		leaked, err := b.GetAPIToken("tok-shared")
		if err != nil || leaked != nil {
			t.Fatalf("%s token leaked %#v %v", dsn, leaked, err)
		}
		listed, err := b.ListAPITokens("")
		if err != nil {
			t.Fatal(err)
		}
		if len(listed) != len(tokens) {
			t.Fatalf("%s tenant B listed tenant A tokens: %#v", dsn, listed)
		}
		_ = st.Close()
	}
}
