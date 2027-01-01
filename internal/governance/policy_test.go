package governance

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/store"
)

func TestNormalizeTrustLadderDefaultsDeny(t *testing.T) {
	cfg := NormalizeTrustLadder(model.TrustLadderConfig{Enabled: true})
	if cfg.DestructivePolicy != model.DestructivePolicyDeny {
		t.Fatalf("unset destructive policy = %q", cfg.DestructivePolicy)
	}
	if cfg.DefaultTier != model.ToolTierAllowed {
		t.Fatalf("default tier = %q", cfg.DefaultTier)
	}
	if cfg.SecretPolicy != model.SecretPolicyBlock {
		t.Fatalf("secret policy = %q", cfg.SecretPolicy)
	}
}

func TestDeclaredNeverTierWins(t *testing.T) {
	d := model.Domain{TrustLadder: model.TrustLadderConfig{
		Enabled: true, Never: []string{"wipe"}, Tools: map[string]string{"wipe": model.ToolTierAllowed},
	}}
	if got := DeclaredToolTier(d, "wipe"); got != model.ToolTierNever {
		t.Fatalf("never list tier = %q", got)
	}
}

func TestDestructiveMatchingAndCost(t *testing.T) {
	d := model.Domain{}
	if !actionLooksDestructive(d, model.Action{Target: "send_notice"}, nil) {
		t.Fatal("send_notice should look destructive")
	}
	if toolLooksDestructive(d, "lookup", map[string]any{"id": "1"}) {
		t.Fatal("lookup should not look destructive")
	}
	if got := actionCostUSD(model.Action{}, map[string]any{"cost_usd": 2.5}); got != 2.5 {
		t.Fatalf("cost = %v", got)
	}
}

func TestDomainGovernanceModeDefaultsHybrid(t *testing.T) {
	if got := DomainGovernanceMode(model.Domain{}); got != model.GovernanceHybrid {
		t.Fatalf("mode = %q", got)
	}
	if got := DomainGovernanceMode(model.Domain{GovernanceMode: model.GovernanceAutonomous}); got != model.GovernanceAutonomous {
		t.Fatalf("mode = %q", got)
	}
}

func TestRuleStateAndVerdict(t *testing.T) {
	if got := RuleState(model.Lesson{State: model.LessonActive}); got != model.RuleOn {
		t.Fatalf("active = %q", got)
	}
	if got := RuleState(model.Lesson{About: "answers"}); got != model.RuleTesting {
		t.Fatalf("testing = %q", got)
	}
	if got := RuleVerdict(8, 0, 40, 0.05); got != model.RuleHelpful {
		t.Fatalf("helpful = %q", got)
	}
	if got := RuleVerdict(0, 8, 40, 0.05); got != model.RuleHarmful {
		t.Fatalf("harmful = %q", got)
	}
	if signTest(0, 0) != 1 {
		t.Fatal("empty sign test should be 1")
	}
}

func TestWithRulesKeepsInstructionsWhenEmpty(t *testing.T) {
	if got := WithRules("do the job", nil); got != "do the job" {
		t.Fatalf("got %q", got)
	}
	got := WithRules("do the job", []model.Lesson{{About: "answers", Statement: "Never skip a check."}})
	if got == "do the job" {
		t.Fatal("rule text was not added")
	}
}

func TestParseArbiterVerdictRejectsBadJSON(t *testing.T) {
	if _, _, _, ok := parseArbiterVerdict(nil); ok {
		t.Fatal("nil verdict should fail")
	}
	if _, _, _, ok := parseArbiterVerdict(map[string]any{"verdict": "approve", "reason": "ok", "confidence": 1.5}); ok {
		t.Fatal("confidence above 1 should fail")
	}
	verdict, reason, confidence, ok := parseArbiterVerdict(map[string]any{"verdict": "Approve", "reason": "fits", "confidence": 0.8})
	if !ok || verdict != model.ArbiterVerdictApprove || reason != "fits" || confidence != 0.8 {
		t.Fatalf("parsed %q %q %v %v", verdict, reason, confidence, ok)
	}
}

func TestArbiterFailsClosedWithoutModel(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "gov.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	h := newFakeHost(st)
	h.provider = providers.NewOffline()
	s := serviceWith(h)
	err = s.ArbitrateDestructive(context.Background(), model.Case{ID: "c1", DomainID: "d1"}, model.Domain{ID: "d1"}, destructiveProposal{Subject: "send"})
	if err == nil {
		t.Fatal("missing arbiter should reject")
	}
}

type arbiterStub struct {
	verdict map[string]any
}

func (a arbiterStub) Name() string  { return "openai-compatible" }
func (a arbiterStub) Model() string { return "arbiter-test" }
func (a arbiterStub) Complete(context.Context, providers.Request) (providers.Response, error) {
	raw, _ := json.Marshal(a.verdict)
	return providers.Response{Text: string(raw), Parsed: a.verdict, Usage: providers.Usage{PromptTokens: 4, CompletionTokens: 2, TotalTokens: 6}}, nil
}

func TestArbiterCallsModelAndRecordsReceipt(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "arb.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	h := newFakeHost(st)
	h.arbiter = arbiterStub{verdict: map[string]any{"verdict": "approve", "reason": "evidence supports it", "confidence": 0.9}}
	h.provider = h.arbiter
	s := serviceWith(h)
	d := model.Domain{ID: "d1", Arbiter: model.ArbiterConfig{Provider: "openai-compatible", Model: "arbiter-test"}}
	if err := s.ArbitrateDestructive(context.Background(), model.Case{ID: "c1", DomainID: "d1"}, d, destructiveProposal{Subject: "send"}); err != nil {
		t.Fatal(err)
	}
	rows, err := st.Find("arbiter_receipt", "case_id", "c1")
	if err != nil || len(rows) == 0 {
		t.Fatalf("receipts=%v err=%v", rows, err)
	}
}

func TestTrustOutcomePromotesCleanNotYet(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "trust.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	h := newFakeHost(st)
	d := model.Domain{ID: "d1", TrustLadder: model.TrustLadderConfig{
		Enabled: true, DefaultTier: model.ToolTierNotYet, PromoteAfterSuccesses: 2, Tools: map[string]string{"lookup": model.ToolTierNotYet},
	}}
	h.domains[d.ID] = d
	s := serviceWith(h)
	if _, err := s.ApplyToolOutcome(d, "worker", "lookup", "success"); err != nil {
		t.Fatal(err)
	}
	rec, err := s.ApplyToolOutcome(d, "worker", "lookup", "success")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Tier != model.ToolTierAllowed {
		t.Fatalf("tier = %q", rec.Tier)
	}
}

func TestCriticTreatsUnsourcedFactAsGuess(t *testing.T) {
	h := newFakeHost(nil)
	s := serviceWith(h)
	out := s.normalizeObjections(model.Case{ID: "c1"}, []model.CriticObjection{{
		Label: model.CriticLabelFact, Claim: "the record says no",
	}})
	if len(out) != 1 || !out[0].Guess || out[0].Label != model.CriticLabelGuess {
		t.Fatalf("objection = %#v", out)
	}
}

func TestStandingPermissionNeverWidens(t *testing.T) {
	h := newFakeHost(nil)
	s := serviceWith(h)
	if err := s.WidenStanding("perm-1"); err == nil {
		t.Fatal("standing permission widened")
	}
}

func TestParseRuleReadingKeepsKnownConflicts(t *testing.T) {
	known := []model.Lesson{{ID: "les-1", Statement: "old"}}
	statement, about, affects, _, isRule, conflicts := ParseRuleReading(known, map[string]any{
		"is_rule": true, "statement": "Hold refunds.", "about": "answers", "affects": "money", "conflicts_with": []any{"les-1", "missing"},
	})
	if !isRule || statement != "Hold refunds." || about != "answers" || affects != "money" {
		t.Fatalf("reading %q %q %q %v", statement, about, affects, isRule)
	}
	if len(conflicts) != 1 || conflicts[0] != "les-1" {
		t.Fatalf("conflicts = %v", conflicts)
	}
}
