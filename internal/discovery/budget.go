package discovery

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sync"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

// ErrBudgetExhausted is returned when a discovery model call cannot reserve
// its worst-case cost or tokens without crossing the run cap.
var ErrBudgetExhausted = errors.New("discovery budget exhausted")

const unpricedTokenUSD = 0.0001

// Hold is one reserved worst-case charge for a model call that has not settled.
type Hold struct {
	CostUSD      float64
	Tokens       int
	PromptTokens int
	MaxTokens    int
	Model        string
	DomainHold   string
}

// Budget enforces hard cost and token caps for one discovery run.
// Reserve happens before the call. Settle records the actual charge.
// Concurrent callers share one mutex, so two holds cannot together exceed the cap.
type Budget struct {
	mu             sync.Mutex
	maxCost        float64
	maxTokens      int
	spentCost      float64
	spentTokens    int
	reservedCost   float64
	reservedTokens int
	stopped        bool
	reason         string
	heldBack       float64
	unitCosts      map[string]float64
	domainReserve  func(float64) (string, error)
	domainSettle   func(id string, reserved, actual float64, uncertain bool)
	domainHolds    map[string]string
}

// NewBudget returns a run budget. A non-positive cost or token cap is treated
// as no cap of that kind; the other cap still applies.
func NewBudget(maxCostUSD float64, maxTokens int, unitCosts map[string]float64) *Budget {
	copied := map[string]float64{}
	for k, v := range unitCosts {
		copied[k] = v
	}
	return &Budget{maxCost: maxCostUSD, maxTokens: maxTokens, unitCosts: copied, domainHolds: map[string]string{}}
}

// Enforced reports whether the run has a cap that Reserve will refuse to cross. A
// long loop needs one.
func (b *Budget) Enforced() bool {
	return b != nil && (b.MaxCost() > 0 || b.MaxTokens() > 0)
}

// SeedSpent records spend from an earlier process so a restart cannot spend the cap again.
func (b *Budget) SeedSpent(cost float64, tokens int) {
	if b == nil {
		return
	}
	if cost < 0 {
		cost = 0
	}
	if tokens < 0 {
		tokens = 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if cost > b.spentCost {
		b.spentCost = cost
	}
	if tokens > b.spentTokens {
		b.spentTokens = tokens
	}
	if b.maxCost > 0 && b.spentCost > b.maxCost+1e-12 {
		b.stopped = true
		b.reason = "max_cost_usd"
	}
	if b.maxTokens > 0 && b.spentTokens > b.maxTokens {
		b.stopped = true
		b.reason = "max_tokens"
	}
}

// BindDomainHold attaches the durable domain reservation used by other model calls.
// A refused domain hold stops the discovery call before it runs.
func (b *Budget) BindDomainHold(reserve func(float64) (string, error), settle func(id string, reserved, actual float64, uncertain bool)) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.domainReserve = reserve
	b.domainSettle = settle
	if b.domainHolds == nil {
		b.domainHolds = map[string]string{}
	}
}

// EstimatePromptTokens is a conservative token count for reservation.
// It includes instructions, snapshot, tools, schema, messages, and lessons.
// ASCII is counted at four bytes per token. Other bytes count as one token
// each, so Japanese and Chinese are not under-counted.
func EstimatePromptTokens(req providers.Request) int {
	tokens := estimateTextTokens(req.Instructions)
	if req.Snapshot != nil {
		if raw, err := json.Marshal(req.Snapshot); err == nil {
			tokens += estimateTextTokens(string(raw))
		}
	}
	if len(req.Tools) > 0 {
		if raw, err := json.Marshal(req.Tools); err == nil {
			tokens += estimateTextTokens(string(raw))
		}
	}
	if req.JSONSchema != nil {
		if raw, err := json.Marshal(req.JSONSchema); err == nil {
			tokens += estimateTextTokens(string(raw))
		}
	}
	tokens += estimateTextTokens(req.JSONSchemaName)
	for _, msg := range req.Messages {
		tokens += estimateTextTokens(msg.Role) + estimateTextTokens(msg.Content) + estimateTextTokens(msg.Name)
	}
	for _, lesson := range req.Lessons {
		tokens += estimateTextTokens(lesson)
	}
	if tokens < 1 {
		tokens = 1
	}
	return tokens + 16
}

func estimateTextTokens(s string) int {
	ascii, other := 0, 0
	for i := 0; i < len(s); i++ {
		if s[i] < 0x80 {
			ascii++
		} else {
			other++
		}
	}
	return (ascii+3)/4 + other
}

// WorstCaseUsage is the prompt estimate plus the completion cap.
func WorstCaseUsage(promptTokens, maxTokens int) providers.Usage {
	if promptTokens < 0 {
		promptTokens = 0
	}
	if maxTokens < 0 {
		maxTokens = 0
	}
	return providers.Usage{
		PromptTokens:     promptTokens,
		CompletionTokens: maxTokens,
		TotalTokens:      promptTokens + maxTokens,
	}
}

// PriceUsage returns the catalog or domain price of one usage record.
func PriceUsage(modelID string, usage providers.Usage, unitCosts map[string]float64) float64 {
	d := model.Domain{UnitCosts: unitCosts}
	return priceUsage(d, usage, modelID)
}

func priceUsage(d model.Domain, usage providers.Usage, modelID string) float64 {
	total := usage.TotalTokens
	if total == 0 {
		total = usage.PromptTokens + usage.CompletionTokens
	}
	promptRate := d.UnitCosts["prompt_token"]
	completionRate := d.UnitCosts["completion_token"]
	tokenRate := d.UnitCosts["token"]
	if promptRate == 0 && completionRate == 0 && tokenRate == 0 {
		if catalogPrompt, catalogCompletion, ok := providers.TokenRatesUSD(modelID); ok {
			return math.Max(0, float64(usage.PromptTokens)*catalogPrompt+float64(usage.CompletionTokens)*catalogCompletion)
		}
		tokenRate = unpricedTokenUSD
	}
	if tokenRate > 0 && promptRate == 0 && completionRate == 0 {
		return float64(total) * tokenRate
	}
	return float64(usage.PromptTokens)*promptRate + float64(usage.CompletionTokens)*completionRate
}

// WorstCaseCost is the catalog price of the prompt plus max_tokens.
func WorstCaseCost(modelID string, promptTokens, maxTokens int, unitCosts map[string]float64) float64 {
	return PriceUsage(modelID, WorstCaseUsage(promptTokens, maxTokens), unitCosts)
}

// Reserve holds the worst-case cost and tokens of one call. It refuses the
// call when the hold would cross either cap.
func (b *Budget) Reserve(modelID string, promptTokens, maxTokens int) (Hold, error) {
	if b == nil {
		return Hold{CostUSD: WorstCaseCost(modelID, promptTokens, maxTokens, nil), Tokens: promptTokens + maxTokens, PromptTokens: promptTokens, MaxTokens: maxTokens, Model: modelID}, nil
	}
	cost := WorstCaseCost(modelID, promptTokens, maxTokens, b.unitCosts)
	tokens := promptTokens + maxTokens
	if tokens < 0 {
		tokens = 0
	}
	b.mu.Lock()
	if b.stopped {
		reason := b.reason
		b.mu.Unlock()
		return Hold{}, fmt.Errorf("%w: %s", ErrBudgetExhausted, reason)
	}
	if b.maxCost > 0 && b.spentCost+b.reservedCost+cost > b.maxCost*(1-b.heldBack)+1e-12 {
		b.stopped = true
		b.reason = "max_cost_usd"
		b.mu.Unlock()
		return Hold{}, fmt.Errorf("%w: max_cost_usd", ErrBudgetExhausted)
	}
	if b.maxTokens > 0 && b.spentTokens+b.reservedTokens+tokens > b.openTokens() {
		b.stopped = true
		b.reason = "max_tokens"
		b.mu.Unlock()
		return Hold{}, fmt.Errorf("%w: max_tokens", ErrBudgetExhausted)
	}
	reserve := b.domainReserve
	b.reservedCost += cost
	b.reservedTokens += tokens
	b.mu.Unlock()
	holdID := ""
	if reserve != nil && cost > 0 {
		id, err := reserve(cost)
		if err != nil {
			b.mu.Lock()
			b.reservedCost -= cost
			if b.reservedCost < 0 {
				b.reservedCost = 0
			}
			b.reservedTokens -= tokens
			if b.reservedTokens < 0 {
				b.reservedTokens = 0
			}
			b.stopped = true
			b.reason = "domain_budget"
			b.mu.Unlock()
			return Hold{}, fmt.Errorf("%w: domain spending limit", ErrBudgetExhausted)
		}
		holdID = id
	}
	return Hold{CostUSD: cost, Tokens: tokens, PromptTokens: promptTokens, MaxTokens: maxTokens, Model: modelID, DomainHold: holdID}, nil
}

// Settle replaces a hold with the actual charge. actualCost or actualTokens
// above the hold still count: the cap is a stop, and hiding spend would lie.
func (b *Budget) Settle(hold Hold, actualCost float64, actualTokens int) {
	if b == nil {
		return
	}
	if actualCost < 0 {
		actualCost = 0
	}
	if actualTokens < 0 {
		actualTokens = 0
	}
	b.mu.Lock()
	b.reservedCost -= hold.CostUSD
	if b.reservedCost < 0 {
		b.reservedCost = 0
	}
	b.reservedTokens -= hold.Tokens
	if b.reservedTokens < 0 {
		b.reservedTokens = 0
	}
	b.spentCost += actualCost
	b.spentTokens += actualTokens
	if b.maxCost > 0 && b.spentCost > b.maxCost+1e-12 {
		b.stopped = true
		b.reason = "max_cost_usd"
	}
	if b.maxTokens > 0 && b.spentTokens > b.maxTokens {
		b.stopped = true
		b.reason = "max_tokens"
	}
	settle := b.domainSettle
	b.mu.Unlock()
	if settle != nil && hold.DomainHold != "" {
		settle(hold.DomainHold, hold.CostUSD, actualCost, false)
	}
}

// ChargeUncertain settles a hold at its reserved worst case. A timed-out or
// crashed call can still be billed, so the hold is not released.
func (b *Budget) ChargeUncertain(hold Hold) {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.reservedCost -= hold.CostUSD
	if b.reservedCost < 0 {
		b.reservedCost = 0
	}
	b.reservedTokens -= hold.Tokens
	if b.reservedTokens < 0 {
		b.reservedTokens = 0
	}
	b.spentCost += hold.CostUSD
	b.spentTokens += hold.Tokens
	if b.maxCost > 0 && b.spentCost > b.maxCost+1e-12 {
		b.stopped = true
		b.reason = "max_cost_usd"
	}
	if b.maxTokens > 0 && b.spentTokens > b.maxTokens {
		b.stopped = true
		b.reason = "max_tokens"
	}
	settle := b.domainSettle
	b.mu.Unlock()
	if settle != nil && hold.DomainHold != "" {
		settle(hold.DomainHold, hold.CostUSD, hold.CostUSD, true)
	}
}

// Release drops a hold that never left the process.
func (b *Budget) Release(hold Hold) {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.reservedCost -= hold.CostUSD
	if b.reservedCost < 0 {
		b.reservedCost = 0
	}
	b.reservedTokens -= hold.Tokens
	if b.reservedTokens < 0 {
		b.reservedTokens = 0
	}
	settle := b.domainSettle
	b.mu.Unlock()
	if settle != nil && hold.DomainHold != "" {
		settle(hold.DomainHold, hold.CostUSD, 0, false)
	}
}

// SpentCost is the settled cost of the run.
func (b *Budget) SpentCost() float64 {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.spentCost
}

// SpentTokens is the settled token count of the run.
func (b *Budget) SpentTokens() int {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.spentTokens
}

// ReservedCost is the outstanding worst-case hold.
func (b *Budget) ReservedCost() float64 {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.reservedCost
}

// Stopped reports whether a later call must not start.
func (b *Budget) Stopped() (bool, string) {
	if b == nil {
		return false, ""
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.stopped, b.reason
}

// CommittedCost is spent plus reserved. It must never exceed the cost cap.
func (b *Budget) CommittedCost() float64 {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.spentCost + b.reservedCost
}

// CommittedTokens is spent plus reserved tokens.
func (b *Budget) CommittedTokens() int {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.spentTokens + b.reservedTokens
}

// HoldBack keeps a share of the caps out of reach, so that the search cannot spend
// what the review of its findings needs.
func (b *Budget) HoldBack(share float64) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.heldBack = math.Min(math.Max(share, 0), 0.9)
}

// ReleaseHoldBack makes the whole caps available again. A stop that came only from
// the share held back is lifted, and its reason is returned.
func (b *Budget) ReleaseHoldBack() string {
	if b == nil {
		return ""
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	held := b.heldBack > 0
	b.heldBack = 0
	capped := b.reason == "max_cost_usd" || b.reason == "max_tokens"
	left := (b.maxCost <= 0 || b.spentCost < b.maxCost) && (b.maxTokens <= 0 || b.spentTokens < b.maxTokens)
	if !held || !b.stopped || !capped || !left {
		return ""
	}
	reason := b.reason
	b.stopped, b.reason = false, ""
	return reason
}

func (b *Budget) openTokens() int {
	return int(float64(b.maxTokens) * (1 - b.heldBack))
}

// MaxCost is the cost cap that applies now. Zero means no cost cap.
func (b *Budget) MaxCost() float64 {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.maxCost * (1 - b.heldBack)
}

// MaxTokens is the token cap that applies now. Zero means no token cap.
func (b *Budget) MaxTokens() int {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.openTokens()
}

func usageOrEstimate(req providers.Request, resp providers.Response) providers.Usage {
	usage := resp.Usage
	if usage.TotalTokens == 0 {
		usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
	}
	if usage.TotalTokens > 0 || usage.PromptTokens > 0 || usage.CompletionTokens > 0 {
		if usage.TotalTokens == 0 {
			usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
		}
		return usage
	}
	prompt := EstimatePromptTokens(req)
	completion := (len(resp.Text) + 3) / 4
	if completion < 1 && (resp.Parsed != nil || len(resp.ToolCalls) > 0) {
		completion = 1
	}
	return providers.Usage{PromptTokens: prompt, CompletionTokens: completion, TotalTokens: prompt + completion}
}
