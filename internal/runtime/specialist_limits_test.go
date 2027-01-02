package runtime

import (
	"context"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

// meteredCaller calls a tool every turn and reports what each turn used.
type meteredCaller struct {
	toolCaller
	usage providers.Usage
	slow  time.Duration
}

func (p *meteredCaller) Complete(ctx context.Context, req providers.Request) (providers.Response, error) {
	time.Sleep(p.slow)
	resp, err := p.toolCaller.Complete(ctx, req)
	resp.Usage = p.usage
	return resp, err
}

type pricedHost struct{ *specialistHost }

func (pricedHost) UsageCostFor(_ model.Domain, usage providers.Usage, _ float64, _ providers.Provider) float64 {
	return float64(usage.TotalTokens) / 1000
}

func runLimited(t *testing.T, worker *meteredCaller, spec model.SpecialistTemplate) (model.SpecialistRun, *SpecialistBudget) {
	t.Helper()
	host := pricedHost{&specialistHost{loopHost: newLoopHost(t, worker)}}
	host.tools = []RegisteredTool{{Name: "read_rows", ReadOnly: true, InputSchema: map[string]any{"type": "object"}}}
	d := model.Domain{ID: "dom"}
	host.seedCase(t, d, model.Case{ID: "c1"})
	policy := model.SpecialistPolicy{MaxSpecialists: 2, MaxTurnsPerSpecialist: 3, MaxTotalTokens: 100000, MaxCostUSD: 100, MaxConcurrency: 1}
	budget := &SpecialistBudget{Policy: policy, Started: time.Now()}
	spec.ID, spec.Role, spec.Prompt = "reader", "reader", "Read."
	return New(host).RunSpecialist(model.Case{ID: "c1", DomainID: d.ID}, d, providers.Request{}, nil, nil, spec, policy, budget, SpecialistCall{}), budget
}

func TestAnAgentStopsAtItsOwnLimit(t *testing.T) {
	for name, limits := range map[string]model.SpecialistLimits{
		"agent_max_tokens":    {MaxTurns: 9, MaxTokens: 200},
		"agent_max_cost_usd":  {MaxTurns: 9, MaxCostUSD: 0.2},
		"agent_max_wall_time": {MaxTurns: 9, MaxWallTimeSeconds: 0.05},
	} {
		worker := &meteredCaller{toolCaller: toolCaller{tool: "read_rows", toolTurns: -1}, usage: providers.Usage{TotalTokens: 100}, slow: 30 * time.Millisecond}
		run, budget := runLimited(t, worker, model.SpecialistTemplate{Limits: &limits})
		if run.Status != "budget_exhausted" || run.Detail != name || run.Turns != 2 {
			t.Errorf("%s: %s %s after %d turns", name, run.Status, run.Detail, run.Turns)
		}
		if _, _, _, exhausted, _, _ := budget.snapshot(); exhausted {
			t.Errorf("%s: one agent's limit ended the whole team", name)
		}
	}
}

func TestAWokenAgentGoesOnFromWhatItUsed(t *testing.T) {
	worker := &meteredCaller{toolCaller: toolCaller{}, usage: providers.Usage{PromptTokens: 90, CompletionTokens: 10}}
	host := pricedHost{&specialistHost{loopHost: newLoopHost(t, worker)}}
	d := model.Domain{ID: "dom"}
	host.seedCase(t, d, model.Case{ID: "c1"})
	policy := model.SpecialistPolicy{MaxSpecialists: 2, MaxTurnsPerSpecialist: 3, MaxTotalTokens: 100000, MaxCostUSD: 100}
	budget := &SpecialistBudget{Policy: policy, Started: time.Now()}
	spec := model.SpecialistTemplate{ID: "reader", Role: "reader", Limits: &model.SpecialistLimits{MaxTokens: 100}}
	for i, want := range []string{"completed", "budget_exhausted"} {
		if run := New(host).RunSpecialist(model.Case{ID: "c1", DomainID: d.ID}, d, providers.Request{}, nil, nil, spec, policy, budget, SpecialistCall{}); run.Status != want {
			t.Fatalf("run %d: %s %s", i+1, run.Status, run.Detail)
		}
	}
}

func TestAnAgentsOwnTurnsReplaceTheTeams(t *testing.T) {
	for turns, want := range map[int]int{0: 3, 2: 2, 6: 6} {
		worker := &meteredCaller{toolCaller: toolCaller{tool: "read_rows", toolTurns: turns + 5}}
		run, _ := runLimited(t, worker, model.SpecialistTemplate{Limits: &model.SpecialistLimits{MaxTurns: turns}})
		if run.Turns != want || worker.requests[want-1].Tools != nil {
			t.Errorf("limit %d: %d turns, and the last one offered %v", turns, run.Turns, worker.requests[want-1].Tools)
		}
	}
}

func TestPermissionsNarrowAnAgentsTools(t *testing.T) {
	for _, tc := range []struct {
		permissions []string
		offered     int
	}{{nil, 1}, {[]string{model.PermissionRead}, 1}, {[]string{model.PermissionWeb}, 0}} {
		worker := &meteredCaller{toolCaller: toolCaller{tool: "read_rows"}}
		runLimited(t, worker, model.SpecialistTemplate{Permissions: tc.permissions})
		if got := len(worker.requests[0].Tools); got != tc.offered {
			t.Errorf("permissions %v: %d tools", tc.permissions, got)
		}
	}
}
