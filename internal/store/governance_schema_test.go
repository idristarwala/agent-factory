package store_test

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

func TestWave1GovernanceSchemaUpDownAndPins(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		pin := model.DecisionPin{
			ID: "pin-" + t.Name() + dsn[len(dsn)-4:], DomainID: "dom", SubjectID: "item-1", Field: "answer",
			Value: "incomplete", Reason: "human", ActorID: "owner-1", CreatedAt: "2026-01-01T00:00:00Z", Active: true,
		}
		if err := st.PutPin(pin); err != nil {
			t.Fatal(err)
		}
		got, err := st.ActivePin("dom", "item-1", "answer")
		if err != nil || got == nil || got.Value != "incomplete" {
			t.Fatalf("%s active pin %#v %v", dsn, got, err)
		}
		dup := pin
		dup.ID = pin.ID + "-dup"
		if err := st.PutPin(dup); err == nil {
			t.Fatalf("%s second active pin for the same field must fail", dsn)
		}
		if err := st.MigrateDownV5(); err != nil {
			t.Fatalf("%s down: %v", dsn, err)
		}
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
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
