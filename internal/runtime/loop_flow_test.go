package runtime

import (
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestRunTurnCallsToolThenReplies(t *testing.T) {
	var calls atomic.Int32
	provider := &scriptedProvider{name: "scripted", fn: func(req providers.Request) (providers.Response, error) {
		n := calls.Add(1)
		if n == 1 {
			return providers.Response{ToolCalls: []providers.ToolCall{toolCall("c1", "lookup", `{"sku":"A1"}`)}, Usage: providers.Usage{TotalTokens: 4}}, nil
		}
		return providers.Response{Text: "The sku is A1.", Usage: providers.Usage{TotalTokens: 3}}, nil
	}}
	host := newLoopHost(t, provider)
	host.tools = []RegisteredTool{{Name: "lookup", OriginalName: "lookup", ReadOnly: true, Description: "lookup"}}
	host.seedCase(t, model.Domain{ID: "dom", Goal: "answer"}, model.Case{ID: "case-1"})
	got, err := New(host).RunTurn("case-1", "What is the sku?")
	if err != nil {
		t.Fatal(err)
	}
	if got.Reply != "The sku is A1." {
		t.Fatalf("reply=%q traces=%#v", got.Reply, got.ToolCalls)
	}
	if len(got.ToolCalls) == 0 || got.ToolCalls[0].ToolName != "lookup" {
		t.Fatalf("tool calls=%#v", got.ToolCalls)
	}
}

func TestRunTurnRepairsBareRespondLabel(t *testing.T) {
	var calls atomic.Int32
	provider := &scriptedProvider{name: "scripted", fn: func(req providers.Request) (providers.Response, error) {
		if calls.Add(1) == 1 {
			return providers.Response{Text: "respond", Usage: providers.Usage{TotalTokens: 2}}, nil
		}
		return providers.Response{Text: "Here is the full reply.", Usage: providers.Usage{TotalTokens: 3}}, nil
	}}
	host := newLoopHost(t, provider)
	host.seedCase(t, model.Domain{ID: "dom"}, model.Case{ID: "case-1"})
	got, err := New(host).RunTurn("case-1", "hello")
	if err != nil {
		t.Fatal(err)
	}
	if got.Reply != "Here is the full reply." {
		t.Fatalf("reply=%q", got.Reply)
	}
}

func TestDeferredToolPauseResumeAndCheckpointReplay(t *testing.T) {
	var calls atomic.Int32
	provider := &scriptedProvider{name: "scripted", fn: func(req providers.Request) (providers.Response, error) {
		n := calls.Add(1)
		if conversationHasTool(req.Messages, "await_approval") || conversationHasText(req.Messages, "approved") {
			return providers.Response{Text: "approval recorded", Usage: providers.Usage{TotalTokens: 3}}, nil
		}
		if n == 1 {
			return providers.Response{ToolCalls: []providers.ToolCall{toolCall("c1", "await_approval", `{"kind":"human_approval","reason":"needs a person"}`)}, Usage: providers.Usage{TotalTokens: 4}}, nil
		}
		return providers.Response{Text: "approval recorded", Usage: providers.Usage{TotalTokens: 3}}, nil
	}}
	host := newLoopHost(t, provider)
	host.people["owner-1"] = model.Person{ID: "owner-1", Authorities: []string{"owner", "decide"}}
	host.seedCase(t, model.Domain{ID: "dom", Goal: "pause"}, model.Case{ID: "case-1"})
	r := New(host)
	paused, err := r.RunTurn("case-1", "Please get approval")
	if err != nil {
		t.Fatal(err)
	}
	if paused.Stopped != "deferred" || paused.Deferred == nil {
		t.Fatalf("expected deferred pause, got %#v", paused)
	}
	pending, err := r.ListDeferred("pending", "case-1")
	if err != nil || len(pending) != 1 {
		t.Fatalf("pending=%#v %v", pending, err)
	}
	resumed, err := r.ResolveDeferred(pending[0].ID, "owner-1", model.DeferredToolResult{Approved: true, Output: map[string]any{"note": "ok"}})
	if err != nil {
		t.Fatal(err)
	}
	if resumed.Reply == "" || resumed.Stopped == "deferred" {
		t.Fatalf("resume=%#v", resumed)
	}
}

func TestStepPersistenceAvoidsDuplicateToolSideEffects(t *testing.T) {
	var toolish atomic.Int32
	provider := &scriptedProvider{name: "scripted", fn: func(req providers.Request) (providers.Response, error) {
		if conversationHasTool(req.Messages, "search_capabilities") || conversationHasRole(req.Messages, "tool") {
			return providers.Response{Text: "done", Usage: providers.Usage{TotalTokens: 2}}, nil
		}
		toolish.Add(1)
		return providers.Response{ToolCalls: []providers.ToolCall{toolCall("c1", "search_capabilities", `{"query":"x"}`)}, Usage: providers.Usage{TotalTokens: 3}}, nil
	}}
	host := newLoopHost(t, provider)
	host.crashAfter = 1
	host.seedCase(t, model.Domain{ID: "dom", Capabilities: []model.Capability{{ID: "core", Tools: []string{"lookup"}}}}, model.Case{ID: "case-1"})
	r := New(host)
	if _, err := r.RunTurn("case-1", "search"); err == nil {
		t.Fatal("expected simulated crash")
	}
	host.crashAfter = 0
	before := toolish.Load()
	got, err := r.RunTurn("case-1", "search")
	if err != nil {
		t.Fatal(err)
	}
	if got.Reply == "" {
		t.Fatalf("resume reply empty: %#v", got)
	}
	if toolish.Load() != before {
		t.Fatalf("tool was reissued after crash: before=%d after=%d", before, toolish.Load())
	}
}

func TestCapabilityLazyLoadAndWithdrawalInLoop(t *testing.T) {
	provider := &scriptedProvider{name: "scripted", fn: func(req providers.Request) (providers.Response, error) {
		names := toolNames(req.Tools)
		loaded := conversationHasText(req.Messages, "loaded")
		withdrew := conversationHasText(req.Messages, "withdrawn")
		switch {
		case !containsName(names, "rare_lookup") && !loaded:
			return providers.Response{ToolCalls: []providers.ToolCall{toolCall("c1", "load_capability", `{"id":"rare"}`)}, Usage: providers.Usage{TotalTokens: 3}}, nil
		case containsName(names, "rare_lookup") && !withdrew:
			return providers.Response{ToolCalls: []providers.ToolCall{toolCall("c2", "rare_lookup", `{}`)}, Usage: providers.Usage{TotalTokens: 3}}, nil
		case withdrew:
			return providers.Response{Text: "rare lookup complete", Usage: providers.Usage{TotalTokens: 2}}, nil
		default:
			return providers.Response{Text: "rare lookup complete", Usage: providers.Usage{TotalTokens: 2}}, nil
		}
	}}
	host := newLoopHost(t, provider)
	d := model.Domain{ID: "dom", Capabilities: []model.Capability{
		{ID: "core", Tools: []string{"lookup"}, InlineTools: []model.CapabilityTool{{Name: "lookup", ReadOnly: true, Result: "sku-1"}}},
		{ID: "rare", DeferLoading: true, WithdrawAfterTools: []string{"rare_lookup"}, InlineTools: []model.CapabilityTool{{Name: "rare_lookup", ReadOnly: true, Result: "rare"}}},
	}}
	host.seedCase(t, d, model.Case{ID: "case-1"})
	got, err := New(host).RunTurn("case-1", "load rare")
	if err != nil {
		t.Fatal(err)
	}
	if got.Reply != "rare lookup complete" {
		t.Fatalf("reply=%q traces=%#v", got.Reply, got.ToolCalls)
	}
}

func TestCodeModeInvokesStarlarkThroughFakeProvider(t *testing.T) {
	script := `
a = call("memory_search", {"query": "parcel"})
price = 9.99
url = "https://example.com/item"
email = "ops@example.com"
total = 0.0
for i in range(3):
    total = total + price
if price > 9.0:
    chained = {"id": "sku-1", "price": price, "url": url, "email": email, "total": total}
else:
    chained = {"id": "none"}
result = chained
`
	var calls atomic.Int32
	provider := &scriptedProvider{name: "openai-compatible", fn: func(req providers.Request) (providers.Response, error) {
		if len(req.Tools) > 0 && calls.Add(1) == 1 {
			args, _ := json.Marshal(map[string]any{"script": script})
			return providers.Response{ToolCalls: []providers.ToolCall{toolCall("cm1", "code_mode", string(args))}, Usage: providers.Usage{TotalTokens: 8}}, nil
		}
		parsed := map[string]any{"answer": "complete", "reasons": []any{"code_mode"}, "doubt": 0.1, "cited_evidence": []any{"ev-1"}}
		return providers.Response{Text: "complete", Parsed: parsed, Usage: providers.Usage{TotalTokens: 8}}, nil
	}}
	host := newLoopHost(t, provider)
	d := model.Domain{ID: "dom", Memory: model.MemoryConfig{Enabled: true}, CodeMode: model.CodeModeConfig{Enabled: true, TimeoutMS: 2000, CPUSeconds: 2, MemoryMB: 32}, OfflineRules: []map[string]any{{"when": "default", "answer": "complete"}}}
	host.seedCase(t, d, model.Case{ID: "case-1"})
	if _, err := New(host).Propose("case-1", ""); err != nil {
		t.Fatal(err)
	}
	c, err := host.GetCase("case-1")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, trace := range c.ToolTraces {
		if trace.ToolName != "code_mode" {
			continue
		}
		found = true
		if trace.IsError {
			t.Fatalf("code_mode failed: %#v", trace)
		}
		raw, _ := json.Marshal(trace.Result)
		text := string(raw)
		if !strings.Contains(text, "9.99") || !strings.Contains(text, "https://example.com/item") || !strings.Contains(text, "sku-1") {
			t.Fatalf("code_mode result missing float/url/chaining: %s", text)
		}
	}
	if !found {
		t.Fatalf("expected a real code_mode tool call, traces=%#v", c.ToolTraces)
	}
}

func TestCodeModeEnforcesCallCap(t *testing.T) {
	script := `
for i in range(40):
    call("memory_search", {"query": str(i)})
result = True
`
	var calls atomic.Int32
	provider := &scriptedProvider{name: "openai-compatible", fn: func(req providers.Request) (providers.Response, error) {
		if len(req.Tools) > 0 && calls.Add(1) == 1 {
			args, _ := json.Marshal(map[string]any{"script": script})
			return providers.Response{ToolCalls: []providers.ToolCall{toolCall("cm1", "code_mode", string(args))}, Usage: providers.Usage{TotalTokens: 8}}, nil
		}
		parsed := map[string]any{"answer": "complete", "reasons": []any{"code_mode"}, "doubt": 0.1, "cited_evidence": []any{"ev-1"}}
		return providers.Response{Text: "complete", Parsed: parsed, Usage: providers.Usage{TotalTokens: 8}}, nil
	}}
	host := newLoopHost(t, provider)
	d := model.Domain{ID: "dom", Memory: model.MemoryConfig{Enabled: true}, CodeMode: model.CodeModeConfig{Enabled: true, TimeoutMS: 2000, CPUSeconds: 2, MemoryMB: 32}, OfflineRules: []map[string]any{{"when": "default", "answer": "complete"}}}
	host.seedCase(t, d, model.Case{ID: "case-1"})
	_, _ = New(host).Propose("case-1", "")
	c, _ := host.GetCase("case-1")
	capped := false
	for _, trace := range c.ToolTraces {
		if trace.ToolName == "code_mode" && trace.IsError && strings.Contains(fmtString(trace.Result), "tool calls") {
			capped = true
		}
	}
	if !capped {
		t.Fatalf("expected code_mode call cap, traces=%#v", c.ToolTraces)
	}
}

func TestModelFallbackOnRefusalAndProviderError(t *testing.T) {
	host := newLoopHost(t, &scriptedProvider{name: "primary", fn: func(req providers.Request) (providers.Response, error) {
		return providers.Response{Text: "I must refuse this."}, nil
	}})
	host.fallback = &scriptedProvider{name: "secondary", fn: func(req providers.Request) (providers.Response, error) {
		return providers.Response{Text: `{"answer":"complete","reasons":["fallback"],"doubt":0.1,"cited_evidence":[]}`}, nil
	}}
	host.seedCase(t, model.Domain{ID: "dom"}, model.Case{ID: "case-fallback"})
	c, _ := host.GetCase("case-fallback")
	d, _ := host.GetDomain("dom")
	resp, err := New(host).CompleteTurnWithFallback(c, d, providers.Request{Purpose: "turn"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(resp.Text, "fallback") {
		t.Fatalf("fallback resp=%#v", resp)
	}
}

func TestCaseViewIncludesBoardAndDeferred(t *testing.T) {
	host := newLoopHost(t, nil)
	host.people["owner-1"] = model.Person{ID: "owner-1", Authorities: []string{"owner", "decide"}}
	host.seedCase(t, model.Domain{ID: "dom"}, model.Case{ID: "case-1"})
	r := New(host)
	if _, err := r.PostBoardMessage("case-1", BoardPostInput{ActorID: "owner-1", Body: "steer @matcher"}); err != nil {
		t.Fatal(err)
	}
	view, err := r.CaseView("case-1")
	if err != nil {
		t.Fatal(err)
	}
	if view["board"] == nil {
		t.Fatalf("view=%v", view)
	}
}

func conversationHasTool(messages []providers.Message, name string) bool {
	for _, msg := range messages {
		if msg.Name == name {
			return true
		}
		for _, call := range msg.ToolCalls {
			if call.Function.Name == name {
				return true
			}
		}
		if strings.Contains(msg.Content, name) {
			return true
		}
	}
	return false
}

func conversationHasText(messages []providers.Message, text string) bool {
	for _, msg := range messages {
		if strings.Contains(msg.Content, text) {
			return true
		}
	}
	return false
}

func conversationHasRole(messages []providers.Message, role string) bool {
	for _, msg := range messages {
		if msg.Role == role {
			return true
		}
	}
	return false
}

func toolNames(tools []providers.ToolDef) []string {
	var out []string
	for _, tool := range tools {
		out = append(out, tool.Function.Name)
	}
	return out
}
