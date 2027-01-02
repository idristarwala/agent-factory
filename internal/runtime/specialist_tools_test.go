package runtime

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

// toolCaller asks for one tool every turn until it has used its tool turns, then
// reports. A negative limit means it never reports.
type toolCaller struct {
	tool      string
	toolTurns int
	requests  []providers.Request
}

func (*toolCaller) Name() string { return "tool-caller" }

func (p *toolCaller) Complete(ctx context.Context, req providers.Request) (providers.Response, error) {
	if err := ctx.Err(); err != nil {
		return providers.Response{}, err
	}
	p.requests = append(p.requests, req)
	if p.toolTurns < 0 || len(p.requests) <= p.toolTurns {
		return providers.Response{ToolCalls: []providers.ToolCall{{ID: "t1", Type: "function", Function: providers.ToolCallFunction{Name: p.tool, Arguments: "{}"}}}}, nil
	}
	return providers.Response{Text: `{"answer":"complete","reasons":["read"]}`}, nil
}

type specialistHost struct {
	*loopHost
	call  func(ctx context.Context) (any, error)
	gate  map[string]any
	calls int
}

type asOfKey struct{}

func (h *specialistHost) CallAddonHTTPTool(ctx context.Context, _ model.Domain, _ string, _ map[string]any) (any, error) {
	h.calls++
	if h.call != nil {
		return h.call(ctx)
	}
	return "row", nil
}

func (h *specialistHost) BlockToolAsOf(ctx context.Context, tool string) (bool, string) {
	if ctx.Value(asOfKey{}) == nil {
		return false, ""
	}
	return true, "tool " + tool + " cannot read live data"
}

func (h *specialistHost) DestructiveToolGate(context.Context, model.Case, model.Domain, string, map[string]any) (map[string]any, error) {
	return h.gate, nil
}

func runToolSpecialist(t *testing.T, worker *toolCaller, prepare func(*specialistHost), call SpecialistCall) (model.SpecialistRun, *specialistHost, *SpecialistBudget) {
	t.Helper()
	host := &specialistHost{loopHost: newLoopHost(t, worker)}
	host.tools = []RegisteredTool{{Name: "read_rows", ReadOnly: true, InputSchema: map[string]any{"type": "object"}}}
	if prepare != nil {
		prepare(host)
	}
	d := model.Domain{ID: "dom", CodeMode: model.CodeModeConfig{Enabled: true}}
	host.seedCase(t, d, model.Case{ID: "c1"})
	policy := model.SpecialistPolicy{MaxSpecialists: 2, MaxTurnsPerSpecialist: 3, MaxTotalTokens: 1000, MaxCostUSD: 1, MaxConcurrency: 1}
	budget := &SpecialistBudget{Policy: policy, Started: time.Now()}
	spec := model.SpecialistTemplate{ID: "reader", Role: "reader", Prompt: "Read."}
	run := New(host).RunSpecialist(model.Case{ID: "c1", DomainID: d.ID}, d, providers.Request{}, nil, nil, spec, policy, budget, call)
	return run, host, budget
}

func TestASpecialistsToolsObeyTheAsOfCutoff(t *testing.T) {
	ctx := context.WithValue(context.Background(), asOfKey{}, true)
	run, host, _ := runToolSpecialist(t, &toolCaller{tool: "read_rows", toolTurns: 1}, nil, SpecialistCall{Ctx: ctx})
	if host.calls != 0 || len(run.ToolTraces) != 1 || !run.ToolTraces[0].IsError {
		t.Fatalf("an as-of specialist read live data (%d calls): %+v", host.calls, run.ToolTraces)
	}
}

func TestCancellingTheCaseStopsASpecialistsTool(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	run, _, _ := runToolSpecialist(t, &toolCaller{tool: "read_rows", toolTurns: 1}, func(h *specialistHost) {
		h.call = func(ctx context.Context) (any, error) {
			cancel()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(5 * time.Second):
				return "late", nil
			}
		}
	}, SpecialistCall{Ctx: ctx})
	if len(run.ToolTraces) != 1 || !run.ToolTraces[0].IsError || run.Status != "failed" {
		t.Fatalf("the tool outlived the case: %+v", run)
	}
}

func TestASpecialistIsRefusedAToolThatNeedsApproval(t *testing.T) {
	worker := &toolCaller{tool: "read_rows", toolTurns: 1}
	run, host, _ := runToolSpecialist(t, worker, func(h *specialistHost) {
		h.gate = map[string]any{"deferred": true, "kind": model.DeferredKindHumanApproval}
	}, SpecialistCall{})
	if host.calls != 0 || len(run.ToolTraces) != 1 || !run.ToolTraces[0].IsError || run.Status != "completed" {
		t.Fatalf("calls %d, run %+v", host.calls, run)
	}
	last := worker.requests[1].Messages
	if got := last[len(last)-1].Content; !strings.Contains(got, "needs approval and was not run") {
		t.Fatalf("the specialist was told %q", got)
	}
}

func TestAScriptIsRefusedAToolThatNeedsApproval(t *testing.T) {
	host := &specialistHost{loopHost: newLoopHost(t, nil), gate: map[string]any{"deferred": true}}
	d := model.Domain{ID: "dom", CodeMode: model.CodeModeConfig{Enabled: true}}
	tools := []RegisteredTool{{Name: "read_rows", ReadOnly: true, InputSchema: map[string]any{"type": "object"}}}
	got, err := New(host).RunCodeMode(context.Background(), model.Case{ID: "c1"}, d, tools, "result = call(\"read_rows\", {})", 1, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "needs approval") {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestASpecialistThatOnlyCallsToolsRunsOutOfTurns(t *testing.T) {
	run, _, budget := runToolSpecialist(t, &toolCaller{tool: "read_rows", toolTurns: -1}, nil, SpecialistCall{})
	if run.Status != "budget_exhausted" || run.Detail != "max_turns_per_specialist" || run.Turns != 3 {
		t.Fatalf("status %q detail %q turns %d", run.Status, run.Detail, run.Turns)
	}
	if _, _, _, exhausted, reason, _ := budget.snapshot(); exhausted {
		t.Fatalf("one agent's turn limit stopped the team: %s", reason)
	}
}
