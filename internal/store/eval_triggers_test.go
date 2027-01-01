package store_test

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

func TestWave2SchemaEvalAndTriggerIdempotency(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		run := model.EvalRun{ID: "eval-1-" + t.Name(), DomainID: "dom", Mode: "offline", Scorecard: map[string]any{"total_cases": 1}, CreatedAt: "2026-01-01T00:00:00Z"}
		if err := st.PutEvalRun(run); err != nil {
			t.Fatal(err)
		}
		listed, err := st.ListEvalRuns("dom")
		if err != nil || len(listed) == 0 {
			t.Fatalf("%s eval runs %#v %v", dsn, listed, err)
		}
		tr := model.InboundTrigger{ID: "trg-" + t.Name(), DomainID: "dom", Kind: "webhook", Enabled: true, Secret: "s3cret", CreatedAt: run.CreatedAt, UpdatedAt: run.CreatedAt}
		if err := st.PutTrigger(tr); err != nil {
			t.Fatal(err)
		}
		got, err := st.GetTrigger(tr.ID)
		if err != nil || got == nil || got.Secret != "s3cret" {
			t.Fatalf("%s trigger %#v %v", dsn, got, err)
		}
		first, inserted, err := st.PutTriggerRun(model.TriggerRun{ID: "run-a-" + t.Name(), TriggerID: tr.ID, DomainID: "dom", IdempotencyKey: "k1", Status: "accepted", CaseID: "case-1", CreatedAt: run.CreatedAt})
		if err != nil || !inserted {
			t.Fatalf("%s first run %#v inserted=%v %v", dsn, first, inserted, err)
		}
		second, inserted, err := st.PutTriggerRun(model.TriggerRun{ID: "run-b-" + t.Name(), TriggerID: tr.ID, DomainID: "dom", IdempotencyKey: "k1", Status: "accepted", CaseID: "case-2", CreatedAt: run.CreatedAt})
		if err != nil || inserted || second.CaseID != "case-1" {
			t.Fatalf("%s duplicate run %#v inserted=%v %v", dsn, second, inserted, err)
		}
		if err := st.MigrateDownV6(); err != nil {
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
