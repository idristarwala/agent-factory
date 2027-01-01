package engine

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestUsageCostDoesNotDoubleBillOpenAIReasoningTokens(t *testing.T) {
	d := model.Domain{UnitCosts: map[string]float64{"prompt_token": 0.01, "completion_token": 0.02}}
	usage := providers.Usage{PromptTokens: 10, CompletionTokens: 8, ReasoningTokens: 5, TotalTokens: 18}
	got := usageCost(d, usage, 0)
	want := 10*0.01 + 8*0.02
	if got != want {
		t.Fatalf("cost=%v want %v", got, want)
	}

	tokenOnly := model.Domain{UnitCosts: map[string]float64{"token": 0.001}}
	usage.TotalTokens = 0
	got = usageCost(tokenOnly, usage, 0)
	want = 18 * 0.001
	if got < want-1e-12 || got > want+1e-12 {
		t.Fatalf("fallback total cost=%v want %v", got, want)
	}

	catalog := model.Domain{}
	usage = providers.Usage{PromptTokens: 1_000_000, CompletionTokens: 1_000_000, TotalTokens: 2_000_000}
	got = usageCostModel(catalog, usage, 0, "gpt-4o-mini")
	want = 0.15 + 0.60
	if got < want-1e-9 || got > want+1e-9 {
		t.Fatalf("catalog cost=%v want %v", got, want)
	}
}

func TestAModelWithoutAPriceWarnsOnce(t *testing.T) {
	var logs bytes.Buffer
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(before) })
	usage := providers.Usage{PromptTokens: 10, CompletionTokens: 10, TotalTokens: 20}
	for range 2 {
		if got := usageCostModel(model.Domain{}, usage, 0, "model-nobody-priced"); got < 0.0019 {
			t.Fatalf("an unknown price must count high, got %v", got)
		}
	}
	if got := strings.Count(logs.String(), "model=model-nobody-priced"); got != 1 {
		t.Fatalf("warned %d times: %s", got, logs.String())
	}
	usageCostModel(model.Domain{}, usage, 0, "gpt-6-luna")
	if strings.Contains(logs.String(), "gpt-6-luna") {
		t.Fatal("warned about a model with a price")
	}
}

func TestCachedTokensLowerTheListPriceOnly(t *testing.T) {
	usage := providers.Usage{PromptTokens: 1_000_000, CacheReadInputTokens: 1_000_000, AdjustUSD: -3.8}
	sum := toProviderUsage(addProviderUsage(addProviderUsage(model.TokenUsage{}, usage), usage))
	if got := usageCostModel(model.Domain{}, sum, 0, "claude-opus-5-6"); got < 0.399 || got > 0.401 {
		t.Errorf("two cached calls cost %v, want 0.40", got)
	}
	mixed := providers.AddUsage(usage, providers.Usage{PromptTokens: 10, CostUSD: 1})
	if got := usageCostModel(model.Domain{}, mixed, 0, "claude-opus-5-6"); got < 1.199 || got > 1.201 {
		t.Errorf("a cached call and a reported charge cost %v, want 1.20", got)
	}
	own := model.Domain{UnitCosts: map[string]float64{"prompt_token": 0.000001}}
	if got := usageCostModel(own, usage, 0, "claude-opus-5-6"); got < 0.999 || got > 1.001 {
		t.Errorf("unit costs gave %v, want 1", got)
	}
}

func TestACheckpointKeepsThePriceAdjustment(t *testing.T) {
	// A long Claude prompt, and a write to its cache, cost more than the list price.
	usage := providers.Usage{PromptTokens: 101_000, CompletionTokens: 100, TotalTokens: 101_100, CacheCreationInputTokens: 50_000, AdjustUSD: 0.0406}
	stored := func(payload map[string]any) map[string]any {
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		var out map[string]any
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	want := usageCostModel(model.Domain{}, usage, 0, "claude-haiku-5-5")
	resumed := responseFromCheckpoint(stored(checkpointFromResponse(providers.Response{Usage: usage})))
	if got := usageCostModel(model.Domain{}, resumed.Usage, 0, "claude-haiku-5-5"); got != want || got < usage.AdjustUSD {
		t.Errorf("a resumed call costs %v, want %v", got, want)
	}
	trace := traceFromCheckpoint(stored(checkpointFromTrace(model.ToolTrace{Usage: &model.TokenUsage{AdjustUSD: 0.0406}})), 1, providers.ToolCall{})
	if trace.Usage == nil || trace.Usage.AdjustUSD != 0.0406 {
		t.Errorf("a resumed tool call lost the adjustment: %+v", trace.Usage)
	}
}
