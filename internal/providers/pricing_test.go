package providers_test

import (
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestLookupPriceCatalogAndPrefix(t *testing.T) {
	price, ok := providers.LookupPrice("gpt-4o-mini")
	if !ok || price.PromptUSDPerMillion <= 0 {
		t.Fatalf("price=%#v ok=%v", price, ok)
	}
	if _, ok := providers.LookupPrice("openai/gpt-4o-mini"); !ok {
		t.Fatal("prefixed id should resolve")
	}
	if _, ok := providers.LookupPrice("offline"); ok {
		t.Fatal("offline should not be priced")
	}
	prompt, completion, ok := providers.TokenRatesUSD("claude-haiku-5-5")
	if !ok || prompt <= 0 || completion <= prompt {
		t.Fatalf("rates prompt=%v completion=%v ok=%v", prompt, completion, ok)
	}
}

func TestLookupPriceTakesTheLongestMatch(t *testing.T) {
	for id, want := range map[string]float64{
		"gpt-4o-mini-2024-07-18":                0.15,
		"gemini-3.5-flash-lite":                 0.30,
		"google/gemini-3.5-flash-lite-001":      0.30,
		"claude-opus-5-6":                       4.00,
		"anthropic/claude-haiku-5.5":            0.10,
		"x-ai/grok-4.7":                         2.00,
		"openrouter/anthropic/claude-haiku-5.5": 0.10,
		"gpt-6-luna":                            0.10,
	} {
		price, ok := providers.LookupPrice(id)
		if !ok || price.PromptUSDPerMillion != want {
			t.Errorf("%s: price=%v ok=%v, want %v", id, price.PromptUSDPerMillion, ok, want)
		}
	}
}

func TestDefaultModelsAreCurrentAndPriced(t *testing.T) {
	for _, kind := range []string{"openai", "anthropic", "gemini", "xai"} {
		t.Setenv(strings.ToUpper(kind)+"_MODEL", "")
		id := providers.ModelOf(providers.SelectNamed(kind, "", "", "test-key", "worker"))
		if _, ok := providers.LookupPrice(id); !ok {
			t.Errorf("%s default %q has no price", kind, id)
		}
		if id == "gpt-4o-mini" || id == "claude-3-5-haiku-latest" || id == "gemini-2.0-flash" || id == "grok-2-latest" {
			t.Errorf("%s default %q is shut down", kind, id)
		}
	}
}

func TestThinkingModelsGetRoomToAnswer(t *testing.T) {
	for id, want := range map[string]bool{"claude-haiku-5-5": true, "grok-4.3": true, "x-ai/grok-4.7": true, "gemini-3.5-flash-lite": false, "gpt-4o-mini": false,
		"claude-opus-5-6": true, "claude-sonnet-5": true, "claude-opus-4-8": false, "gemini-3.8-flash": true, "google/gemini-4-argon": true, "gemini-2.5-flash-lite": false, "gemini-2.0-flash": false,
		"claude-haiku-5.5": true, "openrouter/anthropic/claude-haiku-5.5": true, "gpt-6-luna": true, "gpt-5.4-mini": true, "openai/gpt-6.1-sol": true, "o3-mini": true, "gpt-50": false} {
		if got := providers.IsReasoningModel(id); got != want {
			t.Errorf("%s: reasoning=%v, want %v", id, got, want)
		}
	}
}
