package providers

import "strings"

// ModelPrice is USD per million tokens for one catalog entry.
type ModelPrice struct {
	PromptUSDPerMillion     float64
	CompletionUSDPerMillion float64
}

// Catalog prices are maintained built-in defaults. Domain.UnitCosts override them.
var usdCatalog = map[string]ModelPrice{
	"gpt-4o":                   {PromptUSDPerMillion: 2.50, CompletionUSDPerMillion: 10.00},
	"gpt-4o-mini":              {PromptUSDPerMillion: 0.15, CompletionUSDPerMillion: 0.60},
	"gpt-4.1":                  {PromptUSDPerMillion: 2.00, CompletionUSDPerMillion: 8.00},
	"gpt-4.1-mini":             {PromptUSDPerMillion: 0.40, CompletionUSDPerMillion: 1.60},
	"gpt-4.1-nano":             {PromptUSDPerMillion: 0.10, CompletionUSDPerMillion: 0.40},
	"o1":                       {PromptUSDPerMillion: 15.00, CompletionUSDPerMillion: 60.00},
	"o1-mini":                  {PromptUSDPerMillion: 1.10, CompletionUSDPerMillion: 4.40},
	"o3":                       {PromptUSDPerMillion: 2.00, CompletionUSDPerMillion: 8.00},
	"o3-mini":                  {PromptUSDPerMillion: 1.10, CompletionUSDPerMillion: 4.40},
	"o4-mini":                  {PromptUSDPerMillion: 1.10, CompletionUSDPerMillion: 4.40},
	"gpt-5":                    {PromptUSDPerMillion: 1.25, CompletionUSDPerMillion: 10.00},
	"gpt-6.3-astra":            {PromptUSDPerMillion: 8.00, CompletionUSDPerMillion: 40.00},
	"gpt-6.2-sol":              {PromptUSDPerMillion: 2.00, CompletionUSDPerMillion: 10.00},
	"gpt-6.1-terra":            {PromptUSDPerMillion: 1.00, CompletionUSDPerMillion: 5.00},
	"gpt-6-luna":               {PromptUSDPerMillion: 0.10, CompletionUSDPerMillion: 0.50},
	"claude-fable-5-2":         {PromptUSDPerMillion: 8.00, CompletionUSDPerMillion: 40.00},
	"claude-fable-5-1":         {PromptUSDPerMillion: 10.00, CompletionUSDPerMillion: 50.00},
	"claude-fable-5":           {PromptUSDPerMillion: 10.00, CompletionUSDPerMillion: 50.00},
	"claude-opus-5-6":          {PromptUSDPerMillion: 4.00, CompletionUSDPerMillion: 20.00},
	"claude-opus-5-5":          {PromptUSDPerMillion: 4.00, CompletionUSDPerMillion: 20.00},
	"claude-opus-5":            {PromptUSDPerMillion: 5.00, CompletionUSDPerMillion: 25.00},
	"claude-opus-4-8":          {PromptUSDPerMillion: 5.00, CompletionUSDPerMillion: 25.00},
	"claude-opus-4-7":          {PromptUSDPerMillion: 5.00, CompletionUSDPerMillion: 25.00},
	"claude-opus-4-6":          {PromptUSDPerMillion: 5.00, CompletionUSDPerMillion: 25.00},
	"claude-opus-4-5":          {PromptUSDPerMillion: 5.00, CompletionUSDPerMillion: 25.00},
	"claude-sonnet-5-6":        {PromptUSDPerMillion: 2.00, CompletionUSDPerMillion: 10.00},
	"claude-sonnet-5-5":        {PromptUSDPerMillion: 2.00, CompletionUSDPerMillion: 10.00},
	"claude-sonnet-5":          {PromptUSDPerMillion: 2.00, CompletionUSDPerMillion: 10.00},
	"claude-sonnet-4-6":        {PromptUSDPerMillion: 3.00, CompletionUSDPerMillion: 15.00},
	"claude-haiku-5-5":         {PromptUSDPerMillion: 0.10, CompletionUSDPerMillion: 0.50},
	"claude-haiku-4-5":         {PromptUSDPerMillion: 1.00, CompletionUSDPerMillion: 5.00},
	"gemini-4-argon":           {PromptUSDPerMillion: 4.00, CompletionUSDPerMillion: 20.00},
	"gemini-3.8-flash":         {PromptUSDPerMillion: 1.50, CompletionUSDPerMillion: 7.50},
	"gemini-3.6-flash":         {PromptUSDPerMillion: 1.50, CompletionUSDPerMillion: 7.50},
	"gemini-3.5-flash":         {PromptUSDPerMillion: 1.50, CompletionUSDPerMillion: 9.00},
	"gemini-3.5-flash-lite":    {PromptUSDPerMillion: 0.30, CompletionUSDPerMillion: 2.50},
	"gemini-3.1-pro-preview":   {PromptUSDPerMillion: 2.00, CompletionUSDPerMillion: 12.00},
	"gemini-3.1-flash-lite":    {PromptUSDPerMillion: 0.25, CompletionUSDPerMillion: 1.50},
	"gemini-3-flash-preview":   {PromptUSDPerMillion: 0.50, CompletionUSDPerMillion: 3.00},
	"gemini-2.5-flash":         {PromptUSDPerMillion: 0.30, CompletionUSDPerMillion: 2.50},
	"gemini-2.5-flash-lite":    {PromptUSDPerMillion: 0.10, CompletionUSDPerMillion: 0.40},
	"gemini-2.5-pro":           {PromptUSDPerMillion: 1.25, CompletionUSDPerMillion: 10.00},
	"claude-3-5-haiku-latest":  {PromptUSDPerMillion: 0.80, CompletionUSDPerMillion: 4.00},
	"claude-3-5-sonnet-latest": {PromptUSDPerMillion: 3.00, CompletionUSDPerMillion: 15.00},
	"claude-3-7-sonnet-latest": {PromptUSDPerMillion: 3.00, CompletionUSDPerMillion: 15.00},
	"claude-sonnet-4-0":        {PromptUSDPerMillion: 3.00, CompletionUSDPerMillion: 15.00},
	"claude-opus-4-0":          {PromptUSDPerMillion: 15.00, CompletionUSDPerMillion: 75.00},
	"gemini-2.0-flash":         {PromptUSDPerMillion: 0.10, CompletionUSDPerMillion: 0.40},
	"grok-4.7":                 {PromptUSDPerMillion: 2.00, CompletionUSDPerMillion: 6.00},
	"grok-4.6":                 {PromptUSDPerMillion: 2.00, CompletionUSDPerMillion: 6.00},
	"grok-4.5":                 {PromptUSDPerMillion: 2.00, CompletionUSDPerMillion: 6.00},
	"grok-4.3":                 {PromptUSDPerMillion: 1.25, CompletionUSDPerMillion: 2.50},
	"grok-2-latest":            {PromptUSDPerMillion: 2.00, CompletionUSDPerMillion: 10.00},
	"grok-3":                   {PromptUSDPerMillion: 3.00, CompletionUSDPerMillion: 15.00},
	"grok-3-mini":              {PromptUSDPerMillion: 0.30, CompletionUSDPerMillion: 0.50},
	"grok-4":                   {PromptUSDPerMillion: 3.00, CompletionUSDPerMillion: 15.00},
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
	// A dated or suffixed id takes the price of the longest catalog id it extends.
	best := ""
	for id := range usdCatalog {
		if len(id) > len(best) && (strings.HasSuffix(key, "/"+id) || strings.HasPrefix(key, id+"-")) {
			best = id
		}
	}
	price, ok := usdCatalog[best]
	return price, ok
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
	n = strings.TrimPrefix(n, "openrouter/")
	n = strings.TrimPrefix(n, "openai/")
	n = strings.TrimPrefix(n, "anthropic/")
	n = strings.TrimPrefix(n, "xai/")
	n = strings.TrimPrefix(n, "x-ai/")
	n = strings.TrimPrefix(n, "google/")
	if strings.HasPrefix(n, "claude-") {
		// Gateways write claude-haiku-5.5 for claude-haiku-5-5.
		n = strings.ReplaceAll(n, ".", "-")
	}
	return n
}
