package runtime

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestProposeRepairsMissingCitations(t *testing.T) {
	var calls int
	provider := &scriptedProvider{name: "scripted", fn: func(req providers.Request) (providers.Response, error) {
		calls++
		if calls == 1 {
			parsed := map[string]any{"answer": "complete", "reasons": []any{"guess"}, "doubt": 0.2, "cited_evidence": []any{"missing"}}
			return providers.Response{Text: "complete", Parsed: parsed, Usage: providers.Usage{TotalTokens: 4}}, nil
		}
		parsed := map[string]any{"answer": "complete", "reasons": []any{"repaired"}, "doubt": 0.1, "cited_evidence": []any{"ev-1"}}
		return providers.Response{Text: "complete", Parsed: parsed, Usage: providers.Usage{TotalTokens: 4}}, nil
	}}
	host := newLoopHost(t, provider)
	host.seedCase(t, model.Domain{ID: "dom", OfflineRules: nil}, model.Case{ID: "case-1"})
	prop, err := New(host).Propose("case-1", "")
	if err != nil {
		t.Fatal(err)
	}
	if prop.Answer != "complete" || len(prop.CitedEvidence) == 0 || prop.CitedEvidence[0] != "ev-1" {
		t.Fatalf("proposal=%+v calls=%d", prop, calls)
	}
}

func TestProposeRefusesDisallowedAnswer(t *testing.T) {
	provider := &scriptedProvider{name: "scripted", fn: func(req providers.Request) (providers.Response, error) {
		parsed := map[string]any{"answer": "maybe", "reasons": []any{"no"}, "doubt": 0.1, "cited_evidence": []any{"ev-1"}}
		return providers.Response{Text: "maybe", Parsed: parsed}, nil
	}}
	host := newLoopHost(t, provider)
	host.seedCase(t, model.Domain{ID: "dom", AllowedAnswers: []string{"complete", "incomplete"}}, model.Case{ID: "case-1"})
	if _, err := New(host).Propose("case-1", ""); err == nil {
		t.Fatal("expected refusal")
	}
}

func TestColdVerifierConfirmAndReject(t *testing.T) {
	host := newLoopHost(t, providers.NewOffline())
	d := model.Domain{ID: "dom", Arbiter: model.ArbiterConfig{ColdVerifier: true, MaxContestRounds: 2}, OfflineRules: []map[string]any{{"when": "default", "answer": "complete"}}}
	host.seedCase(t, d, model.Case{ID: "case-1"})
	prop, err := New(host).Propose("case-1", "")
	if err != nil {
		t.Fatal(err)
	}
	if prop.ColdVerifierVerdict != "confirm" {
		t.Fatalf("verdict=%s claims=%#v", prop.ColdVerifierVerdict, prop.ColdVerifierClaims)
	}

	host2 := newLoopHost(t, providers.NewOffline())
	d2 := model.Domain{ID: "dom", Arbiter: model.ArbiterConfig{ColdVerifier: true, OfflineVerdict: "reject", MaxContestRounds: 1}, OfflineRules: []map[string]any{{"when": "default", "answer": "complete"}}}
	host2.seedCase(t, d2, model.Case{ID: "case-1"})
	rejected, err := New(host2).Propose("case-1", "")
	if err != nil {
		t.Fatal(err)
	}
	if rejected.ColdVerifierVerdict != "reject" || !rejected.Flagged {
		t.Fatalf("rejected=%#v", rejected)
	}
}

func TestAdversarialVerifierApproveReviseAndMaxRounds(t *testing.T) {
	host := newLoopHost(t, providers.NewOffline())
	d := model.Domain{ID: "dom", AdversarialVerifier: model.AdversarialVerifier{Enabled: true, MaxVerifierRounds: 2, OfflineVerdict: "approve"}, OfflineRules: []map[string]any{{"when": "default", "answer": "complete"}}}
	host.seedCase(t, d, model.Case{ID: "case-1"})
	prop, err := New(host).Propose("case-1", "")
	if err != nil {
		t.Fatal(err)
	}
	if prop.VerifierVerdict != model.VerifierApprove {
		t.Fatalf("verdict=%s", prop.VerifierVerdict)
	}

	host2 := newLoopHost(t, providers.NewOffline())
	d2 := model.Domain{ID: "dom", AdversarialVerifier: model.AdversarialVerifier{Enabled: true, MaxVerifierRounds: 1, OfflineVerdict: "reject"}, OfflineRules: []map[string]any{{"when": "default", "answer": "complete"}}}
	host2.seedCase(t, d2, model.Case{ID: "case-1"})
	rejected, err := New(host2).Propose("case-1", "")
	if err != nil {
		t.Fatal(err)
	}
	if rejected.VerifierVerdict != "escalated" && rejected.VerifierVerdict != model.VerifierReject {
		t.Fatalf("rejected=%#v", rejected)
	}
}

func TestSpecialistTeamProposeParksUnmentionedAgents(t *testing.T) {
	require := false
	host := newLoopHost(t, providers.NewOffline())
	d := model.Domain{
		ID: "dom", TeamMode: model.TeamSpecialists,
		SpecialistPolicy: model.SpecialistPolicy{RequireBaselineGate: &require, MaxSpecialists: 2, Synthesize: "majority"},
		Specialists: []model.SpecialistTemplate{
			{ID: "matcher", Role: "matcher", Prompt: "match", OfflineAnswer: "complete"},
			{ID: "policy-check", Role: "policy-check", Prompt: "policy", OfflineAnswer: "incomplete"},
		},
		SwarmPolicy:  model.SwarmPolicy{MaxBoardRounds: 16, MaxCaseTokens: 16000},
		OfflineRules: []map[string]any{{"when": "default", "answer": "complete"}},
	}
	host.people["owner-1"] = model.Person{ID: "owner-1", Authorities: []string{"owner", "decide", "policy"}}
	host.seedCase(t, d, model.Case{ID: "case-1"})
	r := New(host)
	if _, err := r.Propose("case-1", ""); err != nil {
		t.Fatal(err)
	}
	view, err := r.CaseBoardView("case-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Messages) == 0 {
		t.Fatal("expected board messages")
	}
	if _, err := r.PostBoardMessage("case-1", BoardPostInput{ActorID: "owner-1", Kind: model.BoardKindSteer, Body: "please wake @policy-check"}); err != nil {
		t.Fatal(err)
	}
	woke, err := r.CaseBoardView("case-1")
	if err != nil {
		t.Fatal(err)
	}
	awake := false
	for _, entry := range woke.Roster {
		if (entry.ID == "policy-check" || entry.Role == "policy-check") && !entry.Parked {
			awake = true
		}
	}
	if !awake {
		t.Fatalf("mention should wake idle specialist: %#v", woke.Roster)
	}
}

func TestBoardRoundAndTokenCaps(t *testing.T) {
	host := newLoopHost(t, nil)
	host.people["owner-1"] = model.Person{ID: "owner-1", Authorities: []string{"owner", "decide"}}
	host.seedCase(t, model.Domain{ID: "dom", SwarmPolicy: model.SwarmPolicy{MaxBoardRounds: 1, MaxCaseTokens: 4}}, model.Case{ID: "case-1"})
	r := New(host)
	if _, err := r.PostBoardMessage("case-1", BoardPostInput{ActorID: "owner-1", Body: "first steer"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.PostBoardMessage("case-1", BoardPostInput{ActorID: "owner-1", Body: "second steer"}); err == nil {
		t.Fatal("second post should hit max_board_rounds")
	}
}

func TestBoardRBAC(t *testing.T) {
	host := newLoopHost(t, nil)
	host.people["viewer-1"] = model.Person{ID: "viewer-1", Authorities: []string{"viewer"}}
	host.people["clerk-1"] = model.Person{ID: "clerk-1", Authorities: []string{"clerk", "decide"}}
	host.seedCase(t, model.Domain{ID: "dom"}, model.Case{ID: "case-1"})
	r := New(host)
	if _, err := r.PostBoardMessage("case-1", BoardPostInput{ActorID: "viewer-1", Body: "nope"}); err == nil {
		t.Fatal("viewer should not post")
	}
	if _, err := r.PostBoardMessage("case-1", BoardPostInput{ActorID: "clerk-1", Body: "clerk steer @matcher"}); err != nil {
		t.Fatal(err)
	}
}

func TestAReplyReplacesOnlyItsOwnAuthorsReport(t *testing.T) {
	host := newLoopHost(t, providers.NewOffline())
	d := model.Domain{ID: "dom"}
	host.seedCase(t, d, model.Case{ID: "c1"})
	team := []model.SpecialistTemplate{{ID: "first-reader", Role: "reader", Prompt: "Read."}, {ID: "second-reader", Role: "reader", Prompt: "Read."}}
	policy := model.SpecialistPolicy{MaxSpecialists: 4, MaxTotalTokens: 10000, MaxCostUSD: 1, MaxConcurrency: 2}
	talk := &TeamTalk{R: New(host), C: model.Case{ID: "c1", DomainID: d.ID}, D: d, Policy: policy, Call: SpecialistCall{DryRun: true}, Left: 1,
		Budget: &SpecialistBudget{Policy: policy, Started: time.Now()}}
	before := []model.SpecialistRun{{Agent: "first-reader", Role: "reader", Finding: "one"}, {Agent: "second-reader", Role: "reader", Finding: "two"}}
	outputs, runs := talk.Settle(team, append([]model.SpecialistRun{}, before...), before, []model.TeamQuestion{{From: "coordinator", To: "second-reader", Question: "Sure?"}})
	if len(runs) != 3 || len(runs[2].Answers) != 1 {
		t.Fatalf("runs %+v", runs)
	}
	if outputs[0].Finding != "one" || outputs[1].ID != runs[2].ID {
		t.Fatalf("a reply replaced a teammate's report: %+v", outputs)
	}
}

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
		worker := &wordless{quiet: quiet}
		host := newLoopHost(t, worker)
		d := model.Domain{ID: "dom"}
		host.seedCase(t, d, model.Case{ID: "c1"})
		policy := model.SpecialistPolicy{MaxSpecialists: 1, MaxTurnsPerSpecialist: 2, MaxTotalTokens: 1000, MaxCostUSD: 1, MaxConcurrency: 1}
		spec := model.SpecialistTemplate{ID: "counter", Role: "counter", Prompt: "Count.", Reports: model.ReportsFinding}
		run := New(host).RunSpecialist(model.Case{ID: "c1", DomainID: d.ID}, d, providers.Request{}, nil, nil, spec, policy, &SpecialistBudget{Policy: policy, Started: time.Now()}, SpecialistCall{})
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

type plainCoordinator struct{ asked []string }

func (*plainCoordinator) Name() string { return "plain" }

func (p *plainCoordinator) Complete(_ context.Context, req providers.Request) (providers.Response, error) {
	p.asked = append(p.asked, req.Instructions)
	return providers.Response{Text: "Here is the plan:\n```json\n" + `{"specialists":[{"id":"counter","role":"counter","prompt":"Count the boxes."}]}` + "\n```"}, nil
}

func TestTheCoordinatorHearsWhyAnAgentFailed(t *testing.T) {
	coordinator := &plainCoordinator{}
	host := newLoopHost(t, providers.NewOffline())
	host.roles.Steward = coordinator
	d := model.Domain{ID: "dom"}
	host.seedCase(t, d, model.Case{ID: "c1"})
	r := New(host)
	budget := &SpecialistBudget{Policy: model.SpecialistPolicy{MaxSpecialists: 4, MaxTotalTokens: 1000, MaxCostUSD: 1}, Started: time.Now()}
	c := model.Case{ID: "c1", DomainID: d.ID}
	call := SpecialistCall{DryRun: true}

	planned := r.PlanSpecialists(c, d, providers.Request{}, nil, nil, budget, call)
	if len(planned) != 1 || planned[0].ID != "counter" {
		t.Fatalf("a plan written as text was dropped: %+v", planned)
	}
	outputs := []model.SpecialistRun{{Agent: "reader", Role: "reader", Status: "completed", Finding: "two boxes"}}
	runs := []model.SpecialistRun{{Agent: "reader", Role: "reader", Status: "completed", Finding: "an older reply"}, {Agent: "weigher", Role: "weigher", Status: "failed", Detail: "the scale tool timed out"}}
	added, _ := r.AddSpecialists(c, d, providers.Request{}, []model.SpecialistTemplate{{ID: "reader", Role: "reader"}, {ID: "weigher", Role: "weigher"}}, WithLostRuns(outputs, runs), budget, call)
	if len(added) != 1 || added[0].ID != "counter" {
		t.Fatalf("an agent asked for in text was dropped: %+v", added)
	}
	ask := coordinator.asked[len(coordinator.asked)-1]
	if !strings.Contains(ask, "the scale tool timed out") || !strings.Contains(ask, "two boxes") || strings.Contains(ask, "an older reply") {
		t.Fatalf("the coordinator was told: %s", ask)
	}
}

func TestAnAgentLeftOutByALimitStaysOnRecord(t *testing.T) {
	host := newLoopHost(t, providers.NewOffline())
	d := model.Domain{ID: "dom"}
	c := model.Case{ID: "c1", DomainID: d.ID}
	host.seedCase(t, d, c)
	policy := model.SpecialistPolicy{MaxSpecialists: 4, MaxTotalTokens: 5, MaxCostUSD: 1, MaxConcurrency: 1}
	budget := &SpecialistBudget{Policy: policy, Started: time.Now()}
	team := []model.SpecialistTemplate{{ID: "first", Role: "first", Prompt: "Read."}, {ID: "second", Role: "second", Prompt: "Check.", After: []string{"first"}}}
	outputs, runs, err := New(host).RunTeam(c, d, providers.Request{}, nil, nil, team, policy, budget, SpecialistCall{DryRun: true})
	if err != nil || len(outputs) != 1 || len(runs) != 2 || runs[1].Agent != "second" || runs[1].Status != "budget_exhausted" {
		t.Fatalf("%v: outputs %+v runs %+v", err, outputs, runs)
	}
}

func TestBaselineGatePromoteAndDisableSpecialists(t *testing.T) {
	host := newLoopHost(t, providers.NewOffline())
	host.people["owner-1"] = model.Person{ID: "owner-1", Authorities: []string{"owner", "policy"}}
	d := model.Domain{ID: "dom", CurrentConfigurationID: "cfg", Specialists: []model.SpecialistTemplate{{ID: "reader", Role: "reader", OfflineAnswer: "complete"}}, OfflineRules: []map[string]any{{"when": "default", "answer": "complete"}}, SpecialistPolicy: model.SpecialistPolicy{MinHeldOutCases: 1, MinAccuracyDelta: -1}}
	c := model.Case{ID: "case-1", DomainID: "dom", SnapshotID: "snap-1"}
	host.seedCase(t, d, c)
	host.truth["case-1"] = "complete"
	r := New(host)
	gate, err := r.EvaluateBaselineGate("dom", "owner-1", []string{"case-1"})
	if err != nil {
		t.Fatal(err)
	}
	if gate.CaseCount == 0 {
		t.Fatalf("gate=%+v", gate)
	}
	if _, err := r.PromoteSpecialists("dom", "owner-1", "owner override", true); err != nil {
		t.Fatal(err)
	}
	disabled, err := r.DisableSpecialists("dom", "owner-1")
	if err != nil || disabled.TeamMode != model.TeamSingle {
		t.Fatalf("disable=%+v %v", disabled, err)
	}
}

func TestInvestigationFindingBoard(t *testing.T) {
	host := newLoopHost(t, nil)
	host.investigations["inv-1"] = model.InvestigationRun{ID: "inv-1", DomainID: "dom"}
	r := New(host)
	posted, err := r.PostInvestigationFinding(model.InvestigationFinding{InvestigationID: "inv-1", AuthorID: "reader", Body: "found a gap", Hypothesis: "late scan"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.ChallengeInvestigationFinding("inv-1", "critic", posted.ID, model.FindingKindChallenge, "slice is too wide"); err != nil {
		t.Fatal(err)
	}
	rows, err := r.ListInvestigationFindings("inv-1")
	if err != nil || len(rows) != 2 {
		t.Fatalf("findings=%#v %v", rows, err)
	}
	if ctx := r.FindingContext("inv-1", "reader", 2, 8, true); ctx == "" {
		t.Fatal("expected finding context")
	}
}

func TestExpireDeferredPausesHybridTimeout(t *testing.T) {
	provider := &scriptedProvider{name: "scripted", fn: func(req providers.Request) (providers.Response, error) {
		if conversationHasTool(req.Messages, "await_approval") || conversationHasText(req.Messages, "approved") {
			return providers.Response{Text: "timed out approval recorded"}, nil
		}
		return providers.Response{ToolCalls: []providers.ToolCall{toolCall("c1", "await_approval", `{"kind":"human_approval","reason":"needs a person"}`)}}, nil
	}}
	host := newLoopHost(t, provider)
	host.seedCase(t, model.Domain{ID: "dom", GovernanceMode: model.GovernanceHybrid}, model.Case{ID: "case-1"})
	r := New(host)
	paused, err := r.RunTurn("case-1", "need approval")
	if err != nil {
		t.Fatal(err)
	}
	if paused.Deferred == nil {
		t.Fatalf("pause=%#v", paused)
	}
	frozen, ok := host.clk.(interface{ Advance(time.Duration) })
	if !ok {
		t.Fatal("expected a frozen clock")
	}
	frozen.Advance(16 * time.Minute)
	n, err := r.ExpireDeferredPauses()
	if err != nil {
		t.Fatal(err)
	}
	if n == 0 {
		t.Fatal("expected the hybrid timeout to resolve the pause")
	}
}

func TestReviewProposalOffline(t *testing.T) {
	host := newLoopHost(t, providers.NewOffline())
	host.seedCase(t, model.Domain{ID: "dom", AdversarialVerifier: model.AdversarialVerifier{Enabled: true}, OfflineRules: []map[string]any{{"when": "default", "answer": "complete"}}}, model.Case{ID: "case-1"})
	r := New(host)
	prop, err := r.Propose("case-1", "")
	if err != nil {
		t.Fatal(err)
	}
	got, err := r.ReviewProposal("case-1")
	if err != nil {
		t.Fatal(err)
	}
	if got["verdict"] == nil || prop.ID == "" {
		t.Fatalf("review=%v prop=%+v", got, prop)
	}
}

func TestOwnedScalarAnswerStaysAllowed(t *testing.T) {
	if err := ValidateSpecialistOwnership([]model.SpecialistTemplate{{ID: "a", Owns: []string{"answer"}}, {ID: "b", Owns: []string{"sku"}}}); err != nil {
		t.Fatal(err)
	}
	host := newLoopHost(t, nil)
	host.seedCase(t, model.Domain{ID: "dom"}, model.Case{ID: "c1"})
	err := New(host).ValidateSpecialistContribution(model.Case{ID: "c1", DomainID: "dom"}, model.Domain{ID: "dom"}, model.SpecialistTemplate{ID: "a", Owns: []string{"sku"}}, model.SpecialistRun{Answer: "complete"}, true)
	if err == nil {
		t.Fatal("scalar answer outside owns should fail")
	}
}

func TestEscalationTriggerTelemetryBudgetAndOfflineDeterminism(t *testing.T) {
	host := newLoopHost(t, providers.NewOffline())
	d := model.Domain{ID: "dom", Escalation: model.EscalationConfig{Enabled: true, Triggers: []string{"low_confidence"}, ConfidenceThreshold: 0.5, MaxEscalations: 1}, OfflineRules: []map[string]any{{"when": "default", "answer": "complete"}}}
	host.seedCase(t, d, model.Case{ID: "case-1"})
	r := New(host)
	prop := model.Proposal{Answer: "complete", Doubt: 0.9, CitedEvidence: []string{"ev-1"}}
	if got := r.DetectEscalationTrigger(model.Case{ID: "case-1"}, d, host.facts, prop, nil); got != "low_confidence" {
		t.Fatalf("trigger=%s", got)
	}
	escalated, err := r.MaybeEscalate(model.Case{ID: "case-1", DomainID: "dom"}, d, providers.Request{}, host.facts, nil, prop, "low_confidence")
	if err != nil {
		t.Fatal(err)
	}
	if !escalated.Escalated && escalated.Answer == nil {
		t.Fatalf("escalated=%+v", escalated)
	}
}
