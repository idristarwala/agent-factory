package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

type arbiterFake struct {
	name    string
	model   string
	verdict map[string]any
	text    string
	err     error
	failed  bool
	failWhy string
	wait    bool
	calls   int
	lastReq providers.Request
}

func (p *arbiterFake) Name() string {
	if p.name == "" {
		return "openai-compatible"
	}
	return p.name
}

func (p *arbiterFake) Model() string {
	if p.model == "" {
		return "arbiter-test"
	}
	return p.model
}

func (p *arbiterFake) Complete(ctx context.Context, req providers.Request) (providers.Response, error) {
	p.calls++
	p.lastReq = req
	if p.wait {
		<-ctx.Done()
		return providers.Response{}, ctx.Err()
	}
	if p.err != nil {
		return providers.Response{}, p.err
	}
	if p.failed {
		return providers.Response{Failed: true, FailureReason: p.failWhy, Usage: providers.Usage{PromptTokens: 3, CompletionTokens: 2, TotalTokens: 5}}, nil
	}
	text := p.text
	if text == "" && p.verdict != nil {
		text = fmt.Sprint(p.verdict)
	}
	return providers.Response{
		Text: text, Parsed: p.verdict,
		Usage: providers.Usage{PromptTokens: 11, CompletionTokens: 7, TotalTokens: 18, CostUSD: 0.002},
	}, nil
}

func defineArbiterDomain(t *testing.T, f *Factory, policy string, arbiter model.ArbiterConfig) model.Domain {
	t.Helper()
	d, _, err := f.Define(DefineInput{
		Goal: "Exercise autonomous arbiter", Examples: []map[string]any{{"id": "item-1"}},
		Authorities:    map[string][]string{"owner": {"decide", "act", "policy"}},
		People:         []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "decide", "act", "policy"}}},
		AllowedAnswers: []string{"yes", "no"}, AllowedActions: []string{"mark", "send", "pay", "delete"},
		CaseDefinition: "item", Risk: "low", SpendingLimit: 50, HMax: 0.05,
		ExpertTimeLimit: 20, CannotAnswerScore: 0, PersonMustDecideScore: 1,
		RandomReviewRate: Float64Ptr(-1), GovernanceMode: model.GovernanceAutonomous, MaxAttempts: 2,
		TrustLadder: model.TrustLadderConfig{
			Enabled: true, DestructivePolicy: policy, Tools: map[string]string{"send": model.ToolTierAllowed},
		},
		Arbiter: arbiter,
		Sources: []map[string]any{{"name": "status"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func sendTrace(f *Factory, d model.Domain, caseID string) model.ToolTrace {
	return f.executeToolCall(liveContext(), model.Case{ID: caseID, DomainID: d.ID}, d, trustTools(), providers.ToolCall{
		ID: "t-send", Function: providers.ToolCallFunction{Name: "send", Arguments: `{"to":"ops"}`},
	}, 1, nil, nil)
}

func destructiveBlocked(trace model.ToolTrace) bool {
	if _, paused := parseDeferredResult(trace.Result); paused {
		return true
	}
	text := strings.ToLower(fmt.Sprint(trace.Result))
	return strings.Contains(text, "arbiter rejected") || strings.Contains(text, "denied by autonomous")
}

func lastArbiterEvent(t *testing.T, f *Factory) model.Event {
	t.Helper()
	events, err := f.Store.Events()
	if err != nil {
		t.Fatal(err)
	}
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].Kind == "arbiter_destructive_verdict" {
			return events[i]
		}
	}
	t.Fatal("missing arbiter_destructive_verdict event")
	return model.Event{}
}

func lastArbiterReceipt(t *testing.T, f *Factory, caseID string) model.ArbiterReceipt {
	t.Helper()
	rows, err := f.Store.Find("arbiter_receipt", "case_id", caseID)
	if err != nil || len(rows) == 0 {
		t.Fatalf("receipts=%#v err=%v", rows, err)
	}
	rec, err := decode[model.ArbiterReceipt](rows[len(rows)-1])
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

func TestAutonomousDefaultDestructivePolicyDenies(t *testing.T) {
	f := openTrustFactory(t)
	d := defineArbiterDomain(t, f, "", model.ArbiterConfig{})
	if got := normalizeTrustLadder(d.TrustLadder).DestructivePolicy; got != model.DestructivePolicyDeny {
		t.Fatalf("stored default policy=%q", d.TrustLadder.DestructivePolicy)
	}
	trace := sendTrace(f, d, "c-default-deny")
	if !trace.IsError || !strings.Contains(fmt.Sprint(trace.Result), "denied") {
		t.Fatalf("default policy did not deny: %#v", trace)
	}
}

func TestArbiterApproveAndRejectFromModel(t *testing.T) {
	approve := &arbiterFake{verdict: map[string]any{"verdict": "approve", "reason": "evidence supports the send", "confidence": 0.91}}
	f := openTrustFactory(t)
	f.ArbiterProvider = approve
	d := defineArbiterDomain(t, f, model.DestructivePolicyArbitrate, model.ArbiterConfig{})
	c, err := f.Admit(d.ID, "item-1", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Observe(c.ID, nil); err != nil {
		t.Fatal(err)
	}
	c, _ = f.getCase(c.ID)
	trace := sendTrace(f, d, c.ID)
	if destructiveBlocked(trace) {
		t.Fatalf("model approve should allow send: %#v", trace)
	}
	if approve.calls != 1 {
		t.Fatalf("arbiter calls=%d", approve.calls)
	}
	if approve.lastReq.Purpose != "arbiter_destructive" {
		t.Fatalf("purpose=%q", approve.lastReq.Purpose)
	}
	snap := approve.lastReq.Snapshot
	if snap["proposed_action"] == nil || snap["rules"] == nil || snap["evidence"] == nil || snap["case"] == nil {
		t.Fatalf("arbiter snapshot missing required context: %#v", snap)
	}
	action, _ := snap["proposed_action"].(map[string]any)
	if fmt.Sprint(action["subject"]) != "send" {
		t.Fatalf("action=%#v", action)
	}
	rec := lastArbiterReceipt(t, f, c.ID)
	if !rec.Approved || rec.Verdict != model.ArbiterVerdictApprove || rec.Model != "arbiter-test" || rec.Reason == "" {
		t.Fatalf("approve receipt=%#v", rec)
	}
	if rec.CostUSD <= 0 {
		t.Fatalf("approve receipt missing cost: %#v", rec)
	}

	reject := &arbiterFake{verdict: map[string]any{"verdict": "reject", "reason": "destination is unverified", "confidence": 0.8}}
	f.ArbiterProvider = reject
	denied := sendTrace(f, d, c.ID)
	if !denied.IsError || !strings.Contains(fmt.Sprint(denied.Result), "arbiter rejected") {
		t.Fatalf("model reject should refuse send: %#v", denied)
	}
}

func TestArbiterFailClosedOnErrorTimeoutAndGarbage(t *testing.T) {
	f := openTrustFactory(t)
	d := defineArbiterDomain(t, f, model.DestructivePolicyArbitrate, model.ArbiterConfig{OfflineVerdict: "approve"})

	f.ArbiterProvider = &arbiterFake{err: fmt.Errorf("gateway down")}
	if trace := sendTrace(f, d, "c-err"); !destructiveBlocked(trace) {
		t.Fatalf("model error must reject: %#v", trace)
	}

	f.ArbiterProvider = &arbiterFake{err: &providers.ProviderError{Kind: providers.ErrTimeout, Message: "deadline"}}
	if trace := sendTrace(f, d, "c-timeout-err"); !trace.IsError || !strings.Contains(fmt.Sprint(trace.Result), "timed out") {
		t.Fatalf("timeout error must reject: %#v", trace)
	}

	f.ArbiterTimeout = 20 * time.Millisecond
	f.ArbiterProvider = &arbiterFake{wait: true}
	if trace := sendTrace(f, d, "c-timeout-wait"); !trace.IsError || !strings.Contains(fmt.Sprint(trace.Result), "timed out") {
		t.Fatalf("hung model must reject: %#v", trace)
	}

	f.ArbiterTimeout = 0
	f.ArbiterProvider = &arbiterFake{text: "not json", verdict: nil}
	if trace := sendTrace(f, d, "c-garbage"); !trace.IsError || !strings.Contains(fmt.Sprint(trace.Result), "unparseable") {
		t.Fatalf("garbage verdict must reject: %#v", trace)
	}

	f.ArbiterProvider = &arbiterFake{failed: true, failWhy: "provider refused"}
	if trace := sendTrace(f, d, "c-failed"); !destructiveBlocked(trace) {
		t.Fatalf("failed model response must reject: %#v", trace)
	}
}

func TestArbiterBudgetExhaustionRejects(t *testing.T) {
	f := openTrustFactory(t)
	fake := &arbiterFake{verdict: map[string]any{"verdict": "approve", "reason": "ok", "confidence": 0.7}}
	f.ArbiterProvider = fake
	d := defineArbiterDomain(t, f, model.DestructivePolicyArbitrate, model.ArbiterConfig{})
	d.SpendingLimit = 0
	if err := f.save("domain", d.ID, d); err != nil {
		t.Fatal(err)
	}
	if trace := sendTrace(f, d, "c-budget"); !trace.IsError || !strings.Contains(fmt.Sprint(trace.Result), "budget exhausted") {
		t.Fatalf("budget exhaustion must reject: %#v", trace)
	}
	if fake.calls != 0 {
		t.Fatalf("budget exhaustion still called the model: %d", fake.calls)
	}
}

func TestArbiterAuditEventAndReceipt(t *testing.T) {
	f := openTrustFactory(t)
	f.ArbiterProvider = &arbiterFake{
		model:   "judge-1",
		verdict: map[string]any{"verdict": "reject", "reason": "rule 4 forbids this send", "confidence": 0.66},
	}
	d := defineArbiterDomain(t, f, model.DestructivePolicyArbitrate, model.ArbiterConfig{})
	trace := sendTrace(f, d, "c-audit")
	if !destructiveBlocked(trace) {
		t.Fatalf("expected reject: %#v", trace)
	}
	ev := lastArbiterEvent(t, f)
	for _, key := range []string{"model", "reason", "cost_usd", "verdict", "receipt_id", "confidence"} {
		if _, ok := ev.Body[key]; !ok {
			t.Fatalf("audit event missing %s: %#v", key, ev.Body)
		}
	}
	if ev.Body["model"] != "judge-1" || ev.Body["reason"] != "rule 4 forbids this send" || ev.Body["verdict"] != "reject" {
		t.Fatalf("audit event=%#v", ev.Body)
	}
	rec := lastArbiterReceipt(t, f, "c-audit")
	if rec.Model != "judge-1" || rec.Reason != "rule 4 forbids this send" || rec.CostUSD <= 0 || rec.Approved {
		t.Fatalf("receipt=%#v", rec)
	}
}

func TestOfflineVerdictIgnoredOnLiveArbiter(t *testing.T) {
	f := openTrustFactory(t)
	fake := &arbiterFake{verdict: map[string]any{"verdict": "approve", "reason": "live model approved", "confidence": 0.5}}
	f.ArbiterProvider = fake
	d := defineArbiterDomain(t, f, model.DestructivePolicyArbitrate, model.ArbiterConfig{OfflineVerdict: "reject"})
	trace := sendTrace(f, d, "c-live-offline-knob")
	if destructiveBlocked(trace) {
		t.Fatalf("live arbiter must ignore OfflineVerdict: %#v", trace)
	}
	if fake.calls != 1 {
		t.Fatalf("live arbiter was not called: %d", fake.calls)
	}
}

func TestOfflineFixtureVerdictOnlyWhenProviderOffline(t *testing.T) {
	f := openTrustFactory(t)
	d := defineArbiterDomain(t, f, model.DestructivePolicyArbitrate, model.ArbiterConfig{OfflineVerdict: "approve"})
	if trace := sendTrace(f, d, "c-offline-approve"); destructiveBlocked(trace) {
		t.Fatalf("offline fixture approve should allow: %#v", trace)
	}
	dReject := defineArbiterDomain(t, f, model.DestructivePolicyArbitrate, model.ArbiterConfig{OfflineVerdict: "reject"})
	if trace := sendTrace(f, dReject, "c-offline-reject"); !destructiveBlocked(trace) {
		t.Fatalf("offline fixture reject should deny: %#v", trace)
	}
	dNone := defineArbiterDomain(t, f, model.DestructivePolicyArbitrate, model.ArbiterConfig{})
	if trace := sendTrace(f, dNone, "c-offline-none"); !destructiveBlocked(trace) {
		t.Fatalf("offline arbitrate without a fixture must fail closed: %#v", trace)
	}
}

func TestApprovePolicyDoesNotCallArbiter(t *testing.T) {
	f := openTrustFactory(t)
	fake := &arbiterFake{verdict: map[string]any{"verdict": "reject", "reason": "should not run", "confidence": 1.0}}
	f.ArbiterProvider = fake
	d := defineArbiterDomain(t, f, model.DestructivePolicyApprove, model.ArbiterConfig{})
	if trace := sendTrace(f, d, "c-approve-policy"); destructiveBlocked(trace) {
		t.Fatalf("approve policy should allow without a model call: %#v", trace)
	}
	if fake.calls != 0 {
		t.Fatalf("approve policy called the arbiter: %d", fake.calls)
	}
}

func TestArbiterReceiptPersistsOnPostgres(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	f, err := Open(dsn, providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	f.ArbiterProvider = &arbiterFake{verdict: map[string]any{"verdict": "approve", "reason": "postgres path", "confidence": 0.77}}
	d := defineArbiterDomain(t, f, model.DestructivePolicyArbitrate, model.ArbiterConfig{})
	caseID := "c-pg-" + filepath.Base(t.TempDir())
	if trace := sendTrace(f, d, caseID); destructiveBlocked(trace) {
		t.Fatalf("postgres arbiter approve failed: %#v", trace)
	}
	rec := lastArbiterReceipt(t, f, caseID)
	if rec.Reason != "postgres path" || rec.Model == "" {
		t.Fatalf("postgres receipt=%#v", rec)
	}
}
