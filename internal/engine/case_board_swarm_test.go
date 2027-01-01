package engine_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func swarmDefine(t *testing.T, f *engine.Factory, in engine.DefineInput) model.Domain {
	t.Helper()
	if in.Goal == "" {
		in.Goal = "Decide whether a synthetic parcel record is complete"
	}
	if in.Authorities == nil {
		in.Authorities = map[string][]string{"owner": {"decide", "act", "policy"}, "clerk": {"decide", "act"}}
	}
	if in.People == nil {
		in.People = []model.Person{owner(), {ID: "clerk-1", Name: "Clerk", Authorities: []string{"clerk"}}, {ID: "viewer-1", Name: "Viewer", Authorities: []string{"viewer"}}}
	}
	if in.AllowedAnswers == nil && in.AnswerFields == nil {
		in.AllowedAnswers = []string{"complete", "incomplete", "cannot_answer"}
	}
	if in.CaseDefinition == "" {
		in.CaseDefinition = "parcel"
	}
	if in.Risk == "" {
		in.Risk = "low"
	}
	if in.SpendingLimit == 0 {
		in.SpendingLimit = 50
	}
	if in.HMax == 0 {
		in.HMax = 0.05
	}
	if in.ExpertTimeLimit == 0 {
		in.ExpertTimeLimit = 20
	}
	if in.Sources == nil {
		in.Sources = []map[string]any{{"name": "weight"}, {"name": "destination"}}
	}
	if in.Checks == nil {
		in.Checks = []map[string]any{{"name": "format"}, {"name": "allowed"}, {"name": "citations"}}
	}
	if in.RandomReviewRate == nil {
		in.RandomReviewRate = engine.Float64Ptr(-1)
	}
	if in.OfflineRules == nil && in.AnswerFields == nil {
		in.OfflineRules = []map[string]any{{"when": "default", "answer": "complete"}}
	}
	d, _, err := f.Define(in)
	if err != nil {
		t.Fatal(err)
	}
	attach(f, d.ID)
	return d
}

func admitObserve(t *testing.T, f *engine.Factory, domainID, item string) model.Case {
	t.Helper()
	attachItem(f, domainID, item)
	c, err := f.Admit(domainID, item, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Observe(c.ID, nil); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestParseMentionsAndBoardRouting(t *testing.T) {
	got := engine.ParseMentions("please @matcher and @policy-check then @verifier", []string{"@Matcher"})
	if len(got) != 3 || got[0] != "matcher" || got[1] != "policy-check" || got[2] != "verifier" {
		t.Fatalf("mentions=%v", got)
	}
}

func TestCaseBoardMentionsIdleWakeAndCaps(t *testing.T) {
	f := openFactory(t)
	require := false
	d := swarmDefine(t, f, engine.DefineInput{
		TeamMode:         model.TeamSpecialists,
		SpecialistPolicy: model.SpecialistPolicy{RequireBaselineGate: &require, MaxSpecialists: 1, Synthesize: "majority"},
		Specialists: []model.SpecialistTemplate{
			{ID: "matcher", Role: "matcher", Prompt: "match", OfflineAnswer: "complete"},
			{ID: "policy-check", Role: "policy-check", Prompt: "policy", OfflineAnswer: "incomplete"},
		},
		SwarmPolicy: model.SwarmPolicy{MaxBoardRounds: 16, MaxCaseTokens: 16000},
	})
	c := admitObserve(t, f, d.ID, "parcel-board")
	if _, err := f.Propose(c.ID, ""); err != nil {
		t.Fatal(err)
	}
	view, err := f.CaseBoardView(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Messages) == 0 {
		t.Fatal("expected board messages")
	}
	foundMention := false
	for _, msg := range view.Messages {
		if containsString(msg.Mentions, "matcher") {
			foundMention = true
		}
	}
	if !foundMention {
		t.Fatalf("expected @matcher handoff: %#v", view.Messages)
	}
	parked := false
	idleTokens := 0
	for _, entry := range view.Roster {
		if entry.ID == "policy-check" || entry.Role == "policy-check" {
			parked = entry.Parked || entry.Status == "idle"
			idleTokens = entry.TokenUsage.TotalTokens
		}
	}
	if !parked {
		t.Fatalf("unmentioned specialist should stay parked: %#v", view.Roster)
	}
	if idleTokens != 0 {
		t.Fatalf("idle specialist used tokens: %d", idleTokens)
	}
	if _, err := f.PostBoardMessage(c.ID, engine.BoardPostInput{ActorID: owner().ID, Kind: model.BoardKindSteer, Body: "please wake @policy-check"}); err != nil {
		t.Fatal(err)
	}
	woke, err := f.CaseBoardView(c.ID)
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
	f := openFactory(t)
	d := swarmDefine(t, f, engine.DefineInput{SwarmPolicy: model.SwarmPolicy{MaxBoardRounds: 1, MaxCaseTokens: 4}})
	c := admitObserve(t, f, d.ID, "parcel-cap-board")
	if _, err := f.PostBoardMessage(c.ID, engine.BoardPostInput{ActorID: owner().ID, Body: "first steer"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.PostBoardMessage(c.ID, engine.BoardPostInput{ActorID: owner().ID, Body: "second steer"}); err == nil {
		t.Fatal("second post should hit max_board_rounds")
	}
}

func TestBoardRBAC(t *testing.T) {
	f := openFactory(t)
	d := swarmDefine(t, f, engine.DefineInput{
		Authorities: map[string][]string{"owner": {"decide", "act", "policy"}, "clerk": {"decide", "act"}, "viewer": {}},
	})
	c := admitObserve(t, f, d.ID, "parcel-rbac")
	if _, err := f.PostBoardMessage(c.ID, engine.BoardPostInput{ActorID: "viewer-1", Body: "nope"}); err == nil {
		t.Fatal("viewer should not post")
	}
	if _, err := f.PostBoardMessage(c.ID, engine.BoardPostInput{ActorID: "clerk-1", Body: "clerk steer @matcher"}); err != nil {
		t.Fatal(err)
	}
}

func TestPostgresCaseBoardParity(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	f, err := engine.Open(dsn, offline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	d := swarmDefine(t, f, engine.DefineInput{DomainID: "dom-board-pg-" + clock.NewFrozen().NowISO()})
	c := admitObserve(t, f, d.ID, "parcel-pg-board-"+d.ID)
	if _, err := f.PostBoardMessage(c.ID, engine.BoardPostInput{ActorID: owner().ID, Body: "pg @verifier"}); err != nil {
		t.Fatal(err)
	}
	rows, err := f.ListBoard(c.ID)
	if err != nil || len(rows) != 1 || rows[0].Seq != 1 {
		t.Fatalf("postgres board %#v %v", rows, err)
	}
}

type countingProvider struct {
	name  string
	calls int
	reply func(providers.Request) providers.Response
}

func (p *countingProvider) Name() string  { return p.name }
func (p *countingProvider) Model() string { return p.name }
func (p *countingProvider) Complete(_ context.Context, req providers.Request) (providers.Response, error) {
	p.calls++
	if p.reply != nil {
		return p.reply(req), nil
	}
	parsed := map[string]any{"answer": "complete", "reasons": []any{"scripted"}, "doubt": 0.1, "cited_evidence": []any{}}
	return providers.Response{Text: fmt.Sprint(parsed), Parsed: parsed, Usage: providers.Usage{TotalTokens: 6}}, nil
}

func TestAdversarialVerifierApproveReviseAndMaxRounds(t *testing.T) {
	f := openFactory(t)
	d := swarmDefine(t, f, engine.DefineInput{
		AdversarialVerifier: model.AdversarialVerifier{Enabled: true, MaxVerifierRounds: 2, OfflineVerdict: "approve"},
	})
	c := admitObserve(t, f, d.ID, "parcel-verify-ok")
	prop, err := f.Propose(c.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if prop.VerifierVerdict != model.VerifierApprove {
		t.Fatalf("verdict=%s", prop.VerifierVerdict)
	}

	d2 := swarmDefine(t, f, engine.DefineInput{
		DomainID:            "dom-verify-revise",
		AdversarialVerifier: model.AdversarialVerifier{Enabled: true, MaxVerifierRounds: 2, OfflineVerdict: "reject", OfflineDefects: []string{"cite missing destination"}},
	})
	c2 := admitObserve(t, f, d2.ID, "parcel-verify-revise")
	prop2, err := f.Propose(c2.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if prop2.VerifierRounds < 1 {
		t.Fatalf("expected verifier rounds: %#v", prop2)
	}
	board, err := f.ListBoard(c2.ID)
	if err != nil {
		t.Fatal(err)
	}
	sawChallenge, sawRevision := false, false
	for _, msg := range board {
		if msg.Kind == model.BoardKindChallenge {
			sawChallenge = true
		}
		if msg.Kind == model.BoardKindRevision {
			sawRevision = true
		}
	}
	if !sawChallenge {
		t.Fatalf("expected challenge on board: %#v", board)
	}
	_ = sawRevision

	d3 := swarmDefine(t, f, engine.DefineInput{
		DomainID:            "dom-verify-max",
		AdversarialVerifier: model.AdversarialVerifier{Enabled: true, MaxVerifierRounds: 1, OfflineVerdict: "reject"},
	})
	c3 := admitObserve(t, f, d3.ID, "parcel-verify-max")
	prop3, err := f.Propose(c3.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if prop3.VerifierVerdict != "escalated" {
		t.Fatalf("max rounds should escalate to human review, got %s", prop3.VerifierVerdict)
	}
}

func TestVerifierCrossProviderRouting(t *testing.T) {
	worker := &countingProvider{name: "openai-compatible"}
	verifier := &countingProvider{name: "anthropic", reply: func(req providers.Request) providers.Response {
		parsed := map[string]any{"verdict": "approve", "defects": []any{}, "notes": "cross-provider"}
		return providers.Response{Text: fmt.Sprint(parsed), Parsed: parsed, Usage: providers.Usage{TotalTokens: 3}}
	}}
	f, err := engine.Open(filepath.Join(t.TempDir(), "verify.db"), worker, clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	f.VerifierProvider = verifier
	d := swarmDefine(t, f, engine.DefineInput{
		AdversarialVerifier: model.AdversarialVerifier{Enabled: true, Provider: "anthropic", Model: "claude-test", MaxVerifierRounds: 1},
		OfflineRules:        nil,
	})
	c := admitObserve(t, f, d.ID, "parcel-cross")
	prop, err := f.Propose(c.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if verifier.calls == 0 {
		t.Fatal("verifier provider was not called")
	}
	if prop.VerifierVerdict != model.VerifierApprove {
		t.Fatalf("verdict=%s", prop.VerifierVerdict)
	}
}

func TestOwnedScalarAnswerStaysAllowed(t *testing.T) {
	f := openFactory(t)
	require := false
	d := swarmDefine(t, f, engine.DefineInput{
		TeamMode:         model.TeamSpecialists,
		SpecialistPolicy: model.SpecialistPolicy{RequireBaselineGate: &require, MaxSpecialists: 1, Synthesize: "majority"},
		Specialists: []model.SpecialistTemplate{
			{ID: "matcher", Role: "matcher", Owns: []string{"answer"}, OfflineAnswer: "complete"},
		},
	})
	c := admitObserve(t, f, d.ID, "parcel-owned-answer")
	prop, err := f.Propose(c.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(prop.Answer) != "complete" {
		t.Fatalf("owned scalar answer=%v", prop.Answer)
	}
}

func TestDisjointOwnershipParallelAndOverlap(t *testing.T) {
	f := openFactory(t)
	require := false
	d := swarmDefine(t, f, engine.DefineInput{
		TeamMode:         model.TeamSpecialists,
		SpecialistPolicy: model.SpecialistPolicy{RequireBaselineGate: &require, Synthesize: "majority"},
		AnswerFields: []model.AnswerField{
			{Name: "sale_price", Type: "number", Required: true},
			{Name: "category", Type: "string", Required: true},
		},
		AllowedAnswers: nil,
		OfflineRules: []map[string]any{{
			"when": "default", "fields": map[string]any{"sale_price": 9.5, "category": "shoes"},
		}},
		Specialists: []model.SpecialistTemplate{
			{ID: "pricer", Role: "pricer", Owns: []string{"sale_price"}, MustNotTouch: []string{"category"}, DoneCriteria: []string{"sale_price set"}, OfflineAnswer: map[string]any{"sale_price": 9.5}},
			{ID: "catalog", Role: "catalog", Owns: []string{"category"}, MustNotTouch: []string{"sale_price"}, DoneCriteria: []string{"category set"}, OfflineAnswer: map[string]any{"category": "shoes"}},
		},
	})
	c := admitObserve(t, f, d.ID, "sku-disjoint")
	prop, err := f.Propose(c.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	values, _ := prop.Answer.(map[string]any)
	if fmt.Sprint(values["sale_price"]) != "9.5" || fmt.Sprint(values["category"]) != "shoes" {
		t.Fatalf("merged=%#v", prop.Answer)
	}

	if _, _, err := f.Define(engine.DefineInput{
		DomainID: "dom-overlap", Goal: "x", CaseDefinition: "sku",
		Authorities: map[string][]string{"owner": {"decide", "policy"}}, People: []model.Person{owner()},
		AllowedAnswers: []string{"complete"}, SpendingLimit: 10, HMax: 0.1, ExpertTimeLimit: 5,
		Specialists: []model.SpecialistTemplate{
			{ID: "a", Role: "a", Owns: []string{"sale_price"}},
			{ID: "b", Role: "b", Owns: []string{"sale_price"}},
		},
	}); err == nil {
		t.Fatal("overlapping owns should refuse Define")
	}
}

func TestProtectedFieldEnforcementAndSetAssembly(t *testing.T) {
	f := openFactory(t)
	require := false
	d := swarmDefine(t, f, engine.DefineInput{
		TeamMode:         model.TeamSpecialists,
		SpecialistPolicy: model.SpecialistPolicy{RequireBaselineGate: &require, Synthesize: "majority"},
		AnswerFields: []model.AnswerField{
			{Name: "sale_price", Type: "number", Required: true},
			{Name: "category", Type: "string", Required: true},
		},
		AllowedAnswers: nil,
		OfflineRules: []map[string]any{{
			"when": "default", "fields": map[string]any{"sale_price": 9.5, "category": "shoes"},
		}},
		Specialists: []model.SpecialistTemplate{
			{ID: "pricer", Role: "pricer", Owns: []string{"sale_price"}, MustNotTouch: []string{"category"}, OfflineAnswer: map[string]any{"sale_price": 9.5, "category": "hack"}},
			{ID: "catalog", Role: "catalog", Owns: []string{"category"}, OfflineAnswer: map[string]any{"category": "shoes"}},
		},
	})
	c := admitObserve(t, f, d.ID, "sku-protect")
	if _, err := f.Propose(c.ID, ""); err == nil {
		t.Fatal("protected field write should refuse")
	}
	board, _ := f.ListBoard(c.ID)
	found := false
	for _, msg := range board {
		if msg.Kind == model.BoardKindChallenge {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected ownership diagnostic on board: %#v", board)
	}

	okDomain := swarmDefine(t, f, engine.DefineInput{
		DomainID: "dom-set-ok", TeamMode: model.TeamSpecialists,
		SpecialistPolicy: model.SpecialistPolicy{RequireBaselineGate: &require, Synthesize: "majority"},
		Specialists:      []model.SpecialistTemplate{{ID: "reader", Role: "reader", OfflineAnswer: "complete"}},
	})
	c1 := admitObserve(t, f, okDomain.ID, "parcel-set-1")
	c2 := admitObserve(t, f, okDomain.ID, "parcel-set-2")
	p1, err := f.Propose(c1.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	p2, err := f.Propose(c2.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Check(p1.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Check(p2.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.CreateProposalSet(engine.CreateSetInput{DomainID: okDomain.ID, ProposalIDs: []string{p1.ID, p2.ID}}); err != nil {
		t.Fatal(err)
	}
}

func TestEscalationTriggerTelemetryBudgetAndOfflineDeterminism(t *testing.T) {
	worker := &countingProvider{name: "fast-worker", reply: func(req providers.Request) providers.Response {
		doubt := 0.9
		answer := "incomplete"
		if req.Purpose == "escalate" {
			doubt = 0.1
			answer = "complete"
		}
		parsed := map[string]any{"answer": answer, "reasons": []any{"scripted"}, "doubt": doubt, "cited_evidence": []any{}}
		return providers.Response{Text: fmt.Sprint(parsed), Parsed: parsed, Usage: providers.Usage{TotalTokens: 5}}
	}}
	frontier := &countingProvider{name: "frontier", reply: func(req providers.Request) providers.Response {
		parsed := map[string]any{"answer": "complete", "reasons": []any{"escalated"}, "doubt": 0.1, "cited_evidence": []any{}}
		return providers.Response{Text: fmt.Sprint(parsed), Parsed: parsed, Usage: providers.Usage{TotalTokens: 11}}
	}}
	f, err := engine.Open(filepath.Join(t.TempDir(), "esc.db"), worker, clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	f.EscalationProvider = frontier
	d := swarmDefine(t, f, engine.DefineInput{
		Escalation:   model.EscalationConfig{Enabled: true, TargetModel: "frontier", MaxEscalations: 1, Triggers: []string{"low_confidence"}, ConfidenceThreshold: 0.6},
		OfflineRules: nil,
	})
	c := admitObserve(t, f, d.ID, "parcel-esc")
	c.ToolTraces = []model.ToolTrace{{Turn: 1, ToolName: "lookup", Arguments: map[string]any{"id": "1"}, Result: "ok"}}
	prop, err := f.Propose(c.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if !prop.Escalated || fmt.Sprint(prop.Answer) != "complete" {
		t.Fatalf("expected escalated complete, got %#v", prop)
	}
	view, err := f.CaseBoardView(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if view.State.Telemetry.Trigger != "low_confidence" || view.State.Telemetry.ToModel == "" {
		t.Fatalf("telemetry=%#v", view.State.Telemetry)
	}
	if frontier.calls == 0 {
		t.Fatal("frontier model was not called")
	}

	offline := openFactory(t)
	dOff := swarmDefine(t, offline, engine.DefineInput{
		DomainID:   "dom-offline-esc",
		Escalation: model.EscalationConfig{Enabled: true, TargetModel: "frontier", OfflineTrigger: "low_confidence", Triggers: []string{"low_confidence"}, MaxEscalations: 1},
	})
	cOff := admitObserve(t, offline, dOff.ID, "parcel-off-esc")
	first, err := offline.Propose(cOff.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	cOff2 := admitObserve(t, offline, dOff.ID, "parcel-off-esc-2")
	second, err := offline.Propose(cOff2.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(first.Answer) != fmt.Sprint(second.Answer) {
		t.Fatalf("offline escalation drifted: %v vs %v", first.Answer, second.Answer)
	}

	capped := openFactory(t)
	dCap := swarmDefine(t, capped, engine.DefineInput{
		DomainID:    "dom-esc-cap",
		SwarmPolicy: model.SwarmPolicy{MaxCaseTokens: 1, MaxBoardRounds: 16},
		Escalation:  model.EscalationConfig{Enabled: true, TargetModel: "frontier", OfflineTrigger: "low_confidence", Triggers: []string{"low_confidence"}},
	})
	cCap := admitObserve(t, capped, dCap.ID, "parcel-esc-cap")
	if _, err := capped.PostBoardMessage(cCap.ID, engine.BoardPostInput{ActorID: owner().ID, Body: "seed", TokenUsage: model.TokenUsage{TotalTokens: 1}}); err != nil {
		t.Fatal(err)
	}
	propCap, err := capped.Propose(cCap.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if propCap.Escalated {
		t.Fatal("budget cap should block escalation")
	}
}

func containsString(list []string, item string) bool {
	for _, v := range list {
		if v == item {
			return true
		}
	}
	return false
}
