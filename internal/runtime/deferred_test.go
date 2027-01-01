package runtime

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func TestDeferredPauseAndParse(t *testing.T) {
	pause := DeferredPause{Request: model.DeferredToolRequest{ID: "def-1"}}
	got, ok := IsDeferredPause(pause)
	if !ok || got.Request.ID != "def-1" {
		t.Fatalf("pause=%#v ok=%v", got, ok)
	}
	payload, ok := ParseDeferredResult(map[string]any{"deferred": true, "kind": "human_approval"})
	if !ok || payload["kind"] != "human_approval" {
		t.Fatalf("payload=%v ok=%v", payload, ok)
	}
	if _, ok := ParseDeferredResult(`{"deferred_kind":"quorum"}`); !ok {
		t.Fatal("string payload")
	}
}
