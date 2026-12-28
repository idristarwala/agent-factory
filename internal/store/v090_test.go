package store_test

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

func TestV090SchemaImagesLineageAndAddons(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		img := model.ImageEvidence{ID: "img-" + t.Name(), CaseID: "case-1", URL: "https://cdn.example/a.png", MIME: "image/png"}
		if err := st.PutCaseImage(img, "", "2026-01-01T00:00:00Z"); err != nil {
			t.Fatal(err)
		}
		listed, err := st.ListCaseImages("case-1")
		if err != nil || len(listed) != 1 {
			t.Fatalf("%s images %#v %v", dsn, listed, err)
		}
		edge := model.LineageEdge{
			ID: "lin-" + t.Name(), RootCaseID: "case-1", ParentCaseID: "case-1", ChildCaseID: "case-2",
			LinkID: "to-b", FromDomainID: "a", ToDomainID: "b", HopDepth: 1, Trigger: "approved", CreatedAt: img.ID,
		}
		if _, inserted, err := st.PutLineageEdge(edge); err != nil || !inserted {
			t.Fatalf("%s first edge inserted=%v %v", dsn, inserted, err)
		}
		dup := edge
		dup.ID = edge.ID + "-dup"
		dup.ChildCaseID = "case-3"
		got, inserted, err := st.PutLineageEdge(dup)
		if err != nil || inserted || got.ChildCaseID != "case-2" {
			t.Fatalf("%s idempotent edge %#v inserted=%v %v", dsn, got, inserted, err)
		}
		addon := model.InstalledAddon{ID: "addon-" + t.Name(), Name: "price-checks", Version: "1.0.0", Checksum: "abc", InstalledAt: "2026-01-01T00:00:00Z"}
		if err := st.PutAddon(addon); err != nil {
			t.Fatal(err)
		}
		if err := st.PutAddonPin(model.AddonPin{ID: "pin-" + t.Name(), DomainID: "dom", AddonName: addon.Name, Version: addon.Version, PinnedAt: addon.InstalledAt}); err != nil {
			t.Fatal(err)
		}
		if err := st.MigrateDownV7(); err != nil {
			t.Fatal(err)
		}
		_ = st.Close()
		st, err = store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		var version string
		if err := st.DB().QueryRow(`SELECT value FROM meta WHERE key = 'schema_version'`).Scan(&version); err != nil {
			t.Fatal(err)
		}
		if version != store.CurrentSchemaVersion {
			t.Fatalf("%s schema_version=%s after reopen", dsn, version)
		}
		_ = st.Close()
	}
}
