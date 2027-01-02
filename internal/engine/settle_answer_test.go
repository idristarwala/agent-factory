package engine

import (
	"context"
	"errors"
	"testing"

	"github.com/idristarwala/agent-factory/internal/lessons"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs/obstest"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/source"
)

// settleFixture is an autonomous domain whose offline rule answers "yes". Every
// case goes to random review, so without an arbiter it would wait for a person.
func settleFixture(t *testing.T, arbiter *arbiterFake, change func(*DefineInput)) (*Factory, model.Domain, model.Case) {
	t.Helper()
	f := openEngineFactory(t)
	if arbiter != nil {
		f.ArbiterProvider = arbiter
	}
	in := DefineInput{
		Goal: "Sort a record", CaseDefinition: "record",
		Authorities:    map[string][]string{"owner": {"decide", "act", "policy"}},
		People:         []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "decide", "act", "policy"}}},
		AllowedAnswers: []string{"yes", "no"}, AllowedActions: []string{"record"}, Risk: "low",
		SpendingLimit: 50, HMax: 0.05, ExpertTimeLimit: 20, MaxAttempts: 3,
		Sources:          []map[string]any{{"name": "kind"}},
		Checks:           []map[string]any{{"name": "format"}, {"name": "allowed"}, {"name": "citations"}},
		RandomReviewRate: Float64Ptr(1), GovernanceMode: model.GovernanceAutonomous,
		OfflineRules: []map[string]any{{"when": "default", "answer": "yes"}},
	}
	if change != nil {
		change(&in)
	}
	d, _, err := f.Define(in)
	if err != nil {
		t.Fatal(err)
	}
	src := source.NewMemory()
	src.Put("rec-1", source.Lookup{Name: "kind", Status: model.EvidencePresent, Value: "rule", Sensitivity: model.SensitivityInternal})
	f.RegisterSource(d.ID, src)
	c, err := f.Admit(d.ID, "rec-1", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	return f, d, c
}

func approving() *arbiterFake {
	return &arbiterFake{verdict: map[string]any{"verdict": "approve", "reason": "the evidence supports it", "confidence": 0.9}}
}

func caseDecision(t *testing.T, f *Factory, c model.Case) model.Decision {
	t.Helper()
	raw, err := f.Store.Get("decision", c.DecisionID)
	if err != nil || raw == nil {
		t.Fatalf("decision %q: %v", c.DecisionID, err)
	}
	dec, err := decode[model.Decision](raw)
	if err != nil {
		t.Fatal(err)
	}
	return dec
}

func TestAnArbiterSettlesAnswersInAutonomousMode(t *testing.T) {
	arbiter := approving()
	recorder := obstest.Record(t)
	f, d, c := settleFixture(t, arbiter, nil)
	got, err := f.AdvanceCase(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Condition != model.CaseCompleted || arbiter.calls != 1 {
		t.Fatalf("condition=%s calls=%d", got.Condition, arbiter.calls)
	}
	dec := caseDecision(t, f, got)
	receipt := lastArbiterReceipt(t, f, c.ID)
	if !dec.ByAgent() || dec.ActorID != "agent:arbiter" || dec.Comment != "the evidence supports it" || dec.ArbiterReceiptID != receipt.ID {
		t.Fatalf("decision=%#v", dec)
	}
	if arbiter.lastReq.Purpose != "arbiter_answer" || receipt.Policy != model.ArbiterPolicyAnswer || !receipt.Decided {
		t.Fatalf("purpose=%s receipt=%#v", arbiter.lastReq.Purpose, receipt)
	}
	span := recorder.Named("case.decide")
	if len(span) != 1 || obstest.Attr(span[0], "agent_factory.approval.by") != "agent" || obstest.Attr(span[0], "agent_factory.approval.automatic") != true {
		t.Fatalf("decide spans: %v", span)
	}

	// An agent's opinion is not a known answer, and earns no trust.
	if truth, ok := f.lessons().GroundTruth(got, lessons.AssessOptions{}); ok {
		t.Fatalf("an agent's decision became ground truth: %v", truth)
	}
	if f.lessons().HeldOutCaseEligible(got, lessons.AssessOptions{}) {
		t.Fatal("an agent's decision became a held-out answer")
	}
	memories, err := f.Store.Find("memory", "domain_id", d.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range memories {
		if raw["kind"] == model.MemoryKindPrecedent {
			t.Fatalf("an agent's decision became a precedent: %v", raw)
		}
	}

	// A person can undo it.
	reopened, err := f.Reopen(c.ID, "wrong answer")
	if err != nil || !reopened.Condition.Open() {
		t.Fatalf("reopen: %s %v", reopened.Condition, err)
	}
	if !caseDecision(t, f, got).Reopened {
		t.Fatal("the decision is not marked as reopened")
	}
}

func TestARefusedAnswerIsTriedAgainAndThenFails(t *testing.T) {
	arbiter := &arbiterFake{verdict: map[string]any{"verdict": "reject", "reason": "the evidence says no", "confidence": 0.9}}
	f, _, c := settleFixture(t, arbiter, nil)
	got, err := f.AdvanceCase(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Condition != model.CaseFailed || got.DecisionID != "" {
		t.Fatalf("condition=%s decision=%q", got.Condition, got.DecisionID)
	}
	if arbiter.calls < 2 || arbiter.calls > 3 {
		t.Fatalf("the answer was judged %d times", arbiter.calls)
	}
	if got.FailureReason != "the arbiter refused the answer: the evidence says no" {
		t.Fatalf("reason=%q", got.FailureReason)
	}
	if _, err := f.Reopen(c.ID, "try again"); err != nil {
		t.Fatal(err)
	}
	f.ArbiterProvider = approving()
	if got, err = f.AdvanceCase(c.ID); err != nil || got.Condition != model.CaseCompleted {
		t.Fatalf("a reopened case did not run again: %s %v", got.Condition, err)
	}
}

func TestAnArbiterFailureNeverAcceptsAnAnswer(t *testing.T) {
	for name, arbiter := range map[string]*arbiterFake{
		"error":    {err: errors.New("gateway down")},
		"not json": {text: "looks fine to me"},
		"refused":  {failed: true, failWhy: "provider refused"},
	} {
		t.Run(name, func(t *testing.T) {
			f, _, c := settleFixture(t, arbiter, nil)
			if _, err := f.AdvanceCase(c.ID); err == nil {
				t.Fatal("the work was not reported for another try")
			}
			got, err := f.getCase(c.ID)
			if err != nil || got.Condition != model.CaseWaitingForPerson || got.DecisionID != "" {
				t.Fatalf("condition=%s decision=%q err=%v", got.Condition, got.DecisionID, err)
			}
			// The next try judges the same answer.
			f.ArbiterProvider = approving()
			done, err := f.AdvanceCase(c.ID)
			if err != nil || done.Condition != model.CaseCompleted || done.ProposalID != got.ProposalID {
				t.Fatalf("condition=%s err=%v", done.Condition, err)
			}
		})
	}
}

func TestACaseHeldForAPersonIsNotSettled(t *testing.T) {
	for name, change := range map[string]func(*DefineInput){
		"hybrid": func(in *DefineInput) { in.GovernanceMode = model.GovernanceHybrid },
		"person required": func(in *DefineInput) {
			in.AllowedAnswers = nil
			in.AnswerFields = []model.AnswerField{{Name: "kind", Type: "enum", Required: true, Enum: []string{"rule", "judgment"}}}
			in.OfflineRules = []map[string]any{{"when": "default", "fields": map[string]any{"kind": "judgment"}}}
			in.PersonRequired = &model.PersonRequired{
				Modes: []string{model.GovernanceAutonomous},
				When:  map[string]any{"field": "kind", "op": "eq", "value": "judgment"},
			}
		},
		"cold verifier": func(in *DefineInput) { in.Arbiter.ColdVerifier = true },
	} {
		t.Run(name, func(t *testing.T) {
			arbiter := approving()
			f, _, c := settleFixture(t, arbiter, change)
			got, err := f.AdvanceCase(c.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.Condition != model.CaseWaitingForPerson || got.DecisionID != "" {
				t.Fatalf("condition=%s decision=%q", got.Condition, got.DecisionID)
			}
			for _, raw := range mustFind(t, f, "arbiter_receipt", c.ID) {
				if raw["policy"] == model.ArbiterPolicyAnswer {
					t.Fatal("the arbiter was asked")
				}
			}
		})
	}
}

func TestATaintedCaseThatNeedsApprovalIsNotSettled(t *testing.T) {
	f, d, c := settleFixture(t, nil, nil)
	if _, err := f.AdvanceCase(c.ID); err != nil {
		t.Fatal(err)
	}
	d.TaintPolicy.RequireApproval = true
	if err := f.save("domain", d.ID, d); err != nil {
		t.Fatal(err)
	}
	waiting, err := f.getCase(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	waiting.Tainted = true
	if err := f.saveCase(waiting); err != nil {
		t.Fatal(err)
	}
	f.ArbiterProvider = approving()
	got, err := f.AdvanceCase(c.ID)
	if err != nil || got.Condition != model.CaseWaitingForPerson || got.DecisionID != "" {
		t.Fatalf("condition=%s decision=%q err=%v", got.Condition, got.DecisionID, err)
	}
}

func TestWithoutAnArbiterTheAnswerStaysInTheQueue(t *testing.T) {
	f, _, c := settleFixture(t, nil, nil)
	got, err := f.AdvanceCase(c.ID)
	if err != nil || got.Condition != model.CaseWaitingForPerson || got.DecisionID != "" {
		t.Fatalf("condition=%s decision=%q err=%v", got.Condition, got.DecisionID, err)
	}
}

func TestAPersonWhoDecidesFirstWins(t *testing.T) {
	arbiter := approving()
	f, _, c := settleFixture(t, nil, nil)
	waiting, err := f.AdvanceCase(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	f.ArbiterProvider = &duringArbiter{arbiterFake: arbiter, act: func() {
		if _, err := f.Decide(waiting.ProposalID, "owner-1", "accept", "mine", ""); err != nil {
			t.Error(err)
		}
	}}
	got, err := f.AdvanceCase(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if dec := caseDecision(t, f, got); dec.ActorKind != "person" || got.Condition != model.CaseCompleted {
		t.Fatalf("condition=%s decision=%#v", got.Condition, dec)
	}
}

// duringArbiter runs act while the arbiter is thinking.
type duringArbiter struct {
	*arbiterFake
	act func()
}

func (p *duringArbiter) Complete(ctx context.Context, req providers.Request) (providers.Response, error) {
	p.act()
	return p.arbiterFake.Complete(ctx, req)
}

func mustFind(t *testing.T, f *Factory, kind, caseID string) []map[string]any {
	t.Helper()
	rows, err := f.Store.Find(kind, "case_id", caseID)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestAnAutonomousCaseWithoutAnAnswerFailsInsteadOfWaiting(t *testing.T) {
	f, d, c := settleFixture(t, approving(), nil)
	c.Attempts = d.MaxAttempts
	if err := f.saveCase(c); err != nil {
		t.Fatal(err)
	}
	got, err := f.AdvanceCase(c.ID)
	if err != nil || got.Condition != model.CaseFailed {
		t.Fatalf("condition=%s err=%v", got.Condition, err)
	}
}

func TestAReviewerWhoClaimsTheCaseKeepsIt(t *testing.T) {
	f, _, c := settleFixture(t, nil, nil)
	if _, err := f.AdvanceCase(c.ID); err != nil {
		t.Fatal(err)
	}
	f.ArbiterProvider = &duringArbiter{arbiterFake: approving(), act: func() {
		if _, err := f.ClaimCase(c.ID, "owner-1", "tab-1"); err != nil {
			t.Error(err)
		}
	}}
	got, err := f.AdvanceCase(c.ID)
	if err != nil || got.Condition != model.CaseWaitingForPerson || got.DecisionID != "" {
		t.Fatalf("condition=%s decision=%q err=%v", got.Condition, got.DecisionID, err)
	}
}
