package store_test

import (
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

func TestSchemaV19WikiTables(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		version, err := st.SchemaVersion()
		if err != nil || version != store.CurrentSchemaVersion {
			t.Fatalf("schema %s %v", version, err)
		}
		src := model.WikiSource{
			ID: "src-1", DomainID: "catalog", Kind: model.WikiSourceDocument, Title: "Invoice",
			Content: "Alice Chen paid 42.50 on 2026-03-15", ContentHash: "abc", CreatedAt: "2026-01-01T00:00:00.000000000Z",
		}
		if err := st.InsertWikiSource(src); err != nil {
			t.Fatal(err)
		}
		got, err := st.GetWikiSource("src-1")
		if err != nil || got == nil || got.ContentHash != "abc" {
			t.Fatalf("source %#v %v", got, err)
		}
		if err := st.UpdateWikiSource("src-1", "changed"); err == nil {
			t.Fatal("expected immutable source refusal")
		}
		page := model.WikiPage{
			ID: "wiki-1", DomainID: "catalog", Path: "orders.md", Title: "Orders",
			Body: "Alice Chen paid 42.50", Status: model.WikiPagePublished,
			CreatedAt: src.CreatedAt, UpdatedAt: src.CreatedAt,
		}
		if err := st.PutWikiPage(page); err != nil {
			t.Fatal(err)
		}
		loaded, err := st.GetWikiPage("wiki-1")
		if err != nil || loaded == nil || loaded.Path != "orders.md" {
			t.Fatalf("page %#v %v", loaded, err)
		}
		lint := model.WikiLintResult{
			ID: "lint-1", DomainID: "catalog", PageID: "wiki-1", Status: "flagged",
			Findings:  []model.WikiLintFinding{{Kind: "number", Claim: "42.50", Reason: "uncited"}},
			CreatedAt: src.CreatedAt,
		}
		if err := st.PutWikiLintResult(lint); err != nil {
			t.Fatal(err)
		}
		latest, err := st.LatestWikiLintResult("wiki-1")
		if err != nil || latest == nil || latest.Status != "flagged" {
			t.Fatalf("lint %#v %v", latest, err)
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
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		a := st.For(store.WithTenant(nil, "tenant-a"))
		b := st.For(store.WithTenant(nil, "tenant-b"))
		src := model.WikiSource{ID: "shared-src", DomainID: "d", Kind: model.WikiSourceRecord, Content: "secret-a", ContentHash: "hash-a", CreatedAt: "2026-01-01T00:00:00.000000000Z"}
		if err := a.InsertWikiSource(src); err != nil {
			t.Fatal(err)
		}
		got, err := b.GetWikiSource("shared-src")
		if err != nil {
			t.Fatal(err)
		}
		if got != nil {
			t.Fatalf("tenant b saw tenant a source: %#v", got)
		}
		page := model.WikiPage{ID: "shared-page", DomainID: "d", Path: "p.md", Title: "P", Body: "x", Status: model.WikiPagePublished, CreatedAt: src.CreatedAt, UpdatedAt: src.CreatedAt}
		if err := a.PutWikiPage(page); err != nil {
			t.Fatal(err)
		}
		other, err := b.GetWikiPage("shared-page")
		if err != nil {
			t.Fatal(err)
		}
		if other != nil {
			t.Fatalf("tenant b saw tenant a page: %#v", other)
		}
		lint := model.WikiLintResult{ID: "shared-lint", DomainID: "d", PageID: "shared-page", Status: "clean", CreatedAt: src.CreatedAt}
		if err := a.PutWikiLintResult(lint); err != nil {
			t.Fatal(err)
		}
		leaked, err := b.GetWikiLintResult("shared-lint")
		if err != nil {
			t.Fatal(err)
		}
		if leaked != nil {
			t.Fatalf("tenant b saw tenant a lint: %#v", leaked)
		}
		rows, err := b.ListWikiSources("d")
		if err != nil || len(rows) != 0 {
			t.Fatalf("tenant leak %#v %v", rows, err)
		}
		_ = st.Close()
		_ = filepath.Base(dsn)
	}
}
