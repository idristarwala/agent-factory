package providers_test

import (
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
	prompt, completion, ok := providers.TokenRatesUSD("claude-3-5-haiku-latest")
	if !ok || prompt <= 0 || completion <= prompt {
		t.Fatalf("rates prompt=%v completion=%v ok=%v", prompt, completion, ok)
	}
}
