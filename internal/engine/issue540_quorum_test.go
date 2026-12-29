package engine

import (
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestQuorumFirstApprovalReturnsPending(t *testing.T) {
	f, err := Open(filepath.Join(t.TempDir(), "quorum.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	owner := model.Person{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "decide"}}
	expert := model.Person{ID: "expert-1", Name: "Expert", Authorities: []string{"expert", "decide"}}
	d, _, err := f.Define(DefineInput{
		DomainID: "quorum-domain", Goal: "approve", CaseDefinition: "item",
		AllowedAnswers: []string{"ok"}, SpendingLimit: 10, HMax: 0.1, ExpertTimeLimit: 5,
		Authorities: map[string][]string{"owner": {"decide"}, "expert": {"decide"}},
		People:      []model.Person{owner, expert}, Skill: "x",
	})
	if err != nil {
		t.Fatal(err)
	}
	auto := false
	c, err := f.AdmitCase(AdmitOptions{DomainID: d.ID, ItemID: "item-1", AutoAdvance: &auto})
	if err != nil {
		t.Fatal(err)
	}
	req := model.DeferredToolRequest{
		ID: "def-quorum-1", CaseID: c.ID, Kind: model.DeferredKindQuorum, Status: model.DeferredPending,
		ToolName: "write_row", Request: map[string]any{},
	}
	if err := f.Store.PutDeferred(req); err != nil {
		t.Fatal(err)
	}
	first, err := f.ResolveDeferred(req.ID, owner.ID, model.DeferredToolResult{Approved: true, Output: map[string]any{"approved": true}})
	if err != nil {
		t.Fatalf("first quorum approval should stay pending: %v", err)
	}
	if first.Reply != "pending_second_approval" || first.Stopped != "deferred" {
		t.Fatalf("first=%#v", first)
	}
}
