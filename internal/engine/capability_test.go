package engine

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestComposeCapabilitiesMergesToolsAndInstructions(t *testing.T) {
	got := composeCapabilities([]model.Capability{
		{ID: "catalog", Instructions: "look up items", Tools: []string{"lookup"}, DeferLoading: true},
		{ID: "catalog", Instructions: "cite sku", Tools: []string{"lookup", "search"}, CompactionSurvival: model.CompactionSurvivalSpec{KeepLatestBy: "plan", Keys: []string{"active_plan"}}},
		{ID: "labels", Tools: []string{"read_label"}},
	})
	if len(got) != 2 {
		t.Fatalf("composed=%d", len(got))
	}
	if got[0].ID != "catalog" || !got[0].DeferLoading {
		t.Fatalf("catalog=%#v", got[0])
	}
	if !strings.Contains(got[0].Instructions, "look up items") || !strings.Contains(got[0].Instructions, "cite sku") {
		t.Fatalf("instructions=%q", got[0].Instructions)
	}
	if len(got[0].Tools) != 2 {
		t.Fatalf("tools=%v", got[0].Tools)
	}
	if got[0].CompactionSurvival.KeepLatestBy != "plan" {
		t.Fatalf("survival=%#v", got[0].CompactionSurvival)
	}
}

func TestLazyCapabilityLoadingHidesDeferredTools(t *testing.T) {
	d := model.Domain{Capabilities: []model.Capability{
		{ID: "core", Tools: []string{"lookup"}, InlineTools: []model.CapabilityTool{{Name: "lookup", ReadOnly: true, Result: "sku-1"}}},
		{ID: "rare", DeferLoading: true, Tools: []string{"rare_lookup"}, InlineTools: []model.CapabilityTool{{Name: "rare_lookup", ReadOnly: true, Result: "rare"}}},
	}}
	rt := newCapabilityRuntime(d, model.Case{ID: "c1", DomainID: "d1"})
	if !rt.loaded["core"] || rt.loaded["rare"] {
		t.Fatalf("loaded=%v", rt.loaded)
	}
	visible := namesOf(rt.inlineTools())
	if !containsName(visible, "lookup") || containsName(visible, "rare_lookup") {
		t.Fatalf("visible inline=%v", visible)
	}
	found := rt.search("rare")
	if len(found) != 1 || found[0]["id"] != "rare" {
		t.Fatalf("search=%v", found)
	}
	delta, err := rt.load("rare")
	if err != nil {
		t.Fatal(err)
	}
	if !containsName(delta.Added, "rare_lookup") {
		t.Fatalf("delta=%#v", delta)
	}
	visible = namesOf(rt.inlineTools())
	if !containsName(visible, "rare_lookup") {
		t.Fatalf("after load visible=%v", visible)
	}
}

func TestToolWithdrawalRefusesStaleCalls(t *testing.T) {
	d := model.Domain{Capabilities: []model.Capability{
		{ID: "phase1", InlineTools: []model.CapabilityTool{{Name: "discover", ReadOnly: true}}, WithdrawAfterTools: []string{"discover"}},
	}}
	rt := newCapabilityRuntime(d, model.Case{ID: "c1"})
	delta := rt.afterTool("discover")
	if !containsName(delta.Withdrawn, "discover") {
		t.Fatalf("withdrawn=%v", delta.Withdrawn)
	}
	if !rt.toolWithdrawn("discover") {
		t.Fatal("expected discover to be withdrawn")
	}
	if names := namesOf(rt.inlineTools()); containsName(names, "discover") {
		t.Fatalf("withdrawn tool still visible: %v", names)
	}
	f := openEngineFactory(t)
	trace := f.executeToolCall(liveContext(), model.Case{ID: "c1"}, d, rt.inlineTools(), providers.ToolCall{
		ID: "t1", Function: providers.ToolCallFunction{Name: "discover", Arguments: `{}`},
	}, 1, nil, rt)
	if !trace.IsError || !strings.Contains(fmtString(trace.Result), "withdrawn") {
		t.Fatalf("stale call=%#v", trace)
	}
}

func TestCompactionSurvivalReinjectsCriticalState(t *testing.T) {
	rt := newCapabilityRuntime(model.Domain{Capabilities: []model.Capability{{
		ID: "planner", CompactionSurvival: model.CompactionSurvivalSpec{KeepLatestBy: "active_plan", Keys: []string{"active_plan", "ownership_brief", "case_constraints"}},
	}}}, model.Case{ID: "c1", DomainID: "d1", Kind: "order", Members: []string{"o1"}})
	rt.recordSurvival("active_plan", "lookup then decide")
	rt.recordSurvival("ownership_brief", "worker owns answer")
	payload := rt.survivalPayload()
	if payload["active_plan"] != "lookup then decide" {
		t.Fatalf("payload=%v", payload)
	}
	messages := []model.ChatMessage{
		{Role: "system", Content: "stable prefix"},
		{Role: "user", Content: strings.Repeat("old turn ", 80)},
		{Role: "assistant", Content: strings.Repeat("tool chatter ", 80)},
		{Role: "user", Content: "latest"},
	}
	got := reinjectSurvival(messages, payload)
	found := false
	for _, msg := range got {
		if msg.Name == "compaction_survival" && strings.Contains(msg.Content, "lookup then decide") && strings.Contains(msg.Content, "case_constraints") {
			found = true
		}
	}
	if !found {
		t.Fatalf("survival missing: %#v", got)
	}
}

func openEngineFactory(t *testing.T) *Factory {
	t.Helper()
	f, err := Open(filepath.Join(t.TempDir(), "waveb.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func namesOf(tools []registeredTool) []string {
	var out []string
	for _, tool := range tools {
		out = append(out, tool.Name)
	}
	return out
}

func containsName(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}

func fmtString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(toJSON(v), "\n", " "), "  ", " "))
}

func toJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
