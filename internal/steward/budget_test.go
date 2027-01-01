package steward

import (
	"context"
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
