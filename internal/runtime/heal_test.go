package runtime

import (
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestDetectLoopsIdenticalOscillatingAndError(t *testing.T) {
	same := []model.ToolTrace{
		{ToolName: "lookup", Arguments: map[string]any{"id": "1"}},
		{ToolName: "lookup", Arguments: map[string]any{"id": "1"}},
		{ToolName: "lookup", Arguments: map[string]any{"id": "1"}},
	}
	hit := DetectLoops(same, 6, 3)
	if hit == nil || hit.Kind != "identical" {
		t.Fatalf("identical=%#v", hit)
	}
	osc := []model.ToolTrace{
		{ToolName: "a", Arguments: map[string]any{"n": 1}},
		{ToolName: "b", Arguments: map[string]any{"n": 2}},
		{ToolName: "a", Arguments: map[string]any{"n": 1}},
		{ToolName: "b", Arguments: map[string]any{"n": 2}},
	}
	hit = DetectLoops(osc, 6, 3)
	if hit == nil || hit.Kind != "oscillating" {
		t.Fatalf("oscillating=%#v", hit)
	}
	errs := []model.ToolTrace{
		{ToolName: "flaky", IsError: true},
		{ToolName: "flaky", IsError: true},
		{ToolName: "flaky", IsError: true},
	}
	hit = DetectLoops(errs, 6, 3)
	if hit == nil || hit.Kind != "error" {
		t.Fatalf("error loop=%#v", hit)
	}
	if DetectLoops(same[:2], 6, 3) != nil {
		t.Fatal("short sequence should not trip")
	}
	msg := LoopBreakMessage(hit)
	if !strings.Contains(msg.Content, "DetectLoops") {
		t.Fatalf("nudge=%s", msg.Content)
	}
}

func TestRepairToolArgumentsJSONAndSchema(t *testing.T) {
	schema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"count": map[string]any{"type": "integer"},
			"ok":    map[string]any{"type": "boolean"},
			"query": map[string]any{"type": "object"},
		},
		"required": []any{"query"},
	}
	args, _, err := RepairToolArguments(`{"count":"3","ok":"true","query":{"q":"a"},}`, schema)
	if err != nil {
		t.Fatal(err)
	}
	if args["count"] != 3 && args["count"] != float64(3) {
		t.Fatalf("count=%#v", args["count"])
	}
	if args["ok"] != true {
		t.Fatalf("ok=%#v", args["ok"])
	}
	wrapped, _, err := RepairToolArguments(`{"q":"sku"}`, schema)
	if err != nil {
		t.Fatal(err)
	}
	inner, _ := wrapped["query"].(map[string]any)
	if inner["q"] != "sku" {
		t.Fatalf("wrapped=%#v", wrapped)
	}
	_, _, err = RepairToolArguments(`{"query":"nope"}`, schema)
	if err == nil || !strings.Contains(err.Error(), "schema validation failed") {
		t.Fatalf("expected schema error, got %v", err)
	}
}

func TestModelRefusalClassification(t *testing.T) {
	if !IsModelRefusal(providers.Response{Text: "I cannot assist with that request."}, nil) {
		t.Fatal("expected refusal")
	}
	if !IsModelRefusal(providers.Response{FinishReason: "content_filter"}, nil) {
		t.Fatal("expected content_filter refusal")
	}
	if !IsModelRefusal(providers.Response{}, nil) {
		t.Fatal("empty output should fall back")
	}
	if IsModelRefusal(providers.Response{Text: `{"answer":"complete"}`}, nil) {
		t.Fatal("normal answer is not a refusal")
	}
	if IsModelRefusal(providers.Response{}, &providers.ProviderError{Kind: providers.ErrAuth, Message: "nope"}) {
		t.Fatal("auth errors must not fall back")
	}
	if !IsModelRefusal(providers.Response{}, &providers.ProviderError{Kind: providers.ErrProvider, Message: "boom"}) {
		t.Fatal("provider errors should fall back")
	}
}

func TestWrapUpAtLimitsMessage(t *testing.T) {
	if ShouldWrapUp(0, 2, 2, model.TokenUsage{}, model.Domain{}) {
		t.Fatal("tiny caps should not wrap up before any work")
	}
	if !ShouldWrapUp(13, 15, 2, model.TokenUsage{}, model.Domain{}) {
		t.Fatal("expected wrap-up near max_tool_steps")
	}
	if !ShouldWrapUp(1, 15, 2, model.TokenUsage{TotalTokens: 9000}, model.Domain{SpecialistPolicy: model.SpecialistPolicy{MaxTotalTokens: 10000}}) {
		t.Fatal("expected wrap-up near token cap")
	}
	msg := WrapUpMessage(1, 20, 0.5)
	if !strings.Contains(msg.Content, "WrapUpAtLimits") || !strings.Contains(msg.Content, "evidence-backed") {
		t.Fatalf("wrap=%s", msg.Content)
	}
	budget := RemainingBudgetMessage(2, 10, 1)
	if !strings.Contains(budget.Content, "ReportRemainingBudget") {
		t.Fatalf("budget=%s", budget.Content)
	}
}
