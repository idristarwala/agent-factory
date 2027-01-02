package engine

import (
	"context"
	"encoding/json"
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
	name      string
	model     string
	verdict   map[string]any
	text      string
	err       error
	failed    bool
	failWhy   string
	truncated bool
	wait      bool
	calls     int
	lastReq   providers.Request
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
	if req.Purpose == providers.PurposeActionCritic {
		// The critic may share this model. It is not an arbiter call.
		return providers.Response{Text: `{"objections":[]}`}, nil
	}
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
		raw, err := json.Marshal(p.verdict)
		if err != nil {
			return providers.Response{}, err
		}
		text = string(raw)
	}
	return providers.Response{
		Text: text, Parsed: p.verdict, Truncated: p.truncated,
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
	return f.executeToolCall(context.Background(), model.Case{ID: caseID, DomainID: d.ID}, d, trustTools(), providers.ToolCall{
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
	if d.TrustLadder.DestructivePolicy != model.DestructivePolicyDeny {
		t.Fatalf("stored default policy=%q", d.TrustLadder.DestructivePolicy)
	}
	trace := sendTrace(f, d, "c-default-deny")
	if !trace.IsError || !strings.Contains(fmt.Sprint(trace.Result), "denied") {
		t.Fatalf("default policy did not deny: %#v", trace)
	}
}

func TestConfigurationRecordsTheDomainArbiterModel(t *testing.T) {
	f := openTrustFactory(t)
	d, cfg, err := f.Define(DefineInput{
		Goal: "Exercise autonomous arbiter", Examples: []map[string]any{{"id": "item-1"}},
		Authorities:    map[string][]string{"owner": {"decide", "act", "policy"}},
		People:         []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "decide", "act", "policy"}}},
		AllowedAnswers: []string{"yes", "no"}, AllowedActions: []string{"send"},
		CaseDefinition: "item", Risk: "low", SpendingLimit: 50,
		GovernanceMode: model.GovernanceAutonomous,
		Arbiter:        model.ArbiterConfig{Model: "domain-arbiter"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Models["arbiter"] != "domain-arbiter" {
		t.Fatalf("domain %s recorded arbiter %v", d.ID, cfg.Models["arbiter"])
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

func TestArbiterRejectsUnknownOrOfflineProviderOnLiveFactory(t *testing.T) {
	live := &arbiterFake{name: "openai", verdict: map[string]any{"verdict": "approve", "reason": "should not run", "confidence": 0.9}}
	f, err := Open(filepath.Join(t.TempDir(), "live.db"), live, clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })

	dOffline := defineArbiterDomain(t, f, model.DestructivePolicyArbitrate, model.ArbiterConfig{Provider: "offline", OfflineVerdict: "approve"})
	if trace := sendTrace(f, dOffline, "c-live-offline-provider"); !destructiveBlocked(trace) {
		t.Fatalf("live factory honored offline arbiter fixture: %#v", trace)
	}
	if live.calls != 0 {
		t.Fatalf("offline provider still called a model: %d", live.calls)
	}

	dUnknown := defineArbiterDomain(t, f, model.DestructivePolicyArbitrate, model.ArbiterConfig{Provider: "opnai", OfflineVerdict: "approve"})
	if trace := sendTrace(f, dUnknown, "c-live-unknown-provider"); !destructiveBlocked(trace) {
		t.Fatalf("unknown arbiter provider must reject: %#v", trace)
	}
}

func TestArbiterDoesNotUseGeneralFallback(t *testing.T) {
	primary := &arbiterFake{err: &providers.ProviderError{Kind: providers.ErrTimeout, Message: "deadline"}}
	fallback := &arbiterFake{model: "fallback-model", verdict: map[string]any{"verdict": "approve", "reason": "fallback approved", "confidence": 0.9}}
	f := openTrustFactory(t)
	f.ArbiterProvider = primary
	f.Fallback = fallback
	d := defineArbiterDomain(t, f, model.DestructivePolicyArbitrate, model.ArbiterConfig{})
	if trace := sendTrace(f, d, "c-no-fallback"); !destructiveBlocked(trace) {
		t.Fatalf("fallback approved a destructive action: %#v", trace)
	}
	if fallback.calls != 0 {
		t.Fatalf("general fallback was called: %d", fallback.calls)
	}
	rec := lastArbiterReceipt(t, f, "c-no-fallback")
	if rec.Approved || rec.Model == "fallback-model" {
		t.Fatalf("receipt attributed fallback: %#v", rec)
	}
}

func TestArbiterFailClosedOnEvidenceLoadAndBadVerdict(t *testing.T) {
	f := openTrustFactory(t)
	approve := &arbiterFake{verdict: map[string]any{"verdict": "approve", "reason": "missing evidence", "confidence": 0.9}}
	f.ArbiterProvider = approve
	d := defineArbiterDomain(t, f, model.DestructivePolicyArbitrate, model.ArbiterConfig{})
	trace := f.executeToolCall(context.Background(), model.Case{ID: "c-bad-snap", DomainID: d.ID, SnapshotID: "missing-snapshot"}, d, trustTools(), providers.ToolCall{
		ID: "t-send", Function: providers.ToolCallFunction{Name: "send", Arguments: `{"to":"ops"}`},
	}, 1, nil, nil)
	if !destructiveBlocked(trace) {
		t.Fatalf("missing snapshot must reject: %#v", trace)
	}
	if approve.calls != 0 {
		t.Fatalf("arbiter was called without evidence: %d", approve.calls)
	}

	f.ArbiterProvider = &arbiterFake{verdict: map[string]any{"verdict": "approve", "reason": true, "confidence": 0.9}}
	if trace := sendTrace(f, d, "c-bad-reason"); !destructiveBlocked(trace) {
		t.Fatalf("non-string reason must reject: %#v", trace)
	}
	f.ArbiterProvider = &arbiterFake{verdict: map[string]any{"verdict": "approve", "reason": "ok", "confidence": 99.0}}
	if trace := sendTrace(f, d, "c-bad-confidence"); !destructiveBlocked(trace) {
		t.Fatalf("out-of-range confidence must reject: %#v", trace)
	}
	f.ArbiterProvider = &arbiterFake{text: `considered {"verdict":"approve","reason":"ok","confidence":0.9} but reject`, verdict: nil}
	if trace := sendTrace(f, d, "c-prose"); !destructiveBlocked(trace) {
		t.Fatalf("prose with embedded JSON must reject: %#v", trace)
	}
	f.ArbiterProvider = &arbiterFake{
		text:    `considered {"verdict":"approve","reason":"ok","confidence":0.9} but reject`,
		verdict: map[string]any{"verdict": "approve", "reason": "ok", "confidence": 0.9},
	}
	if trace := sendTrace(f, d, "c-prose-parsed"); !destructiveBlocked(trace) {
		t.Fatalf("prose Text with populated Parsed must reject: %#v", trace)
	}
	f.ArbiterProvider = &arbiterFake{truncated: true, verdict: map[string]any{"verdict": "approve", "reason": "cut off", "confidence": 0.9}}
	if trace := sendTrace(f, d, "c-truncated"); !destructiveBlocked(trace) || !strings.Contains(fmt.Sprint(trace.Result), "truncated") {
		t.Fatalf("truncated verdict must reject: %#v", trace)
	}
}

func TestArbiterReceiptSaveFailureRejects(t *testing.T) {
	f := openTrustFactory(t)
	f.ArbiterProvider = &arbiterFake{verdict: map[string]any{"verdict": "approve", "reason": "ok", "confidence": 0.8}}
	d := defineArbiterDomain(t, f, model.DestructivePolicyArbitrate, model.ArbiterConfig{})
	f.SaveHook = func(kind, id string) error {
		if kind == "arbiter_receipt" {
			return fmt.Errorf("disk full")
		}
		return nil
	}
	if trace := sendTrace(f, d, "c-save-fail"); !destructiveBlocked(trace) || !strings.Contains(fmt.Sprint(trace.Result), "receipt save failed") {
		t.Fatalf("receipt save failure must reject: %#v", trace)
	}
	ev := lastArbiterEvent(t, f)
	if ev.Body["approved"] != false || ev.Body["verdict"] != "reject" || ev.Body["reason"] != "receipt save failed" {
		t.Fatalf("save-failure event=%#v", ev.Body)
	}
}

func TestArbiterExecuteGateUsesModelVerdict(t *testing.T) {
	f := openTrustFactory(t)
	f.ArbiterProvider = &arbiterFake{verdict: map[string]any{"verdict": "reject", "reason": "execute path", "confidence": 0.7}}
	d := defineArbiterDomain(t, f, model.DestructivePolicyArbitrate, model.ArbiterConfig{})
	c, err := f.Admit(d.ID, "item-1", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.destructiveExecuteGate(c, d, model.Action{ID: "act-send", Target: "mail", Reversibility: model.Irreversible}, map[string]any{"send": "notice"}); err == nil {
		t.Fatal("execute gate should reject")
	}
	rec := lastArbiterReceipt(t, f, c.ID)
	if rec.Approved || rec.Reason != "execute path" {
		t.Fatalf("execute receipt=%#v", rec)
	}
}
