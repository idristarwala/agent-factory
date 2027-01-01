package engine

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestAReplyReplacesOnlyItsOwnAuthorsReport(t *testing.T) {
	f := openTrustFactory(t)
	d := defineTrustDomain(t, f, model.GovernanceHybrid, model.TrustLadderConfig{}, model.CriticConfig{})
	team := []model.SpecialistTemplate{{ID: "first-reader", Role: "reader", Prompt: "Read."}, {ID: "second-reader", Role: "reader", Prompt: "Read."}}
	policy := model.SpecialistPolicy{MaxSpecialists: 4, MaxTotalTokens: 10000, MaxCostUSD: 1, MaxConcurrency: 2}
	talk := &teamTalk{R: f.runtimeRunner(), C: model.Case{ID: "c1", DomainID: d.ID}, D: d, Policy: policy, Call: specialistCall{DryRun: true}, Left: 1,
		Budget: &specialistBudget{Policy: policy, Started: time.Now()}}
	before := []model.SpecialistRun{{Agent: "first-reader", Role: "reader", Finding: "one"}, {Agent: "second-reader", Role: "reader", Finding: "two"}}
	outputs, runs := talk.Settle(team, append([]model.SpecialistRun{}, before...), before, []model.TeamQuestion{{From: "coordinator", To: "second-reader", Question: "Sure?"}})
	if len(runs) != 3 || len(runs[2].Answers) != 1 {
		t.Fatalf("runs %+v", runs)
	}
	if outputs[0].Finding != "one" || outputs[1].ID != runs[2].ID {
		t.Fatalf("a reply replaced a teammate's report: %+v", outputs)
	}
}

func TestATeamsLimitsGrowWithTheCase(t *testing.T) {
	f := openTrustFactory(t)
	draft := stewardDraftDomain{ID: "long", Skill: "Read it.", Answers: []string{"yes", "no"}, Agents: []model.SpecialistTemplate{
		{ID: "reader", Role: "reader", Prompt: "Read."}, {ID: "checker", Role: "checker", Prompt: "Check.", After: []string{"reader"}}}}
	limits := func(chars int) model.SpecialistPolicy {
		in := BuildSwarmInput{Goal: "Read", MaxAgents: 4, Cases: []LabeledCase{{ID: "short", Input: map[string]any{"text": "x"}}, {ID: "long", Input: map[string]any{"text": strings.Repeat("x", chars)}}}}
		def, err := f.stewardDomain(in, draft, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		return def.SpecialistPolicy
	}
	if got := limits(300); got.MaxTotalTokens != 120000 || got.MaxWallTimeSeconds != 360 {
		t.Fatalf("a short case got %d tokens and %v seconds", got.MaxTotalTokens, got.MaxWallTimeSeconds)
	}
	if got := limits(60000); got.MaxTotalTokens < 600000 || got.MaxWallTimeSeconds < 1800 || got.MaxCostUSD != 2 {
		t.Fatalf("a long case got %+v", got)
	}
	if got := limits(6000000); got.MaxTotalTokens != maxCaseTokens || got.MaxWallTimeSeconds != maxCaseSeconds {
		t.Fatalf("an endless case got %d tokens and %v seconds", got.MaxTotalTokens, got.MaxWallTimeSeconds)
	}
}

func TestAnAgentLeftOutByALimitStaysOnRecord(t *testing.T) {
	f := openTrustFactory(t)
	d := defineTrustDomain(t, f, model.GovernanceHybrid, model.TrustLadderConfig{}, model.CriticConfig{})
	policy := model.SpecialistPolicy{MaxSpecialists: 4, MaxTotalTokens: 5, MaxCostUSD: 1, MaxConcurrency: 1}
	budget := &specialistBudget{Policy: policy, Started: time.Now()}
	team := []model.SpecialistTemplate{{ID: "first", Role: "first", Prompt: "Read."}, {ID: "second", Role: "second", Prompt: "Check.", After: []string{"first"}}}
	c := model.Case{ID: "c1", DomainID: d.ID}
	if err := f.Store.Put("case", c.ID, c); err != nil {
		t.Fatal(err)
	}
	// The first agent uses 8 tokens, which is more than the limit.
	outputs, runs, err := f.runTeam(c, d, providers.Request{}, nil, nil, team, policy, budget, specialistCall{DryRun: true})
	if err != nil || len(outputs) != 1 || len(runs) != 2 || runs[1].Agent != "second" || runs[1].Status != "budget_exhausted" {
		t.Fatalf("%v: outputs %+v runs %+v", err, outputs, runs)
	}
	if err := f.saveSpecialistTrace(c, model.SpecialistTrace{ID: "t1", CaseID: c.ID, DomainID: d.ID, Runs: runs}); err != nil {
		t.Fatal(err)
	}
	reports := f.teamReports(c.ID)
	if len(reports) != 2 || reports[0]["stopped"] != nil || reports[1]["stopped"] != "max_total_tokens" {
		t.Fatalf("the steward sees %v", reports)
	}
}

func TestALongReportReachesTheNextAgentWhole(t *testing.T) {
	report := model.SpecialistRun{Finding: strings.Repeat("x", 20000)}
	long, short := model.Case{Input: map[string]any{"text": strings.Repeat("y", 50000)}}, model.Case{Input: map[string]any{"text": "y"}}
	if text := reportText(report, reportRoom(long, nil)); strings.Contains(text, "cut short") {
		t.Fatal("a report on a long case was cut")
	}
	if text := reportText(report, reportRoom(short, nil)); !strings.Contains(text, "cut short") {
		t.Fatal("a report crowds out a short case")
	}
}

// wordless is a model that spends its reply reasoning unless told not to.
type wordless struct {
	quiet    bool
	requests []providers.Request
}

func (*wordless) Name() string { return "wordless" }

func (w *wordless) Complete(_ context.Context, req providers.Request) (providers.Response, error) {
	w.requests = append(w.requests, req)
	if !w.quiet && req.ReasoningEffort == "none" {
		return providers.Response{Text: `{"finding":"two boxes","reasons":["counted"]}`, Usage: providers.Usage{TotalTokens: 5}}, nil
	}
	return providers.Response{Truncated: true, FinishReason: "length", Usage: providers.Usage{TotalTokens: 5}}, nil
}

func TestAnAgentWithoutAReportIsAskedOnceMore(t *testing.T) {
	for _, quiet := range []bool{false, true} {
		f := openTrustFactory(t)
		d := defineTrustDomain(t, f, model.GovernanceHybrid, model.TrustLadderConfig{}, model.CriticConfig{})
		worker := &wordless{quiet: quiet}
		f.Roles.Worker = worker
		policy := model.SpecialistPolicy{MaxSpecialists: 1, MaxTurnsPerSpecialist: 2, MaxTotalTokens: 1000, MaxCostUSD: 1, MaxConcurrency: 1}
		spec := model.SpecialistTemplate{ID: "counter", Role: "counter", Prompt: "Count.", Reports: model.ReportsFinding}
		run := f.runSpecialist(model.Case{ID: "c1", DomainID: d.ID}, d, providers.Request{}, nil, nil, spec, policy, &specialistBudget{Policy: policy, Started: time.Now()}, specialistCall{})
		if quiet {
			if run.Status != "failed" || run.Detail != "the agent's reply was cut off before it reported" {
				t.Fatalf("an empty report went unnoticed: %+v", run)
			}
			continue
		}
		if run.Status != "completed" || run.Finding != "two boxes" || run.Usage.TotalTokens != 10 || len(worker.requests) != 2 {
			t.Fatalf("%d calls: %+v", len(worker.requests), run)
		}
	}
}

// plainCoordinator returns its plan as text, without the parsed form.
type plainCoordinator struct{ asked []string }

func (*plainCoordinator) Name() string { return "plain" }

func (p *plainCoordinator) Complete(_ context.Context, req providers.Request) (providers.Response, error) {
	p.asked = append(p.asked, req.Instructions)
	return providers.Response{Text: "Here is the plan:\n```json\n" + `{"specialists":[{"id":"counter","role":"counter","prompt":"Count the boxes."}]}` + "\n```"}, nil
}

func TestTheCoordinatorHearsWhyAnAgentFailed(t *testing.T) {
	f := openTrustFactory(t)
	d := defineTrustDomain(t, f, model.GovernanceHybrid, model.TrustLadderConfig{}, model.CriticConfig{})
	coordinator := &plainCoordinator{}
	f.Roles.Steward = coordinator
	budget := &specialistBudget{Policy: model.SpecialistPolicy{MaxSpecialists: 4, MaxTotalTokens: 1000, MaxCostUSD: 1}, Started: time.Now()}
	c := model.Case{ID: "c1", DomainID: d.ID}
	call := specialistCall{DryRun: true}

	planned := f.planSpecialists(c, d, providers.Request{}, nil, nil, budget, call)
	if len(planned) != 1 || planned[0].ID != "counter" {
		t.Fatalf("a plan written as text was dropped: %+v", planned)
	}
	outputs := []model.SpecialistRun{{Agent: "reader", Role: "reader", Status: "completed", Finding: "two boxes"}}
	runs := []model.SpecialistRun{{Agent: "reader", Role: "reader", Status: "completed", Finding: "an older reply"}, {Agent: "weigher", Role: "weigher", Status: "failed", Detail: "the scale tool timed out"}}
	added, _ := f.addSpecialists(c, d, providers.Request{}, []model.SpecialistTemplate{{ID: "reader", Role: "reader"}, {ID: "weigher", Role: "weigher"}}, withLostRuns(outputs, runs), budget, call)
	if len(added) != 1 || added[0].ID != "counter" {
		t.Fatalf("an agent asked for in text was dropped: %+v", added)
	}
	ask := coordinator.asked[len(coordinator.asked)-1]
	if !strings.Contains(ask, "the scale tool timed out") || !strings.Contains(ask, "two boxes") || strings.Contains(ask, "an older reply") {
		t.Fatalf("the coordinator was told: %s", ask)
	}
}
