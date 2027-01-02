package steward

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestParallelCallsCannotPassTheLimitTogether(t *testing.T) {
	ctx, budget := WithBudget(context.Background(), 1, func(usage providers.Usage, modelID string) float64 { return 0 })
	held, err := budget.Take(TeamCalls)
	if err != nil {
		t.Fatal(err)
	}
	first := make(chan error)
	go func() {
		_, err := budget.Take(TeamCalls)
		first <- err
	}()
	select {
	case <-first:
		t.Fatal("a second call started before the first showed its price")
	case <-time.After(50 * time.Millisecond):
	}
	budget.Pay(TeamCalls, held, 0.4)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	budget.Pay(TeamCalls, 0.4, 0)
	if held, err = budget.Take(TeamCalls); err != nil || held != 0.4 {
		t.Fatalf("held %v err %v", held, err)
	}
	waited := make(chan error)
	go func() {
		_, err := budget.Take(TeamCalls)
		waited <- err
	}()
	select {
	case <-waited:
		t.Fatal("a third call did not wait")
	case <-time.After(50 * time.Millisecond):
	}
	budget.Pay(TeamCalls, held, 0.1)
	if err := <-waited; err != nil {
		t.Fatalf("the money that came back was not used: %v", err)
	}
	budget.Pay(TeamCalls, 0.4, 0.4)
	if budget.Exceeded() != nil || ctx.Err() != nil {
		t.Fatal("the build stopped before a call was refused")
	}
	if _, err := budget.Take(TeamCalls); err == nil || budget.Exceeded() == nil || ctx.Err() == nil {
		t.Fatal("a call that does not fit went ahead")
	}
	if budget.Total() > 1 {
		t.Fatalf("spent %v", budget.Total())
	}
}

func TestACallWithTokensAndNoCostStillCounts(t *testing.T) {
	ctx, budget := WithBudget(context.Background(), 0.05, func(usage providers.Usage, modelID string) float64 {
		return 0.01 * float64(usage.TotalTokens)
	})
	provider := PaidByBuild(ctx, tokenOnlyProvider{}, StewardCalls)
	if _, err := provider.Complete(ctx, providers.Request{}); err != nil {
		t.Fatal(err)
	}
	if budget.Total() != 0.1 {
		t.Fatalf("tokens were not priced: spent %v", budget.Total())
	}
	if _, err := provider.Complete(ctx, providers.Request{}); err == nil || budget.Exceeded() == nil {
		t.Fatal("a priced token call did not stop the build")
	}
}

type tokenOnlyProvider struct{}

func (tokenOnlyProvider) Name() string { return "tokens" }
func (tokenOnlyProvider) Complete(context.Context, providers.Request) (providers.Response, error) {
	return providers.Response{Usage: providers.Usage{TotalTokens: 10}}, nil
}

func TestBuildLimitsRefuseZeroAndKeepTheDefaults(t *testing.T) {
	t.Setenv(DefaultBuildLimitEnv, "")
	limit, err := DefaultBuildLimitUSD()
	if err != nil || limit != 25 {
		t.Fatalf("unset default: %v %v", limit, err)
	}
	t.Setenv(DefaultBuildLimitEnv, "40")
	limit, err = DefaultBuildLimitUSD()
	if err != nil || limit != 40 {
		t.Fatalf("configured default: %v %v", limit, err)
	}
	for _, raw := range []string{"0", "-3", "nope", "Inf"} {
		t.Setenv(DefaultBuildLimitEnv, raw)
		if _, err := DefaultBuildLimitUSD(); err == nil || !strings.Contains(err.Error(), DefaultBuildLimitEnv) {
			t.Fatalf("%q should be refused: %v", raw, err)
		}
	}
	if err := CheckBuildSpendingLimit(0); err == nil {
		t.Fatal("a zero spending limit was accepted")
	}
	t.Setenv(DefaultBuildTokensEnv, "")
	tokens, err := DefaultBuildTokens()
	if err != nil || tokens != DefaultTokens {
		t.Fatalf("unset tokens: %v %v", tokens, err)
	}
	if err := CheckBuildTokenLimit(0); err == nil {
		t.Fatal("a zero token limit was accepted")
	}
}

type brokenOnce struct {
	reply providers.Response
	err   error
	calls int
}

func (p *brokenOnce) Name() string { return "broken-once" }
func (p *brokenOnce) Complete(context.Context, providers.Request) (providers.Response, error) {
	if p.calls++; p.calls == 1 {
		return p.reply, p.err
	}
	return providers.Response{Text: "ok", Usage: providers.Usage{TotalTokens: 10}}, nil
}

func TestAFailedFreeCallIsNotAKnownPrice(t *testing.T) {
	cost := func(usage providers.Usage, _ string) float64 { return 0.01 * float64(usage.TotalTokens) }
	for name, tc := range map[string]struct {
		worker brokenOnce
		known  bool
	}{
		"error":               {worker: brokenOnce{err: errors.New("down")}},
		"failed without one":  {worker: brokenOnce{reply: providers.Response{Failed: true}}},
		"failed but was paid": {worker: brokenOnce{reply: providers.Response{Usage: providers.Usage{TotalTokens: 5}}, err: errors.New("cut off")}, known: true},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, budget := WithBudget(context.Background(), 1, cost)
			provider := PaidByBuild(ctx, &tc.worker, TeamCalls)
			_, _ = provider.Complete(ctx, providers.Request{})
			if budget.known[TeamCalls] != tc.known || budget.running != 0 {
				t.Fatalf("known %v, running %d", budget.known[TeamCalls], budget.running)
			}
			if _, err := provider.Complete(ctx, providers.Request{}); err != nil {
				t.Fatal(err)
			}
			if held, err := budget.Take(TeamCalls); err != nil || held != 0.1 {
				t.Fatalf("the next call sets aside %v, %v", held, err)
			}
		})
	}
}

type unansweredProvider struct{ tokenOnlyProvider }

func (unansweredProvider) Complete(context.Context, providers.Request) (providers.Response, error) {
	return providers.Response{Usage: providers.Usage{UnansweredPromptTokens: 10, UnansweredCompletionTokens: 90}}, errors.New("timed out")
}

// A build pays for a call that was never answered, but does not expect the next
// call to cost as much.
func TestABuildPaysForACallWithoutAnAnswer(t *testing.T) {
	ctx, budget := WithBudget(context.Background(), 10, func(usage providers.Usage, _ string) float64 {
		_, unanswered := usage.SplitUnanswered()
		return 0.01 * float64(unanswered.TotalTokens)
	})
	if _, err := PaidByBuild(ctx, unansweredProvider{}, StewardCalls).Complete(ctx, providers.Request{}); err == nil {
		t.Fatal("the call should have failed")
	}
	if spent := budget.Total(); math.Abs(spent-1) > 1e-9 {
		t.Fatalf("spent %v, want 1", spent)
	}
	if held, err := budget.Take(StewardCalls); err != nil || held != 0 {
		t.Fatalf("held %v %v", held, err)
	}
}
