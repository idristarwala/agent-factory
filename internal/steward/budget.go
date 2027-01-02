package steward

import (
	"context"
	"fmt"
	"math"
	"sync"

	"github.com/idristarwala/agent-factory/internal/providers"
)

// Budget is the one spending limit of a steward build. The steward and
// every throwaway factory pay from it. A call sets aside the price of the
// dearest call of its kind so far, and the first call of a kind runs alone, so
// parallel calls cannot pass the limit together. A new design can cost more, so
// its first call runs alone too. One call that costs more than any before it
// can still pass the limit.
type Budget struct {
	mu   sync.Mutex
	paid *sync.Cond
	// stop ends the build's work once a call had to be refused.
	stop        context.CancelFunc
	limit       float64
	spent, held float64
	running     int
	dearest     map[string]float64
	// known tells for which kinds the dearest call so far predicts the next one.
	known   map[string]bool
	refused bool
	// domain is set when the money belongs to a domain that already works. Each
	// call then reserves its price there first, so an improvement, other
	// improvements and live cases cannot pass the domain's limit together.
	domain DomainBudget
	// unpaid is the first charge the domain's budget did not take.
	unpaid error
	cost   CostFunc
}

// DomainBudget is a domain's own ledger.
type DomainBudget struct {
	Reserve func(amount float64) (string, error)
	Settle  func(reservation string, cost *float64) error
}

// SetDomain makes later calls reserve money on a domain that already works.
func (b *Budget) SetDomain(domain DomainBudget) {
	if b != nil {
		b.domain = domain
	}
}

// Unpaid is the first charge the domain's budget did not take.
func (b *Budget) Unpaid() error {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.unpaid
}

// Stop ends the build's work.
func (b *Budget) Stop() {
	if b != nil && b.stop != nil {
		b.stop()
	}
}

// SetSpent sets what the budget has paid so far. Tests use it to leave a remaining amount.
func (b *Budget) SetSpent(spent float64) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.spent = spent
}

type BudgetKey struct{}

func WithBudget(ctx context.Context, limit float64, cost CostFunc) (context.Context, *Budget) {
	ctx, stop := context.WithCancel(ctx)
	budget := &Budget{limit: limit, stop: stop, dearest: map[string]float64{}, known: map[string]bool{}, cost: cost}
	budget.paid = sync.NewCond(&budget.mu)
	return context.WithValue(ctx, BudgetKey{}, budget), budget
}

// take sets money aside for one call. It waits for running calls when only the
// money they set aside is in the way.
func (b *Budget) Take(kind string) (float64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for {
		price, known := b.dearest[kind], b.known[kind]
		switch {
		case b.refused:
			return 0, b.Err()
		case !known && b.running > 0 && b.spent < b.limit:
		case b.spent < b.limit && b.spent+b.held+price <= b.limit:
			b.held += price
			b.running++
			return price, nil
		case b.running == 0 || b.spent+price > b.limit || b.spent >= b.limit:
			if kind == CheckCalls {
				// A build can finish without this check, so it does not end for one.
				return 0, b.Err()
			}
			b.refused = true
			b.stop()
			b.paid.Broadcast()
			return 0, b.Err()
		}
		b.paid.Wait()
	}
}

func (b *Budget) Pay(kind string, held, cost float64) {
	b.pay(kind, held, cost, true)
}

// pay returns what a call set aside and charges its cost. A call that shows no
// price leaves the price of its kind as it was.
func (b *Budget) pay(kind string, held, cost float64, priced bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.running--
	if b.held -= held; b.running == 0 {
		b.held = 0
	}
	b.spent += cost
	if priced {
		b.dearest[kind], b.known[kind] = math.Max(b.dearest[kind], cost), true
	}
	b.paid.Broadcast()
}

// newDesign makes the next team call run alone, because it shows what the calls
// of the new design cost.
func (b *Budget) NewDesign() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.known[TeamCalls] = false
}

// refuse ends the build's spending.
func (b *Budget) Refuse() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.refused = true
	b.stop()
	b.paid.Broadcast()
	return b.Err()
}

func (b *Budget) NotPaid(err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.unpaid == nil {
		b.unpaid = err
	}
}

func (b *Budget) Err() error {
	return fmt.Errorf("the build reached its spending limit of $%.2f before its tests were finished; raise the spending limit and start it again", b.limit)
}

// exceeded reports a refused call. Whatever was being measured then is only
// half finished, so it must not decide anything.
func (b *Budget) Exceeded() error {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.refused {
		return b.Err()
	}
	return nil
}

func (b *Budget) Total() float64 {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.spent
}

// remaining is what the build can still spend.
func (b *Budget) Remaining() float64 {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return math.Max(0, b.limit-b.spent)
}

// left is what remains after paying for calls of this kind.
func (b *Budget) Left(kind string, calls int) float64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.limit - b.spent - float64(calls)*b.dearest[kind]
}

// paidByBuild charges a provider's calls to the build this context belongs to.
// Other contexts get the provider back unchanged.
func PaidByBuild(ctx context.Context, provider providers.Provider, kind string) providers.Provider {
	budget, _ := ctx.Value(BudgetKey{}).(*Budget)
	return budget.Charge(provider, kind)
}

func (b *Budget) Charge(provider providers.Provider, kind string) providers.Provider {
	if b == nil || provider == nil {
		return provider
	}
	return &paidProvider{Provider: provider, budget: b, kind: kind}
}

type paidProvider struct {
	providers.Provider
	budget *Budget
	kind   string
}

func (p *paidProvider) Model() string { return providers.ModelOf(p.Provider) }

func (p *paidProvider) SupportsWebSearch() bool { return providers.SupportsWebSearch(p.Provider) }

func (p *paidProvider) Complete(ctx context.Context, req providers.Request) (providers.Response, error) {
	held, err := p.budget.Take(p.kind)
	if err != nil {
		return providers.Response{}, err
	}
	cost, priced := 0.0, false
	// A call that failed for nothing, or that was never answered, says nothing
	// about what the next one costs.
	defer func() { p.budget.pay(p.kind, held, cost, priced) }()
	if ledger := p.budget.domain; ledger.Reserve != nil {
		reservation, err := ledger.Reserve(held)
		if err != nil && p.kind == CheckCalls {
			return providers.Response{}, err
		}
		if err != nil {
			return providers.Response{}, p.budget.Refuse()
		}
		defer func() {
			if err := ledger.Settle(reservation, &cost); err != nil {
				p.budget.NotPaid(err)
			}
		}()
	}
	resp, err := p.Provider.Complete(ctx, req)
	if p.budget.cost != nil {
		cost = p.budget.cost(resp.Usage, p.Model())
	}
	worked := err == nil && !resp.Failed
	priced = worked || cost > 0 && !resp.Usage.Unanswered()
	return resp, err
}

// CostFunc prices one model call for the build budget.
type CostFunc func(usage providers.Usage, modelID string) float64

const (
	StewardCalls = "steward"
	TeamCalls    = "team"
	// checkCalls judge past answers. They only use money that nothing else needs.
	CheckCalls = "check"
)
