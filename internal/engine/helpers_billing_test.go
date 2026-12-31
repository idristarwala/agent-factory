package engine

import (
	"bytes"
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
