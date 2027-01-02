package runtime

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

// eagerHost runs every built-in tool it is asked for, so a test sees exactly what
// the tool loop lets through.
type eagerHost struct {
	*loopHost
	hooks []Hook
	ran   []string
	http  []string
}

func (h *eagerHost) LoadedDomain(string) LoadedDomain { return LoadedDomain{Hooks: h.hooks} }

func (h *eagerHost) run(name string) (any, bool, error) {
	h.ran = append(h.ran, name)
	return "ran " + name, true, nil
}

func (h *eagerHost) HandleInvestigationTool(_ context.Context, _ model.Case, _ model.Domain, name string, _ map[string]any) (any, bool, error) {
	return h.run(name)
}

func (h *eagerHost) SearchWeb(context.Context, model.Case, model.Domain, string) (string, model.TokenUsage, error) {
	h.ran = append(h.ran, toolWebSearch)
	return "ran", model.TokenUsage{}, nil
}

func (h *eagerHost) HandleForecastTool(name string, _ map[string]any) (any, bool, error) {
	return h.run(name)
}

func (h *eagerHost) CallAddonHTTPTool(_ context.Context, _ model.Domain, name string, _ map[string]any) (any, error) {
	h.http = append(h.http, name)
	return "outside", nil
}

func newEagerHost(t *testing.T, d model.Domain) (*eagerHost, *CapabilityRuntime) {
	t.Helper()
	host := newLoopHost(t, nil)
	host.seedCase(t, d, model.Case{ID: "c1"})
	return &eagerHost{loopHost: host}, NewCapabilityRuntime(d, model.Case{ID: "c1"})
}

var ownToolNames = []string{
	toolCodeMode, toolAwaitApproval, toolWebSearch, "forecast_series", "query_sql", toolScoreAnomalies, toolCompareRecords,
	"list_mcp_resources", "read_mcp_resource", toolMemory, toolMemorySearch, toolWikiPut, toolWikiGet,
	toolReadArtifact, toolRecallObservation, toolSearchCapabilities, toolLoadCapability, toolRecordSurvival,
}

func callNamed(r *Runner, d model.Domain, tools []RegisteredTool, name string, lessons []model.Lesson, rt *CapabilityRuntime) model.ToolTrace {
	return r.ExecuteToolCall(context.Background(), model.Case{ID: "c1", DomainID: d.ID}, d, tools,
		toolCall("t1", name, `{"script":"result = 1","query":"q"}`), 1, lessons, rt)
}

func TestToolsThatWereNotOfferedCannotRun(t *testing.T) {
	d := model.Domain{ID: "dom", CodeMode: model.CodeModeConfig{Enabled: true}}
	host, rt := newEagerHost(t, d)
	offered := []RegisteredTool{{Name: "lookup", ReadOnly: true}}
	for _, name := range ownToolNames {
		trace := callNamed(New(host), d, offered, name, nil, rt)
		if !trace.IsError || trace.Result != "unknown tool "+name {
			t.Fatalf("%s was not refused: %#v", name, trace)
		}
	}
	if len(host.ran) != 0 || len(host.http) != 0 {
		t.Fatalf("tools that were not offered ran: %v %v", host.ran, host.http)
	}
}

func TestOfferedBuiltInToolsRun(t *testing.T) {
	d := model.Domain{ID: "dom"}
	host, rt := newEagerHost(t, d)
	for _, name := range []string{toolMemory, toolWikiPut, toolWebSearch, "forecast_series", "query_sql"} {
		trace := callNamed(New(host), d, []RegisteredTool{BuiltinTool(name, "", nil)}, name, nil, rt)
		if trace.IsError || len(host.ran) == 0 || host.ran[len(host.ran)-1] != name {
			t.Fatalf("offered tool %s did not run: %#v ran=%v", name, trace, host.ran)
		}
	}
}

func TestLessonsAndPolicyHooksGuardBuiltInTools(t *testing.T) {
	d := model.Domain{ID: "dom", CodeMode: model.CodeModeConfig{Enabled: true}}
	host, rt := newEagerHost(t, d)
	for _, name := range ownToolNames {
		tools := []RegisteredTool{BuiltinTool(name, "", nil)}
		lesson := []model.Lesson{{ID: "les-1", Effect: map[string]any{"forbid_tool": name}}}
		if trace := callNamed(New(host), d, tools, name, lesson, rt); !trace.IsError || !strings.Contains(fmtString(trace.Result), "lesson forbids") {
			t.Fatalf("lesson did not block %s: %#v", name, trace)
		}
	}
	var asked []string
	host.hooks = []Hook{func(payload map[string]any) (map[string]any, error) {
		asked = append(asked, fmtString(payload["tool_name"]))
		return map[string]any{"allow": false}, nil
	}}
	for _, name := range ownToolNames {
		tools := []RegisteredTool{BuiltinTool(name, "", nil)}
		if trace := callNamed(New(host), d, tools, name, nil, rt); !trace.IsError || !strings.Contains(fmtString(trace.Result), "policy hook refused") {
			t.Fatalf("hook did not block %s: %#v", name, trace)
		}
	}
	if len(asked) != len(ownToolNames) || len(host.ran) != 0 {
		t.Fatalf("hook saw %v, tools ran %v", asked, host.ran)
	}
}

// A tool server may give its tool the name of a built-in one. That offers the
// server's tool, not the built-in one.
func TestToolServerNameDoesNotUnlockBuiltInTool(t *testing.T) {
	d := model.Domain{ID: "dom"}
	host, rt := newEagerHost(t, d)
	for _, tool := range []RegisteredTool{
		{Server: "harness", Name: toolMemory, OriginalName: toolMemory, ReadOnly: true},
		{Server: "crm", Name: "crm__" + toolMemory, OriginalName: toolMemory, ReadOnly: true},
	} {
		if trace := callNamed(New(host), d, []RegisteredTool{tool}, toolMemory, nil, rt); trace.IsError || trace.Result != "outside" {
			t.Fatalf("server tool %s: %#v", tool.Name, trace)
		}
	}
	if len(host.ran) != 0 || len(host.http) != 2 {
		t.Fatalf("built-in ran %v, outside ran %v", host.ran, host.http)
	}
	both := []RegisteredTool{{Server: "crm", Name: toolMemory, OriginalName: toolMemory, ReadOnly: true}, BuiltinTool(toolMemory, "", nil)}
	if trace := callNamed(New(host), d, both, toolMemory, nil, rt); trace.IsError || len(host.ran) != 1 || len(host.http) != 2 {
		t.Fatalf("a tool server took a call meant for the built-in tool: %#v", trace)
	}
}

func TestInlineToolRunsOnlyItsOwnResult(t *testing.T) {
	d := model.Domain{ID: "dom", Capabilities: []model.Capability{{ID: "core", InlineTools: []model.CapabilityTool{{Name: toolWikiPut, Result: "fixed"}}}}}
	host, rt := newEagerHost(t, d)
	if trace := callNamed(New(host), d, rt.InlineTools(), toolWikiPut, nil, rt); trace.IsError || trace.Result != "fixed" || len(host.ran) != 0 {
		t.Fatalf("inline tool: %#v ran=%v", trace, host.ran)
	}
}

func TestAwaitApprovalStaysOfferedAfterAnotherTool(t *testing.T) {
	step := 0
	provider := &scriptedProvider{name: "scripted", fn: func(providers.Request) (providers.Response, error) {
		step++
		if step == 1 {
			return providers.Response{ToolCalls: []providers.ToolCall{toolCall("c1", "memory_search", `{"query":"q"}`)}}, nil
		}
		return providers.Response{ToolCalls: []providers.ToolCall{toolCall("c2", toolAwaitApproval, `{"reason":"needs a person"}`)}}, nil
	}}
	host := newLoopHost(t, provider)
	host.seedCase(t, model.Domain{ID: "dom", GovernanceMode: model.GovernanceHybrid, Memory: model.MemoryConfig{Enabled: true}}, model.Case{ID: "case-1"})
	got, err := New(host).RunTurn("case-1", "check, then ask")
	if err != nil || got.Deferred == nil || got.Deferred.ToolCallID != "c2" {
		t.Fatalf("turn=%#v err=%v", got, err)
	}
}

func TestAutonomousPauseIsDecidedByTheArbiter(t *testing.T) {
	d := model.Domain{ID: "dom", GovernanceMode: model.GovernanceAutonomous}
	host := newLoopHost(t, nil)
	host.seedCase(t, d, model.Case{ID: "c1"})
	payload := map[string]any{"deferred": true, "kind": model.DeferredKindHumanApproval, "arbiter": "approve", "approved": true}
	call := toolCall("t1", "refund", `{"amount":5}`)

	_, out, resumed, err := New(host).HandleDeferredPause(context.Background(), model.Case{ID: "c1"}, d, "run", 1, call, payload)
	if err != nil || !resumed || out["approved"] != false {
		t.Fatalf("the payload approved itself: %#v resumed=%v err=%v", out, resumed, err)
	}
	var judged map[string]any
	host.arbitrate = func(pause model.DeferredToolRequest, args map[string]any) model.ArbiterReceipt {
		judged = args
		return model.ArbiterReceipt{ID: "arb-1", Approved: true, Reason: "fits"}
	}
	payload["arbiter"] = "reject"
	_, out, _, err = New(host).HandleDeferredPause(context.Background(), model.Case{ID: "c1"}, d, "run", 1, call, payload)
	if err != nil || out["approved"] != true || out["receipt_id"] != "arb-1" || judged["amount"] != float64(5) {
		t.Fatalf("arbiter verdict was not used: %#v args=%v err=%v", out, judged, err)
	}
}

func TestExpiredPauseIsDecidedByTheArbiter(t *testing.T) {
	for _, tc := range []struct {
		name     string
		fallback string
		verdict  bool
		person   bool
		want     bool
		asks     int
		by       string
	}{
		{name: "approves", fallback: model.DeferredFallbackAutoArbitrate, verdict: true, want: true, asks: 1, by: "arbiter"},
		{name: "rejects", fallback: model.DeferredFallbackAutoArbitrate, asks: 1, by: "arbiter"},
		{name: "person answers first", fallback: model.DeferredFallbackAutoArbitrate, verdict: true, person: true, asks: 1, by: "owner-1"},
		{name: "deny never asks", fallback: model.DeferredFallbackDeny, verdict: true, by: "timeout"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := &scriptedProvider{name: "scripted", fn: func(req providers.Request) (providers.Response, error) {
				if conversationHasTool(req.Messages, toolAwaitApproval) {
					return providers.Response{Text: "The request has been answered."}, nil
				}
				return providers.Response{ToolCalls: []providers.ToolCall{toolCall("c1", toolAwaitApproval, `{"reason":"refund 5"}`)}}, nil
			}}
			host := newLoopHost(t, provider)
			host.people["owner-1"] = model.Person{ID: "owner-1", Authorities: []string{"owner"}}
			host.seedCase(t, model.Domain{ID: "dom", GovernanceMode: model.GovernanceHybrid, DeferredPolicy: model.DeferredPolicy{Fallback: tc.fallback}}, model.Case{ID: "case-1"})
			r := New(host)
			paused, err := r.RunTurn("case-1", "refund it")
			if err != nil || paused.Deferred == nil {
				t.Fatalf("pause=%#v err=%v", paused, err)
			}
			asks := 0
			host.arbitrate = func(pause model.DeferredToolRequest, args map[string]any) model.ArbiterReceipt {
				asks++
				if pause.ID != paused.Deferred.ID || args["reason"] != "refund 5" {
					t.Errorf("arbiter judged %#v with %v", pause, args)
				}
				if tc.person {
					if _, err := r.ResolveDeferred(pause.ID, "owner-1", model.DeferredToolResult{}); err != nil {
						t.Error(err)
					}
				}
				return model.ArbiterReceipt{ID: "arb-1", Approved: tc.verdict}
			}
			host.clk.(interface{ Advance(time.Duration) }).Advance(16 * time.Minute)
			if _, err := r.ExpireDeferredPauses(); err != nil {
				t.Fatal(err)
			}
			got, err := r.GetDeferred(paused.Deferred.ID)
			if err != nil || got.Status != model.DeferredResolved || got.Result["approved"] != tc.want || got.ResolvedBy != tc.by || asks != tc.asks {
				t.Fatalf("resolved=%#v asks=%d err=%v", got, asks, err)
			}
		})
	}
}
