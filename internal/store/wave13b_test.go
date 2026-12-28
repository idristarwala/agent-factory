package store_test

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

func TestSchemaV12StreamsDeferredAndCheckpoints(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		var version string
		if err := st.DB().QueryRow(`SELECT value FROM meta WHERE key = 'schema_version'`).Scan(&version); err != nil {
			t.Fatal(err)
		}
		if version != store.CurrentSchemaVersion {
			t.Fatalf("%s schema_version=%s", dsn, version)
		}
		streamID := "events-" + t.Name()
		created, fresh, err := st.CreateStream(streamID, "application/json", "2026-01-01T00:00:00.000000000Z", false, nil)
		if err != nil || created == nil || !fresh {
			t.Fatalf("%s create: %#v %v %v", dsn, created, fresh, err)
		}
		appended, err := st.AppendStream(streamID, []byte(`{"kind":"admit"}`), model.StreamAppend{
			ProducerID: "worker-1", Epoch: 0, Seq: 0, HasProducer: true, At: "2026-01-01T00:00:01.000000000Z",
		})
		if err != nil || appended.Duplicate {
			t.Fatalf("%s append: %#v %v", dsn, appended, err)
		}
		dup, err := st.AppendStream(streamID, []byte(`{"kind":"admit"}`), model.StreamAppend{
			ProducerID: "worker-1", Epoch: 0, Seq: 0, HasProducer: true,
		})
		if err != nil || !dup.Duplicate {
			t.Fatalf("%s dedup: %#v %v", dsn, dup, err)
		}
		msgs, err := st.ListStreamMessages(streamID, 0, 10)
		if err != nil || len(msgs) != 1 {
			t.Fatalf("%s messages=%#v %v", dsn, msgs, err)
		}
		if err := st.PutDeferred(model.DeferredToolRequest{
			ID: "def-" + t.Name(), CaseID: "case-1", RunID: "run-1", Turn: 1, ToolName: "await_approval",
			Kind: model.DeferredKindHumanApproval, Status: model.DeferredPending, Request: map[string]any{"reason": "review"},
			CreatedAt: "2026-01-01T00:00:00.000000000Z",
		}); err != nil {
			t.Fatal(err)
		}
		pending, err := st.PendingDeferredForCase("case-1")
		if err != nil || pending == nil || pending.Kind != model.DeferredKindHumanApproval {
			t.Fatalf("%s deferred=%#v %v", dsn, pending, err)
		}
		if err := st.PutCheckpoint(model.StepCheckpoint{
			ID: "cp-" + t.Name(), CaseID: "case-1", RunID: "run-1", Turn: 1, Step: 1, Kind: "tool",
			Status: "completed", Payload: map[string]any{"tool_name": "lookup"}, CreatedAt: "2026-01-01T00:00:00.000000000Z",
		}); err != nil {
			t.Fatal(err)
		}
		got, err := st.GetCheckpoint("case-1", "run-1", 1, 1, "tool")
		if err != nil || got == nil || got.Payload["tool_name"] != "lookup" {
			t.Fatalf("%s checkpoint=%#v %v", dsn, got, err)
		}
		if err := st.MigrateDownV12(); err != nil {
			t.Fatalf("%s down: %v", dsn, err)
		}
		_ = st.Close()
		st, err = store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.DB().QueryRow(`SELECT value FROM meta WHERE key = 'schema_version'`).Scan(&version); err != nil {
			t.Fatal(err)
		}
		if version != store.CurrentSchemaVersion {
			t.Fatalf("%s schema_version=%s after reopen", dsn, version)
		}
		_ = st.Close()
	}
}
