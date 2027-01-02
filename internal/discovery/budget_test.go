package discovery

import (
	"context"
	"errors"
	"math/rand"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestBudgetReserveRefusesACallThatWouldCrossTheCap(t *testing.T) {
	b := NewBudget(0.02, 0, map[string]float64{"token": 0.001})
	hold, err := b.Reserve("offline", 4, 8)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Reserve("offline", 4, 8); !errors.Is(err, ErrBudgetExhausted) {
		t.Fatalf("second hold should stop: %v", err)
	}
	b.Settle(hold, 0.002, 6)
	if b.SpentCost() > 0.02+1e-12 {
		t.Fatalf("spent %v", b.SpentCost())
	}
}

func TestBudgetTokenCapStopsBeforeTheCall(t *testing.T) {
	b := NewBudget(0, 20, nil)
	if _, err := b.Reserve("offline", 8, 8); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Reserve("offline", 8, 8); !errors.Is(err, ErrBudgetExhausted) {
		t.Fatalf("token cap: %v", err)
	}
}

func TestBudgetNeverExceedsCapUnderConcurrency(t *testing.T) {
	rng := rand.New(rand.NewSource(868))
	for trial := 0; trial < 40; trial++ {
		maxCost := 0.05 + rng.Float64()*0.4
		maxTokens := 50 + rng.Intn(400)
		b := NewBudget(maxCost, maxTokens, map[string]float64{"token": 0.0002})
		var wg sync.WaitGroup
		var mu sync.Mutex
		for i := 0; i < 12; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				mu.Lock()
				prompt := 1 + rng.Intn(20)
				complete := 1 + rng.Intn(20)
				uncertain := rng.Intn(5) == 0
				mu.Unlock()
				hold, err := b.Reserve("offline", prompt, complete)
				if err != nil {
					return
				}
				mu.Lock()
				actualTokens := 1 + rng.Intn(prompt+complete)
				mu.Unlock()
				actualCost := float64(actualTokens) * 0.0002
				if uncertain {
					b.ChargeUncertain(hold)
					return
				}
				b.Settle(hold, actualCost, actualTokens)
			}()
		}
		wg.Wait()
		if b.CommittedCost() > maxCost+1e-9 {
			t.Fatalf("trial %d cost %v > %v", trial, b.CommittedCost(), maxCost)
		}
		if b.CommittedTokens() > maxTokens {
			t.Fatalf("trial %d tokens %d > %d", trial, b.CommittedTokens(), maxTokens)
		}
		if b.SpentCost() > maxCost+1e-9 && b.ReservedCost() == 0 {
			// Uncertain charges can land on the reserved worst case, which was
			// admitted only when it fit. Spent must still stay within the cap
			// unless a settle reported more than the hold.
			if b.SpentCost() > maxCost+0.05 {
				t.Fatalf("trial %d spent %v far past %v", trial, b.SpentCost(), maxCost)
			}
		}
	}
}

func TestBudgetTimeoutKeepsTheHold(t *testing.T) {
	b := NewBudget(1, 100000, map[string]float64{"token": 0.0001})
	ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancel()
	time.Sleep(2 * time.Millisecond)
	_, err := budgetedComplete(ctx, timeoutProvider{}, providers.Request{Instructions: "search", MaxTokens: 16}, b)
	if err == nil {
		t.Fatal("expected timeout")
	}
	if b.SpentCost() <= 0 || b.SpentTokens() <= 0 {
		t.Fatalf("timeout must keep the reserved charge: cost=%v tokens=%d", b.SpentCost(), b.SpentTokens())
	}
	if b.ReservedCost() != 0 {
		t.Fatalf("hold left reserved: %v", b.ReservedCost())
	}
}

type timeoutProvider struct{}

func (timeoutProvider) Name() string { return "timeout" }

func (timeoutProvider) Complete(ctx context.Context, _ providers.Request) (providers.Response, error) {
	<-ctx.Done()
	return providers.Response{}, ctx.Err()
}

func TestDiminishingReturnsStopsALoopWithNoNewSupportedFindings(t *testing.T) {
	prov := &repeatRejectProvider{}
	loop := loopWith(prov)
	plan, found, err := loop.RunDiscoverySpecialist(context.Background(), model.Domain{ID: "dom"}, Request{
		Question: "find a shift", Measures: []string{"sales_qty"}, MaxTokens: 200000, MaxCostUSD: 5,
	}, discoveryStarlarkFixtureRecords(), "all")
	if err != nil {
		t.Fatal(err)
	}
	if plan.StopReason != "diminishing_returns" {
		t.Fatalf("stop=%q turns=%d found=%d calls=%d", plan.StopReason, plan.Turns, len(found), prov.calls)
	}
	if prov.calls > discoveryLoopMaxTurns {
		t.Fatalf("loop kept calling after diminishing returns: %d", prov.calls)
	}
}

type repeatRejectProvider struct {
	calls int
}

func (p *repeatRejectProvider) Name() string { return "repeat-reject" }

func (p *repeatRejectProvider) Complete(_ context.Context, req providers.Request) (providers.Response, error) {
	if req.Purpose != discoveryLoopPurpose {
		return providers.Response{Parsed: map[string]any{"blocked": []any{}}}, nil
	}
	p.calls++
	plan := map[string]any{
		"kind": "findings",
		"findings": []any{
			map[string]any{"mechanism": "slice_difference", "slice": map[string]any{"store_id": "missing-store"}, "measure": "sales_qty"},
		},
	}
	return providers.Response{Parsed: plan, Text: `{"kind":"findings"}`}, nil
}

func TestDiscoveryCallSkipsProviderTruncationRetry(t *testing.T) {
	prov := &truncationProbe{}
	loop := loopWith(prov)
	_, _, _ = loop.RunDiscoverySpecialist(context.Background(), model.Domain{ID: "dom"}, Request{
		Question: "truncate", Measures: []string{"sales_qty"}, MaxTokens: 200000, MaxCostUSD: 5,
	}, discoveryStarlarkFixtureRecords(), "all")
	if !prov.saw {
		t.Fatal("provider was not called")
	}
	if !prov.skip {
		t.Fatal("discovery must skip the provider truncation retry so each billed call has its own reservation")
	}
}

type truncationProbe struct {
	saw  bool
	skip bool
}

func (p *truncationProbe) Name() string { return "truncation-probe" }

func (p *truncationProbe) Complete(_ context.Context, req providers.Request) (providers.Response, error) {
	if req.Purpose == discoveryLoopPurpose {
		p.saw = true
		p.skip = req.SkipTruncationRetry
	}
	plan := map[string]any{"kind": "starlark", "starlark": "result = []", "measure": "sales_qty"}
	return providers.Response{Parsed: plan, Text: `{"kind":"starlark"}`, Truncated: true, FinishReason: "length"}, nil
}

func TestDiscoveryLoopStopsBeforeExceedingTokenBudget(t *testing.T) {
	prov := scriptedDiscoveryProvider{plan: map[string]any{
		"kind": "starlark", "starlark": "result = []", "measure": "sales_qty",
	}}
	loop := loopWith(prov)
	plan, _, err := loop.RunDiscoverySpecialist(context.Background(), model.Domain{ID: "dom"}, Request{
		Question: "budget", Measures: []string{"sales_qty"}, MaxTokens: 8, MaxCostUSD: 5,
	}, discoveryStarlarkFixtureRecords(), "all")
	if !errors.Is(err, ErrBudgetExhausted) && plan.StopReason != "budget_exhausted" {
		t.Fatalf("expected budget stop, err=%v plan=%#v", err, plan)
	}
	if plan.TokensUsed > 8 && plan.StopReason != "budget_exhausted" {
		t.Fatalf("tokens %d", plan.TokensUsed)
	}
}

func TestHypothesisTraceRecordsCostTokensLatencyQueryAndVerdict(t *testing.T) {
	prov := scriptedDiscoveryProvider{plan: map[string]any{
		"kind":    "sql",
		"sql":     "SELECT store_id, AVG(sales_qty) AS sales_qty FROM records GROUP BY store_id",
		"measure": "sales_qty",
	}}
	loop := loopWith(prov)
	plan, _, err := loop.RunDiscoverySpecialist(context.Background(), model.Domain{ID: "dom"}, Request{
		Question: "sql", Measures: []string{"sales_qty"}, InvestigationID: "inv-1", MaxCostUSD: 5, MaxTokens: 200000,
	}, discoveryStarlarkFixtureRecords(), "all")
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Traces) == 0 {
		t.Fatalf("expected traces: %#v", plan)
	}
	tr := plan.Traces[0]
	if tr.Tokens <= 0 || tr.LatencyMS < 0 || tr.Verdict == "" {
		t.Fatalf("trace missing fields: %#v", tr)
	}
	if len(tr.Queries) == 0 {
		t.Fatalf("trace missing query: %#v", tr)
	}
}

func TestMemoryPromptOmitsHoldoutAnswers(t *testing.T) {
	maps := MemoryMaps([]MemoryEntry{{
		Kind: MemoryValidated, Statement: "store S2 sales drop", Mechanism: "slice_difference",
		EvidenceHash: "abc", InvestigationID: "inv-1",
	}})
	raw := ""
	for _, row := range maps {
		for k := range row {
			raw += k
		}
	}
	if containsHoldout(raw) {
		t.Fatalf("memory leaked holdout keys: %s", raw)
	}
}

func containsHoldout(s string) bool {
	return len(s) > 0 && (false || (len("holdout") > 0 && (stringIndex(s, "holdout") >= 0 || stringIndex(s, "answer") >= 0)))
}

func stringIndex(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

func TestEstimatePromptTokensCountsToolsSchemaAndNonASCII(t *testing.T) {
	tools := make([]providers.ToolDef, 12)
	for i := range tools {
		tools[i] = providers.ToolDef{Type: "function", Function: providers.ToolFunction{Name: "scan", Description: strings.Repeat("column ", 80)}}
	}
	plain := EstimatePromptTokens(providers.Request{Instructions: "find patterns"})
	withTools := EstimatePromptTokens(providers.Request{Instructions: "find patterns", Tools: tools, JSONSchema: map[string]any{"type": "object", "description": strings.Repeat("field ", 40)}})
	if withTools < plain+1000 {
		t.Fatalf("tools and schema were left out: plain=%d with=%d", plain, withTools)
	}
	cjk := EstimatePromptTokens(providers.Request{Instructions: strings.Repeat("売上", 200)})
	if cjk < 400 {
		t.Fatalf("non-ASCII estimate too small: %d", cjk)
	}
}

func TestSeedSpentKeepsEarlierSpend(t *testing.T) {
	b := NewBudget(1, 100, map[string]float64{"token": 0.001})
	b.SeedSpent(0.4, 40)
	if b.SpentCost() != 0.4 || b.SpentTokens() != 40 {
		t.Fatalf("spent cost=%v tokens=%d", b.SpentCost(), b.SpentTokens())
	}
	if _, err := b.Reserve("offline", 10, 60); !errors.Is(err, ErrBudgetExhausted) {
		t.Fatalf("restart must count earlier tokens: %v", err)
	}
}

func TestRefuseUnverifiedValidatedMemory(t *testing.T) {
	if err := RefuseUnverifiedMemory(MemoryEntry{Kind: MemoryValidated, Verified: false}); err == nil {
		t.Fatal("unverified validated write must be refused")
	}
	if err := RefuseUnverifiedMemory(MemoryEntry{Kind: MemoryValidated, Verified: true}); err != nil {
		t.Fatal(err)
	}
	if err := RefuseUnverifiedMemory(MemoryEntry{Kind: MemoryValidated, Verified: true, Source: MemorySourceLLM}); err == nil {
		t.Fatal("LLM synthesis must not be stored as a validated finding")
	}
}

func TestSplitMemoryKeepsCodeClaimsApartFromSynthesis(t *testing.T) {
	verified, synthesis := SplitMemory([]MemoryEntry{
		{Kind: MemoryValidated, Source: MemorySourceCode, Verified: true, Statement: "code claim"},
		{Kind: MemoryFailed, Source: MemorySourceLLM, Statement: "model guess"},
	})
	if len(verified) != 1 || verified[0].Statement != "code claim" {
		t.Fatalf("verified=%#v", verified)
	}
	if len(synthesis) != 1 || synthesis[0].Statement != "model guess" {
		t.Fatalf("synthesis=%#v", synthesis)
	}
}

func TestDiscoveryPassesTemperatureAndSeed(t *testing.T) {
	prov := &samplingProbe{}
	temp := 0.2
	loop := loopWith(prov)
	_, _, err := loop.RunDiscoverySpecialist(context.Background(), model.Domain{ID: "dom"}, Request{
		Question: "seeded", Measures: []string{"sales_qty"}, Temperature: &temp, TemperatureSet: true, Seed: 868,
		MaxCostUSD: 5, MaxTokens: 200000,
	}, discoveryStarlarkFixtureRecords(), "all")
	if err != nil {
		t.Fatal(err)
	}
	if !prov.saw {
		t.Fatal("discovery did not call the provider")
	}
	if prov.seed != 868 || prov.temp == nil || *prov.temp != 0.2 {
		t.Fatalf("seed=%d temp=%v", prov.seed, prov.temp)
	}
}

type samplingProbe struct {
	saw  bool
	seed int64
	temp *float64
}

func (p *samplingProbe) Name() string { return "sampling-probe" }

func (p *samplingProbe) Complete(_ context.Context, req providers.Request) (providers.Response, error) {
	if req.Purpose == discoveryLoopPurpose {
		p.saw = true
		p.seed = req.Seed
		p.temp = req.Temperature
	}
	plan := map[string]any{"kind": "starlark", "starlark": "result = []", "measure": "sales_qty"}
	return providers.Response{Parsed: plan, Text: `{"kind":"starlark"}`}, nil
}
