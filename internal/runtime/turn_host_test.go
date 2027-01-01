package runtime

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func TestRunTurnRefusesEmptyMessage(t *testing.T) {
	host := newFakeHost()
	host.cases["case-1"] = model.Case{ID: "case-1", DomainID: "dom", SnapshotID: "snap-1", Condition: model.CaseInProgress}
	host.domains["dom"] = model.Domain{ID: "dom"}
	_, err := New(host).RunTurn("case-1", "  ")
	if err == nil {
		t.Fatal("expected refusal")
	}
}

func TestDeferredKindDefaultsToHumanApproval(t *testing.T) {
	if deferredKind(map[string]any{}) != model.DeferredKindHumanApproval {
		t.Fatal("default kind")
	}
	if _, ok := IsDeferredPause(DeferredPause{Request: model.DeferredToolRequest{ID: "def-1"}}); !ok {
		t.Fatal("pause")
	}
}
