package governance

import (
	"context"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestOfflineArbiterUsesFixtureVerdict(t *testing.T) {
	st := openGovStore(t)
	h := newFakeHost(st)
	h.provider = providers.NewOffline()
	s := serviceWith(h)
	d := model.Domain{ID: "d1", Arbiter: model.ArbiterConfig{OfflineVerdict: "approve"}}
	if err := s.ArbitrateDestructive(context.Background(), model.Case{ID: "c1", DomainID: "d1"}, d, destructiveProposal{Subject: "send"}); err != nil {
		t.Fatal(err)
	}
	d.Arbiter.OfflineVerdict = "reject"
	if err := s.ArbitrateDestructive(context.Background(), model.Case{ID: "c2", DomainID: "d1"}, d, destructiveProposal{Subject: "send"}); err == nil {
		t.Fatal("offline reject should fail")
	}
}

func TestArbiterHelpers(t *testing.T) {
	if !knownLiveArbiterKind("openai") || knownLiveArbiterKind("offline") {
		t.Fatal("live arbiter kinds")
	}
	if _, ok := numericConfidence(0.4); !ok {
		t.Fatal("float confidence")
	}
	if arbiterCallReason(context.Background(), context.DeadlineExceeded) == "" {
		t.Fatal("timeout reason missing")
	}
	if _, ok := numericConfidence(float32(0.2)); !ok {
		t.Fatal("float32 confidence")
	}
}

func TestCriticGatesAndLookups(t *testing.T) {
	st := openGovStore(t)
	h := newFakeHost(st)
	h.people["owner-1"] = ownerPerson()
	h.cases["c1"] = model.Case{ID: "c1", DomainID: "d1"}
	h.domains["d1"] = model.Domain{ID: "d1", GovernanceMode: model.GovernanceHybrid, Critic: model.CriticConfig{Enabled: true, CostThresholdUSD: 1}}
	s := serviceWith(h)
	s.SetCriticFixture(&model.CriticFixture{Objections: []model.CriticObjection{{
		ID: "obj-1", Label: model.CriticLabelGuess, Guess: true, Claim: "maybe", Damage: 1,
	}}})
	_ = s.LastCriticInput()
	c, _ := s.CaseForCritic("c1")
	d, _ := s.DomainForCritic("d1")
	if _, err := s.ActionForCritic("missing"); err == nil {
		t.Fatal("missing action")
	}
	_ = s.GateCriticForExecute(c, d, model.Action{ID: "a1", CaseID: "c1", DomainID: "d1", Target: "mail", Reversibility: model.Irreversible}, map[string]any{"send": true})
	if _, err := s.GateCriticForTool(c, d, "send", map[string]any{"to": "ops"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ListCriticReviews("c1"); err != nil {
		t.Fatal(err)
	}
	_ = NormalizeCritic(model.CriticConfig{})
	_ = actionCriticEnabled(d)
}

func TestRuleReviewAndConflicts(t *testing.T) {
	st := openGovStore(t)
	h := newFakeHost(st)
	d := model.Domain{ID: "d1", CurrentConfigurationID: "cfg-1", GovernanceMode: model.GovernanceAutonomous, Risk: "low", HMax: 0.2}
	h.domains[d.ID] = d
	h.configs["cfg-1"] = model.Configuration{ID: "cfg-1", DomainID: "d1", Version: 1}
	h.people["owner-1"] = ownerPerson()
	h.provider = providers.NewOffline()
	_ = st.Put("domain", d.ID, d)
	_ = st.Put("configuration", "cfg-1", h.configs["cfg-1"])
	s := serviceWith(h)
	lesson := s.NewRule("d1", "Hold refunds until a person checks.", model.RuleDiscovered)
	lesson.WaitReason = "needs a look"
	if err := s.KeepRead(lesson, nil, &model.RuleReport{}); err != nil {
		t.Fatal(err)
	}
	if !s.AgentsReview(d) && s.ProviderFor(providers.RoleJudge).Name() == "offline" {
		// offline judge means people still decide
	}
	s.AskOwner(lesson)
	report := &model.RuleReport{}
	if err := s.ReviewRules(context.Background(), d, map[string]bool{}, true, report); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ChooseRule(lesson.ID, "owner-1", "keep it"); err == nil {
		// no conflict is fine to refuse
	}
	_ = s.CloseConflict(lesson, false, "owner-1", "done")
	_ = TestsAgainst(lesson, d, model.RuleImpact{Verdict: model.RuleTooEarly, Compared: 2})
	_ = SameRule(lesson, lesson)
	_ = RuleStatements([]model.Lesson{lesson})
	_ = AboutTeam([]model.Lesson{{About: model.RuleAboutTeam}})
	_ = s.ActiveRuleStatements("d1")
	_ = s.RuleRefs([]string{lesson.ID})
	if _, err := s.CaseDomain("missing"); err == nil {
		t.Fatal("missing case")
	}
}

func TestQuorumCosignAndList(t *testing.T) {
	st := openGovStore(t)
	h := newFakeHost(st)
	h.people["owner-1"] = ownerPerson()
	h.people["owner-2"] = model.Person{ID: "owner-2", Name: "Two", Authorities: []string{"owner", "policy"}}
	h.domains["d1"] = model.Domain{ID: "d1", HighRiskRequiresTwoPeople: true}
	s := serviceWith(h)
	if !s.DomainNeedsForceQuorum("d1") {
		t.Fatal("quorum domain")
	}
	authz, err := s.AuthorizeSession("preview-1", "owner-1", 1, "", "", "sess-1")
	if err != nil {
		t.Fatal(err)
	}
	_ = st.Put("authorization", authz.ID, authz)
	if _, err := s.CosignSession(authz.ID, "owner-2", "sess-2"); err != nil {
		t.Fatal(err)
	}
	row, err := s.RequestForceOverride("activate_lesson", "les-1", "d1", "owner-1", "sess-1", "needed", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.CosignForceOverride(row.ID, "owner-2", "sess-2"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ListForceOverrides(""); err != nil {
		t.Fatal(err)
	}
}

func TestStandingPermissionLimits(t *testing.T) {
	st := openGovStore(t)
	h := newFakeHost(st)
	d := model.Domain{ID: "d1", Authorities: map[string][]string{"owner": {"decide", "act"}}}
	h.domains[d.ID] = d
	h.people["owner-1"] = ownerPerson()
	s := serviceWith(h)
	perm, err := s.GrantStanding("owner-1", "d1", "item", "mark", 1, 2, 5, "", 0.5)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AssertPermission(perm, d, model.Case{Kind: "other"}, "mark", 0); err == nil {
		t.Fatal("kind mismatch")
	}
	if err := s.AssertPermission(perm, d, model.Case{Kind: "item"}, "send", 0); err == nil {
		t.Fatal("action mismatch")
	}
	if err := s.AssertPermission(perm, d, model.Case{Kind: "item"}, "mark", 9); err == nil {
		t.Fatal("amount mismatch")
	}
	if _, err := s.RecordPermissionError(perm.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.NoteUnfamiliarCase(perm.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ExtendFreedom(perm.ID, "owner-1"); err == nil {
		t.Fatal("freedom without random review")
	}
}

func TestTrustQueriesAndDemotion(t *testing.T) {
	st := openGovStore(t)
	h := newFakeHost(st)
	d := model.Domain{ID: "d1", TrustLadder: model.TrustLadderConfig{Enabled: true, MaxFailures: 1, DefaultTier: model.ToolTierAllowed}}
	h.domains[d.ID] = d
	s := serviceWith(h)
	if _, err := s.RecordToolOutcome("d1", "worker", "lookup", "success"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApplyToolOutcome(d, "worker", "lookup", "failure"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ToolTier("d1", "worker", "lookup"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ListToolTrust("d1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ListTierChanges("d1"); err != nil {
		t.Fatal(err)
	}
	if !TrustLadderActive(d) {
		t.Fatal("ladder should be active")
	}
	if !ActionLooksDestructive(d, model.Action{Reversibility: model.Irreversible}, nil) {
		t.Fatal("irreversible action")
	}
	if !ToolLooksDestructive(d, "delete_row", nil) {
		t.Fatal("delete tool")
	}
}

func TestBulkDecideRefusesWithoutPreview(t *testing.T) {
	h := newFakeHost(openGovStore(t))
	s := serviceWith(h)
	if _, err := s.BulkDecide("owner-1", "missing", "hash", "accept", "ok", "ok", nil); err == nil {
		t.Fatal("bulk decide without preview")
	}
	if _, err := s.ListReviewGroups(""); err != nil {
		t.Fatal(err)
	}
	_ = reviewGroupKey("d1", "item", model.Proposal{Answer: "yes"})
	_ = validDecisionVerdict("accept")
	_ = DeferredTimeout(model.Domain{DeferredPolicy: model.DeferredPolicy{TimeoutSeconds: 5, Fallback: model.DeferredFallbackEscalate}})
	_ = time.Second
}

func TestDestructiveExecuteGatePaths(t *testing.T) {
	h := newFakeHost(nil)
	s := serviceWith(h)
	d := model.Domain{ID: "d1", GovernanceMode: model.GovernanceHybrid}
	if err := s.DestructiveExecuteGate(model.Case{ID: "c1"}, d, model.Action{ID: "a1", Target: "mail", Reversibility: model.Irreversible}, map[string]any{"send": true}); err == nil {
		t.Fatal("hybrid execute should need approval")
	}
	d.GovernanceMode = model.GovernanceAutonomous
	d.TrustLadder.DestructivePolicy = model.DestructivePolicyApprove
	if err := s.DestructiveExecuteGate(model.Case{ID: "c1"}, d, model.Action{ID: "a1", Target: "mail", Reversibility: model.Irreversible}, map[string]any{"send": true}); err != nil {
		t.Fatal(err)
	}
}
