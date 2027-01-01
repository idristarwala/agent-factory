package store_test

import (
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

func TestSchemaV17RetailAndSubmissionTables(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		version, err := st.SchemaVersion()
		if err != nil || version != store.CurrentSchemaVersion {
			t.Fatalf("schema %s %v", version, err)
		}
		run := model.BusinessValueRun{ID: "bv-1", DatasetID: "m5", Method: "oracle", Currency: "USD", Modeled: true, CreatedAt: "2026-01-01T00:00:00.000000000Z"}
		if err := st.PutBusinessValueRun(run); err != nil {
			t.Fatal(err)
		}
		got, err := st.GetBusinessValueRun("bv-1")
		if err != nil || got == nil || got.DatasetID != "m5" {
			t.Fatalf("run %#v %v", got, err)
		}
		sub := model.PublicSubmission{ID: "sub-1", Benchmark: "tsb-ad", Status: "local", CreatedAt: run.CreatedAt, UpdatedAt: run.CreatedAt}
		if err := st.PutPublicSubmission(sub); err != nil {
			t.Fatal(err)
		}
		pack := model.ChallengePackRecord{ID: "ch-1", Name: "example", Status: "accepted", CreatedAt: run.CreatedAt, UpdatedAt: run.CreatedAt}
		if err := st.PutChallengePack(pack); err != nil {
			t.Fatal(err)
		}
		if err := st.Rollback(16); err != nil {
			t.Fatal(err)
		}
		if err := st.Migrate(); err != nil {
			t.Fatal(err)
		}
		_ = st.Close()
	}
}

func TestWave17TenantIsolation(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "tenant17.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	a := st.For(store.WithTenant(nil, "tenant-a"))
	b := st.For(store.WithTenant(nil, "tenant-b"))
	rec := model.PublicSubmission{ID: "shared", Benchmark: "m5-style", Status: "local", CreatedAt: "2026-01-01T00:00:00.000000000Z", UpdatedAt: "2026-01-01T00:00:00.000000000Z"}
	if err := a.PutPublicSubmission(rec); err != nil {
		t.Fatal(err)
	}
	got, err := b.GetPublicSubmission("shared")
	if err != nil {
		t.Fatal(err)
	}
	if got != nil {
		t.Fatalf("tenant b saw tenant a submission: %#v", got)
	}
	rows, err := b.ListPublicSubmissions("")
	if err != nil || len(rows) != 0 {
		t.Fatalf("tenant leak %#v %v", rows, err)
	}
}
