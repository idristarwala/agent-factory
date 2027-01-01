package runtime

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestRepairChatToolPairingInsertsMissingResults(t *testing.T) {
	messages := []model.ChatMessage{
		{Role: "assistant", ToolCalls: []model.ChatToolCall{{ID: "c1", Function: model.ChatToolCallFunction{Name: "lookup"}}}},
		{Role: "user", Content: "next"},
	}
	got := repairChatToolPairing(messages)
	if len(got) < 3 {
		t.Fatalf("paired=%d", len(got))
	}
	found := false
	for _, msg := range got {
		if msg.Role == "tool" && msg.ToolCallID == "c1" {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing tool result: %#v", got)
	}
}

func TestNormalizeSpecialistPolicyDefaults(t *testing.T) {
	got := NormalizeSpecialistPolicy(model.SpecialistPolicy{})
	if got.MaxSpecialists != defaultMaxSpecialists || got.MaxConcurrency != defaultMaxSpecialists {
		t.Fatalf("policy=%+v", got)
	}
	if casePolicy(model.Domain{UnlimitedSpending: true}).MaxCostUSD != model.NoLimitUSD {
		t.Fatal("unlimited spending should lift the case cost cap")
	}
}

func TestComposeAndSearchCapabilities(t *testing.T) {
	got := composeCapabilities([]model.Capability{
		{ID: "catalog", Instructions: "look up", Tools: []string{"lookup"}, DeferLoading: true},
		{ID: "catalog", Instructions: "cite sku", Tools: []string{"search"}},
	})
	if len(got) != 1 || len(got[0].Tools) != 2 {
		t.Fatalf("composed=%#v", got)
	}
	rt := NewCapabilityRuntime(model.Domain{Capabilities: []model.Capability{
		{ID: "core", Tools: []string{"lookup"}, InlineTools: []model.CapabilityTool{{Name: "lookup", ReadOnly: true, Result: "ok"}}},
		{ID: "rare", DeferLoading: true, Tools: []string{"rare_lookup"}, InlineTools: []model.CapabilityTool{{Name: "rare_lookup", ReadOnly: true, Result: "rare"}}},
	}}, model.Case{ID: "c1"})
	if !rt.Loaded["core"] || rt.Loaded["rare"] {
		t.Fatalf("loaded=%v", rt.Loaded)
	}
	found := rt.Search("rare")
	if len(found) != 1 || found[0]["id"] != "rare" {
		t.Fatalf("search=%v", found)
	}
}

func TestCheckpointRoundTripKeepsUsage(t *testing.T) {
	resp := providers.Response{Text: "ok", Usage: providers.Usage{TotalTokens: 4, AdjustUSD: 0.02}}
	got := ResponseFromCheckpoint(CheckpointFromResponse(resp))
	if got.Usage.TotalTokens != 4 || got.Usage.AdjustUSD != 0.02 {
		t.Fatalf("usage=%+v", got.Usage)
	}
	trace := TraceFromCheckpoint(CheckpointFromTrace(model.ToolTrace{ToolName: "lookup", Usage: &model.TokenUsage{AdjustUSD: 0.04}}), 1, providers.ToolCall{})
	if trace.ToolName != "lookup" && (trace.Usage == nil || trace.Usage.AdjustUSD != 0.04) {
		t.Fatalf("trace=%+v", trace)
	}
}

func TestProposalHelpersAndDeferredParse(t *testing.T) {
	if !proposalIncomplete(map[string]any{"answer": "yes"}) {
		t.Fatal("missing reasons should be incomplete")
	}
	if parsedAnswer(map[string]any{"answer_kind": "cannot_answer"}) != "cannot_answer" {
		t.Fatal("cannot_answer")
	}
	if _, ok := ParseDeferredResult(map[string]any{"deferred": true, "kind": "human_approval"}); !ok {
		t.Fatal("deferred payload")
	}
	if deferredKind(map[string]any{"kind": model.DeferredKindQuorum}) != model.DeferredKindQuorum {
		t.Fatal("quorum kind")
	}
}

func TestToolLoopHelpers(t *testing.T) {
	tools := []RegisteredTool{{Name: "lookup", OriginalName: "lookup", ReadOnly: true}}
	if _, ok := FindTool(tools, "lookup"); !ok {
		t.Fatal("find")
	}
	if len(ToolDefs(tools)) != 1 {
		t.Fatal("defs")
	}
	if maxToolSteps(model.Domain{MaxToolSteps: 3}, LoadedDomain{}) != 3 {
		t.Fatal("steps")
	}
	usage := addUsage(model.TokenUsage{TotalTokens: 2}, model.TokenUsage{TotalTokens: 3})
	if usage.TotalTokens != 5 {
		t.Fatalf("usage=%+v", usage)
	}
	if !domainHasFields(model.Domain{AnswerFields: []model.AnswerField{{Name: "sku"}}}) {
		t.Fatal("fields")
	}
	if forecastToolsEnabled(model.Domain{PatternVocab: model.PatternVocab{Tasks: []string{"forecasting"}}}) != true {
		t.Fatal("forecast tools")
	}
}

func TestSwarmPolicyAndOwnership(t *testing.T) {
	policy := NormalizeSwarmPolicy(model.SwarmPolicy{}, model.SpecialistPolicy{MaxSpecialists: 2})
	if policy.MaxBoardRounds <= 0 {
		t.Fatalf("swarm=%+v", policy)
	}
	if err := ValidateSpecialistOwnership([]model.SpecialistTemplate{{ID: "a", Owns: []string{"x"}}, {ID: "b", Owns: []string{"x"}}}); err == nil {
		t.Fatal("overlapping owns should fail")
	}
	if !CriticEnabled(NormalizeSwarmDiscovery(model.SwarmPolicy{})) {
		t.Fatal("critic should default on")
	}
}

func TestReportAndContributionHelpers(t *testing.T) {
	run := model.SpecialistRun{Finding: "two boxes", Status: "completed"}
	if ReportText(run, 20) == "" {
		t.Fatal("report")
	}
	if RunContribution(run) == nil {
		t.Fatal("contribution")
	}
	if ToolResultText(map[string]any{"ok": true}) == "" {
		t.Fatal("tool text")
	}
	if StringifyToolResult("blocked") != "blocked" {
		t.Fatal("stringify")
	}
}
