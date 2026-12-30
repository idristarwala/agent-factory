package engine_test

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

type issue402Provider struct {
	mu      sync.Mutex
	calls   int
	tokens  []int
	prompts []string
	fn      func(n int, req providers.Request) (providers.Response, error)
}

func (p *issue402Provider) Name() string { return "openai-compatible" }

func (p *issue402Provider) Model() string { return "mock" }

func (p *issue402Provider) Complete(_ context.Context, req providers.Request) (providers.Response, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	p.tokens = append(p.tokens, req.MaxTokens)
	p.prompts = append(p.prompts, req.Instructions)
	return p.fn(p.calls, req)
}

func openScripted(t *testing.T, p providers.Provider) *engine.Factory {
	t.Helper()
	f, err := engine.Open(filepath.Join(t.TempDir(), "issue402.db"), p, clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func validAnswer(req providers.Request) providers.Response {
	cited := []any{}
	if facts, ok := req.Snapshot["facts"].([]any); ok {
		for _, item := range facts {
			if m, ok := item.(map[string]any); ok {
				if id, ok := m["id"].(string); ok {
					cited = append(cited, id)
				}
			}
		}
	}
	parsed := map[string]any{"answer": "complete", "reasons": []any{"ok"}, "doubt": 0.1, "cited_evidence": cited}
	return providers.Response{Text: fmt.Sprint(parsed), Parsed: parsed, FinishReason: "stop"}
}

func TestTruncationRetryEscalatesAndSucceeds(t *testing.T) {
	live := &issue402Provider{fn: func(n int, req providers.Request) (providers.Response, error) {
		if n == 1 {
			return providers.Response{
				Text: `{"answer":"comp`, Truncated: true, FinishReason: "length",
				Usage: providers.Usage{PromptTokens: 12, CompletionTokens: 8192, ReasoningTokens: 8000, TotalTokens: 8204},
			}, nil
		}
		if req.MaxTokens < 16384 {
			t.Fatalf("retry max_tokens=%d", req.MaxTokens)
		}
		return validAnswer(req), nil
	}}
	f := openScripted(t, live)
	d := define(t, f)
	attach(f, d.ID)
	c, err := f.Admit(d.ID, "parcel-1", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Observe(c.ID, nil); err != nil {
		t.Fatal(err)
	}
	prop, err := f.Propose(c.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if prop.Answer != "complete" {
		t.Fatalf("answer=%v", prop.Answer)
	}
	if live.calls != 2 {
		t.Fatalf("calls=%d", live.calls)
	}
}

func TestTruncationRetryHonorsEscalationCap(t *testing.T) {
	live := &issue402Provider{fn: func(n int, req providers.Request) (providers.Response, error) {
		return providers.Response{Text: `{"answer":"comp`, Truncated: true, FinishReason: "length"}, nil
	}}
	f := openScripted(t, live)
	d, _, err := f.Define(engine.DefineInput{
		Goal: "parcel", Authorities: map[string][]string{"owner": {"decide"}, "clerk": {"decide"}},
		People: []model.Person{owner()}, AllowedAnswers: []string{"complete", "incomplete", "cannot_answer"},
		CaseDefinition: "parcel", Risk: "low", SpendingLimit: 50, HMax: 0.05, ExpertTimeLimit: 20,
		RandomReviewRate: engine.Float64Ptr(-1), MaxTokens: 16384,
		Sources: []map[string]any{{"name": "weight"}, {"name": "destination"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	attach(f, d.ID)
	c, _ := f.Admit(d.ID, "parcel-1", nil, "")
	_, _ = f.Observe(c.ID, nil)
	if _, err := f.Propose(c.ID, ""); err == nil || !strings.Contains(err.Error(), "truncated") {
		t.Fatalf("expected truncated refusal, got %v", err)
	}
	if live.calls != 2 {
		t.Fatalf("capped budget should try one compact recovery, calls=%d tokens=%v", live.calls, live.tokens)
	}
	if !strings.Contains(live.prompts[1], "Truncation recovery") {
		t.Fatalf("recovery prompt missing: %s", live.prompts[1])
	}
}

func TestTruncationRetryRespectsCaseBudget(t *testing.T) {
	live := &issue402Provider{fn: func(n int, req providers.Request) (providers.Response, error) {
		return providers.Response{Text: `{"answer":"comp`, Truncated: true, FinishReason: "length"}, nil
	}}
	f := openScripted(t, live)
	d, _, err := f.Define(engine.DefineInput{
		Goal: "parcel", Authorities: map[string][]string{"owner": {"decide"}, "clerk": {"decide"}},
		People: []model.Person{owner()}, AllowedAnswers: []string{"complete", "incomplete", "cannot_answer"},
		CaseDefinition: "parcel", Risk: "low", SpendingLimit: 1, HMax: 0.05, ExpertTimeLimit: 20,
		RandomReviewRate: engine.Float64Ptr(-1),
		Sources:          []map[string]any{{"name": "weight"}, {"name": "destination"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	attach(f, d.ID)
	c, _ := f.Admit(d.ID, "parcel-1", nil, "")
	_, _ = f.Observe(c.ID, nil)
	if _, err := f.Propose(c.ID, ""); err == nil || !strings.Contains(err.Error(), "truncated") {
		t.Fatalf("expected budget-blocked truncation, got %v", err)
	}
	if live.calls != 1 {
		t.Fatalf("retry should stop when the case budget is exhausted, calls=%d", live.calls)
	}
}

func TestTruncationRecoverySucceedsAfterEscalation(t *testing.T) {
	live := &issue402Provider{fn: func(n int, req providers.Request) (providers.Response, error) {
		if n < 3 {
			return providers.Response{
				Text: `{"answer":"comp`, Truncated: true, FinishReason: "length",
				Usage: providers.Usage{PromptTokens: 12, CompletionTokens: 64, ReasoningTokens: 60, TotalTokens: 76},
			}, nil
		}
		if !strings.Contains(req.Instructions, "Truncation recovery") {
			t.Fatalf("recovery prompt missing: %s", req.Instructions)
		}
		if req.ReasoningEffort != "none" || !req.SkipTruncationRetry {
			t.Fatalf("recovery request effort=%q skip=%v", req.ReasoningEffort, req.SkipTruncationRetry)
		}
		return validAnswer(req), nil
	}}
	f := openScripted(t, live)
	d := define(t, f)
	attach(f, d.ID)
	c, err := f.Admit(d.ID, "parcel-1", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Observe(c.ID, nil); err != nil {
		t.Fatal(err)
	}
	prop, err := f.Propose(c.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if prop.Answer != "complete" || !prop.Complete {
		t.Fatalf("proposal=%#v", prop)
	}
	if live.calls != 3 {
		t.Fatalf("calls=%d tokens=%v", live.calls, live.tokens)
	}
	if live.tokens[1] <= live.tokens[0] {
		t.Fatalf("expected token escalation before recovery, tokens=%v", live.tokens)
	}
	events, err := f.Store.Events()
	if err != nil {
		t.Fatal(err)
	}
	var sawRetry, sawRecovery bool
	var usageEvents int
	for _, ev := range events {
		switch ev.Kind {
		case "truncation_retry":
			sawRetry = true
		case "truncation_recovery":
			sawRecovery = true
		case "model_call":
			usageEvents++
		}
	}
	if !sawRetry || !sawRecovery {
		t.Fatalf("missing recovery events retry=%v recovery=%v", sawRetry, sawRecovery)
	}
	if usageEvents < 3 {
		t.Fatalf("expected usage recorded for every attempt, model_call=%d", usageEvents)
	}
}

func TestTruncationRecoveryFinalFailureNeverAcceptsIncomplete(t *testing.T) {
	live := &issue402Provider{fn: func(n int, req providers.Request) (providers.Response, error) {
		parsed := map[string]any{"answer": "complete", "reasons": []any{"partial"}, "doubt": 0.9, "cited_evidence": []any{}}
		return providers.Response{
			Text: `{"answer":"complete"`, Parsed: parsed, Truncated: true, FinishReason: "length",
			Usage: providers.Usage{PromptTokens: 8, CompletionTokens: 64, ReasoningTokens: 60, TotalTokens: 72},
		}, nil
	}}
	f := openScripted(t, live)
	d := define(t, f)
	attach(f, d.ID)
	c, _ := f.Admit(d.ID, "parcel-1", nil, "")
	_, _ = f.Observe(c.ID, nil)
	prop, err := f.Propose(c.ID, "")
	if err == nil || !strings.Contains(err.Error(), "truncated") {
		t.Fatalf("expected truncated refusal, got prop=%#v err=%v", prop, err)
	}
	if prop.Complete || prop.ID != "" {
		t.Fatalf("truncated output must not become a proposal: %#v", prop)
	}
	if live.calls != 3 {
		t.Fatalf("expected escalate then one recovery, calls=%d", live.calls)
	}
	got, getErr := f.CaseForCritic(c.ID)
	if getErr != nil {
		t.Fatal(getErr)
	}
	if got.ProposalID != "" {
		t.Fatalf("case stored a proposal from truncated output: %s", got.ProposalID)
	}
}

func TestTruncationRecoveryRespectsCaseBudget(t *testing.T) {
	live := &issue402Provider{fn: func(n int, req providers.Request) (providers.Response, error) {
		return providers.Response{Text: `{"answer":"comp`, Truncated: true, FinishReason: "length"}, nil
	}}
	f := openScripted(t, live)
	d, _, err := f.Define(engine.DefineInput{
		Goal: "parcel", Authorities: map[string][]string{"owner": {"decide"}, "clerk": {"decide"}},
		People: []model.Person{owner()}, AllowedAnswers: []string{"complete", "incomplete", "cannot_answer"},
		CaseDefinition: "parcel", Risk: "low", SpendingLimit: 2, HMax: 0.05, ExpertTimeLimit: 20,
		RandomReviewRate: engine.Float64Ptr(-1),
		Sources:          []map[string]any{{"name": "weight"}, {"name": "destination"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	attach(f, d.ID)
	c, _ := f.Admit(d.ID, "parcel-1", nil, "")
	_, _ = f.Observe(c.ID, nil)
	if _, err := f.Propose(c.ID, ""); err == nil || !strings.Contains(err.Error(), "truncated") {
		t.Fatalf("expected budget-blocked truncation, got %v", err)
	}
	if live.calls != 2 {
		t.Fatalf("recovery should stop when the remaining budget cannot pay for it, calls=%d", live.calls)
	}
}

func TestCitationRepairRetrySucceeds(t *testing.T) {
	live := &issue402Provider{fn: func(n int, req providers.Request) (providers.Response, error) {
		if n == 1 {
			parsed := map[string]any{"answer": "complete", "reasons": []any{"guess"}, "doubt": 0.2, "cited_evidence": []any{"ev_does_not_exist"}}
			return providers.Response{Text: fmt.Sprint(parsed), Parsed: parsed}, nil
		}
		if !strings.Contains(req.Instructions, "ev_does_not_exist") || !strings.Contains(req.Instructions, "Valid evidence IDs") {
			t.Fatalf("repair prompt missing details: %s", req.Instructions)
		}
		return validAnswer(req), nil
	}}
	f := openScripted(t, live)
	d := define(t, f)
	attach(f, d.ID)
	c, _ := f.Admit(d.ID, "parcel-1", nil, "")
	_, _ = f.Observe(c.ID, nil)
	prop, err := f.Propose(c.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if prop.Answer != "complete" {
		t.Fatalf("answer=%v", prop.Answer)
	}
	if live.calls != 2 {
		t.Fatalf("calls=%d", live.calls)
	}
}

func TestCitationRepairPersistentInvalidFailsCleanly(t *testing.T) {
	live := &issue402Provider{fn: func(n int, req providers.Request) (providers.Response, error) {
		parsed := map[string]any{"answer": "complete", "reasons": []any{"guess"}, "doubt": 0.2, "cited_evidence": []any{"ev_does_not_exist"}}
		return providers.Response{Text: fmt.Sprint(parsed), Parsed: parsed}, nil
	}}
	f := openScripted(t, live)
	d := define(t, f)
	attach(f, d.ID)
	c, _ := f.Admit(d.ID, "parcel-1", nil, "")
	_, _ = f.Observe(c.ID, nil)
	if _, err := f.Propose(c.ID, ""); err == nil || !strings.Contains(err.Error(), "cites evidence that does not exist") {
		t.Fatalf("expected citation refusal, got %v", err)
	}
	if live.calls != 2 {
		t.Fatalf("expected one repair retry, calls=%d", live.calls)
	}
}

func TestProposeRateLimitIsTyped(t *testing.T) {
	live := &issue402Provider{fn: func(n int, req providers.Request) (providers.Response, error) {
		return providers.Response{}, &providers.ProviderError{Kind: providers.ErrRate, Message: "provider status 429"}
	}}
	f := openScripted(t, live)
	d := define(t, f)
	attach(f, d.ID)
	c, _ := f.Admit(d.ID, "parcel-1", nil, "")
	_, _ = f.Observe(c.ID, nil)
	_, err := f.Propose(c.ID, "")
	if err == nil || !errs.IsRateLimited(err) {
		t.Fatalf("expected rate limited error, got %v", err)
	}
}
