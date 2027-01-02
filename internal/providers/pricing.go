package providers

import "strings"

// ModelPrice is USD per million tokens for one catalog entry.
type ModelPrice struct {
	PromptUSDPerMillion     float64
	CompletionUSDPerMillion float64
	// CachedUSDPerMillion is for prompt tokens read from the cache. Zero means
	// unknown, and then they cost as much as other prompt tokens.
	CachedUSDPerMillion float64
	// Long is set when a long prompt makes the whole call cost more.
	Long *LongPrompt
}

// LongPrompt multiplies the prices of a call from a prompt size on. Cached
// tokens follow the prompt.
type LongPrompt struct {
	From               int
	Prompt, Completion float64
}

var (
	longOpenAI = &LongPrompt{From: 272_001, Prompt: 2, Completion: 1.5}
	longGemini = &LongPrompt{From: 200_001, Prompt: 2, Completion: 1.5}
	longGrok   = &LongPrompt{From: 200_000, Prompt: 2, Completion: 2}
	longHaiku  = &LongPrompt{From: 100_001, Prompt: 5, Completion: 5}
)

// cacheWrite is what Claude, and OpenAI from GPT-5.6 on, charge for a prompt
// token that goes into the cache, as a multiple of the prompt price.
const cacheWrite = 1.25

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
	"gpt-6.3-astra":            {PromptUSDPerMillion: 8.00, CompletionUSDPerMillion: 40.00, CachedUSDPerMillion: 0.40, Long: longOpenAI},
	"gpt-6.2-sol":              {PromptUSDPerMillion: 2.00, CompletionUSDPerMillion: 10.00, CachedUSDPerMillion: 0.10, Long: longOpenAI},
	"gpt-6.1-terra":            {PromptUSDPerMillion: 1.00, CompletionUSDPerMillion: 5.00, CachedUSDPerMillion: 0.05, Long: longOpenAI},
	"gpt-6-luna":               {PromptUSDPerMillion: 0.10, CompletionUSDPerMillion: 0.50, CachedUSDPerMillion: 0.01, Long: longOpenAI},
	"claude-fable-5-2":         {PromptUSDPerMillion: 8.00, CompletionUSDPerMillion: 40.00, CachedUSDPerMillion: 0.20},
	"claude-fable-5-1":         {PromptUSDPerMillion: 10.00, CompletionUSDPerMillion: 50.00, CachedUSDPerMillion: 0.25},
	"claude-fable-5":           {PromptUSDPerMillion: 10.00, CompletionUSDPerMillion: 50.00, CachedUSDPerMillion: 1.00},
	"claude-opus-5-6":          {PromptUSDPerMillion: 4.00, CompletionUSDPerMillion: 20.00, CachedUSDPerMillion: 0.20},
	"claude-opus-5-5":          {PromptUSDPerMillion: 4.00, CompletionUSDPerMillion: 20.00, CachedUSDPerMillion: 0.20},
	"claude-opus-5":            {PromptUSDPerMillion: 5.00, CompletionUSDPerMillion: 25.00, CachedUSDPerMillion: 0.50},
	"claude-opus-4-8":          {PromptUSDPerMillion: 5.00, CompletionUSDPerMillion: 25.00, CachedUSDPerMillion: 0.50},
	"claude-opus-4-7":          {PromptUSDPerMillion: 5.00, CompletionUSDPerMillion: 25.00, CachedUSDPerMillion: 0.50},
	"claude-opus-4-6":          {PromptUSDPerMillion: 5.00, CompletionUSDPerMillion: 25.00, CachedUSDPerMillion: 0.50},
	"claude-opus-4-5":          {PromptUSDPerMillion: 5.00, CompletionUSDPerMillion: 25.00, CachedUSDPerMillion: 0.50},
	"claude-sonnet-5-6":        {PromptUSDPerMillion: 2.00, CompletionUSDPerMillion: 10.00, CachedUSDPerMillion: 0.10},
	"claude-sonnet-5-5":        {PromptUSDPerMillion: 2.00, CompletionUSDPerMillion: 10.00, CachedUSDPerMillion: 0.10},
	"claude-sonnet-5":          {PromptUSDPerMillion: 2.00, CompletionUSDPerMillion: 10.00, CachedUSDPerMillion: 0.20},
	"claude-sonnet-4-6":        {PromptUSDPerMillion: 3.00, CompletionUSDPerMillion: 15.00, CachedUSDPerMillion: 0.30},
	"claude-haiku-5-5":         {PromptUSDPerMillion: 0.10, CompletionUSDPerMillion: 0.50, CachedUSDPerMillion: 0.01, Long: longHaiku},
	"claude-haiku-4-5":         {PromptUSDPerMillion: 1.00, CompletionUSDPerMillion: 5.00, CachedUSDPerMillion: 0.10},
	"gemini-4-argon":           {PromptUSDPerMillion: 4.00, CompletionUSDPerMillion: 20.00},
	"gemini-3.8-flash":         {PromptUSDPerMillion: 1.50, CompletionUSDPerMillion: 7.50, CachedUSDPerMillion: 0.15},
	"gemini-3.6-flash":         {PromptUSDPerMillion: 1.50, CompletionUSDPerMillion: 7.50, CachedUSDPerMillion: 0.15},
	"gemini-3.5-flash":         {PromptUSDPerMillion: 1.50, CompletionUSDPerMillion: 9.00},
	"gemini-3.5-flash-lite":    {PromptUSDPerMillion: 0.30, CompletionUSDPerMillion: 2.50, CachedUSDPerMillion: 0.03},
	"gemini-3.1-pro-preview":   {PromptUSDPerMillion: 2.00, CompletionUSDPerMillion: 12.00, CachedUSDPerMillion: 0.20, Long: longGemini},
	"gemini-3.1-flash-lite":    {PromptUSDPerMillion: 0.25, CompletionUSDPerMillion: 1.50, CachedUSDPerMillion: 0.025},
	"gemini-3-flash-preview":   {PromptUSDPerMillion: 0.50, CompletionUSDPerMillion: 3.00, CachedUSDPerMillion: 0.05},
	"gemini-2.5-flash":         {PromptUSDPerMillion: 0.30, CompletionUSDPerMillion: 2.50},
	"gemini-2.5-flash-lite":    {PromptUSDPerMillion: 0.10, CompletionUSDPerMillion: 0.40, CachedUSDPerMillion: 0.01},
	"gemini-2.5-pro":           {PromptUSDPerMillion: 1.25, CompletionUSDPerMillion: 10.00},
	"claude-3-5-haiku-latest":  {PromptUSDPerMillion: 0.80, CompletionUSDPerMillion: 4.00},
	"claude-3-5-sonnet-latest": {PromptUSDPerMillion: 3.00, CompletionUSDPerMillion: 15.00},
	"claude-3-7-sonnet-latest": {PromptUSDPerMillion: 3.00, CompletionUSDPerMillion: 15.00},
	"claude-sonnet-4-0":        {PromptUSDPerMillion: 3.00, CompletionUSDPerMillion: 15.00, CachedUSDPerMillion: 0.30},
	"claude-opus-4-0":          {PromptUSDPerMillion: 15.00, CompletionUSDPerMillion: 75.00, CachedUSDPerMillion: 1.50},
	"gemini-2.0-flash":         {PromptUSDPerMillion: 0.10, CompletionUSDPerMillion: 0.40},
	// Many hosts serve these open models. These are the makers' own prices.
	// DeepSeek charges half as much outside its peak hours.
	"deepseek-v4.1-flash-1214": {PromptUSDPerMillion: 0.30, CompletionUSDPerMillion: 1.20},
	"deepseek-v4-pro-0813":     {PromptUSDPerMillion: 1.32, CompletionUSDPerMillion: 3.96},
	"kimi-k3.1-pro":            {PromptUSDPerMillion: 2.00, CompletionUSDPerMillion: 10.00},
	"mistral-large-4-0":        {PromptUSDPerMillion: 0.70, CompletionUSDPerMillion: 2.10},
	"grok-4.7":                 {PromptUSDPerMillion: 2.00, CompletionUSDPerMillion: 6.00, CachedUSDPerMillion: 0.50, Long: longGrok},
	"grok-4.6":                 {PromptUSDPerMillion: 2.00, CompletionUSDPerMillion: 6.00, CachedUSDPerMillion: 0.50, Long: longGrok},
	"grok-4.5":                 {PromptUSDPerMillion: 2.00, CompletionUSDPerMillion: 6.00, CachedUSDPerMillion: 0.30, Long: longGrok},
	"grok-4.3":                 {PromptUSDPerMillion: 1.25, CompletionUSDPerMillion: 2.50, CachedUSDPerMillion: 0.20, Long: longGrok},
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

// priceAdjustment is how far the list price of one call is from its tokens at
// the plain prompt and completion prices. Cached tokens make it cheaper. Cache
// writes and long prompts make it dearer. It is zero when the provider says
// what it charged.
func priceAdjustment(model string, u Usage) float64 {
	price, ok := LookupPrice(model)
	if !ok || u.CostUSD > 0 {
		return 0
	}
	long := LongPrompt{Prompt: 1, Completion: 1}
	if price.Long != nil && u.PromptTokens >= price.Long.From {
		long = *price.Long
	}
	cached := price.CachedUSDPerMillion
	if cached == 0 {
		cached = price.PromptUSDPerMillion
	}
	read, write := float64(u.CacheReadInputTokens), float64(u.CacheCreationInputTokens)
	prompt, completion := float64(u.PromptTokens), float64(u.CompletionTokens)
	fresh := max(0, prompt-read-write)
	real := long.Prompt*((fresh+write*cacheWrite)*price.PromptUSDPerMillion+read*cached) + long.Completion*completion*price.CompletionUSDPerMillion
	return (real - prompt*price.PromptUSDPerMillion - completion*price.CompletionUSDPerMillion) / 1_000_000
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
