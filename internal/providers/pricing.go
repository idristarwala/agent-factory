package providers

import "strings"

// ModelPrice is USD per million tokens for one catalog entry.
type ModelPrice struct {
	PromptUSDPerMillion     float64
	CompletionUSDPerMillion float64
}

// Catalog prices are maintained built-in defaults. Domain.UnitCosts override them.
var usdCatalog = map[string]ModelPrice{
	"gpt-4o":                       {PromptUSDPerMillion: 2.50, CompletionUSDPerMillion: 10.00},
	"gpt-4o-mini":                  {PromptUSDPerMillion: 0.15, CompletionUSDPerMillion: 0.60},
	"gpt-4.1":                      {PromptUSDPerMillion: 2.00, CompletionUSDPerMillion: 8.00},
	"gpt-4.1-mini":                 {PromptUSDPerMillion: 0.40, CompletionUSDPerMillion: 1.60},
	"gpt-4.1-nano":                 {PromptUSDPerMillion: 0.10, CompletionUSDPerMillion: 0.40},
	"o1":                           {PromptUSDPerMillion: 15.00, CompletionUSDPerMillion: 60.00},
	"o1-mini":                      {PromptUSDPerMillion: 1.10, CompletionUSDPerMillion: 4.40},
	"o3":                           {PromptUSDPerMillion: 2.00, CompletionUSDPerMillion: 8.00},
	"o3-mini":                      {PromptUSDPerMillion: 1.10, CompletionUSDPerMillion: 4.40},
	"o4-mini":                      {PromptUSDPerMillion: 1.10, CompletionUSDPerMillion: 4.40},
	"gpt-5":                        {PromptUSDPerMillion: 1.25, CompletionUSDPerMillion: 10.00},
	"claude-3-5-haiku-latest":      {PromptUSDPerMillion: 0.80, CompletionUSDPerMillion: 4.00},
	"claude-3-5-sonnet-latest":     {PromptUSDPerMillion: 3.00, CompletionUSDPerMillion: 15.00},
	"claude-3-7-sonnet-latest":     {PromptUSDPerMillion: 3.00, CompletionUSDPerMillion: 15.00},
	"claude-sonnet-4-0":            {PromptUSDPerMillion: 3.00, CompletionUSDPerMillion: 15.00},
	"claude-opus-4-0":              {PromptUSDPerMillion: 15.00, CompletionUSDPerMillion: 75.00},
	"gemini-2.0-flash":             {PromptUSDPerMillion: 0.10, CompletionUSDPerMillion: 0.40},
	"gemini-2.5-flash":             {PromptUSDPerMillion: 0.15, CompletionUSDPerMillion: 0.60},
	"gemini-2.5-pro":               {PromptUSDPerMillion: 1.25, CompletionUSDPerMillion: 10.00},
	"google/gemini-2.5-flash-lite": {PromptUSDPerMillion: 0.10, CompletionUSDPerMillion: 0.40},
	"grok-2-latest":                {PromptUSDPerMillion: 2.00, CompletionUSDPerMillion: 10.00},
	"grok-3":                       {PromptUSDPerMillion: 3.00, CompletionUSDPerMillion: 15.00},
	"grok-3-mini":                  {PromptUSDPerMillion: 0.30, CompletionUSDPerMillion: 0.50},
	"grok-4":                       {PromptUSDPerMillion: 3.00, CompletionUSDPerMillion: 15.00},
}

// LookupPrice returns the built-in USD catalog entry for a model id.
func LookupPrice(model string) (ModelPrice, bool) {
	key := normalizeModelID(model)
	if key == "" {
		return ModelPrice{}, false
	}
	if price, ok := usdCatalog[key]; ok {
		return price, true
	}
	for id, price := range usdCatalog {
		if strings.HasSuffix(key, "/"+id) || strings.HasPrefix(key, id+"-") {
			return price, true
		}
	}
	return ModelPrice{}, false
}

// TokenRatesUSD returns per-token USD rates from the catalog.
func TokenRatesUSD(model string) (prompt, completion float64, ok bool) {
	price, found := LookupPrice(model)
	if !found {
		return 0, 0, false
	}
	return price.PromptUSDPerMillion / 1_000_000, price.CompletionUSDPerMillion / 1_000_000, true
}

// CatalogModels lists maintained catalog ids.
func CatalogModels() []string {
	out := make([]string, 0, len(usdCatalog))
	for id := range usdCatalog {
		out = append(out, id)
	}
	return out
}

func normalizeModelID(model string) string {
	n := strings.ToLower(strings.TrimSpace(model))
	n = strings.TrimPrefix(n, "openai/")
	n = strings.TrimPrefix(n, "anthropic/")
	n = strings.TrimPrefix(n, "xai/")
	return n
}
