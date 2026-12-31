package engine

import (
	"context"
	"fmt"
	"math"
	"sync"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

// buildBudget is the one spending limit of a steward build. The steward and
// every throwaway factory pay from it. A call sets aside the price of the
// dearest call of its kind so far, and the first call of a kind runs alone, so
// parallel calls cannot pass the limit together. A new design can cost more, so
// its first call runs alone too. One call that costs more than any before it
// can still pass the limit.
type buildBudget struct {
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
	domain domainBudget
	// unpaid is the first charge the domain's budget did not take.
	unpaid error
}

// domainBudget is a domain's own ledger.
type domainBudget struct {
	reserve func(amount float64) (string, error)
	settle  func(reservation string, cost *float64) error
}

type buildBudgetKey struct{}

func withBuildBudget(ctx context.Context, limit float64) (context.Context, *buildBudget) {
	ctx, stop := context.WithCancel(ctx)
	budget := &buildBudget{limit: limit, stop: stop, dearest: map[string]float64{}, known: map[string]bool{}}
	budget.paid = sync.NewCond(&budget.mu)
	return context.WithValue(ctx, buildBudgetKey{}, budget), budget
}

// take sets money aside for one call. It waits for running calls when only the
// money they set aside is in the way.
func (b *buildBudget) take(kind string) (float64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for {
		price, known := b.dearest[kind], b.known[kind]
		switch {
		case b.refused:
			return 0, b.err()
		case !known && b.running > 0 && b.spent < b.limit:
		case b.spent < b.limit && b.spent+b.held+price <= b.limit:
			b.held += price
			b.running++
			return price, nil
		case b.running == 0 || b.spent+price > b.limit || b.spent >= b.limit:
			if kind == checkCalls {
				// A build can finish without this check, so it does not end for one.
				return 0, b.err()
			}
			b.refused = true
			b.stop()
			b.paid.Broadcast()
			return 0, b.err()
		}
		b.paid.Wait()
	}
}

func (b *buildBudget) pay(kind string, held, cost float64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.running--
	if b.held -= held; b.running == 0 {
		b.held = 0
	}
	b.spent += cost
	b.dearest[kind], b.known[kind] = math.Max(b.dearest[kind], cost), true
	b.paid.Broadcast()
}

// newDesign makes the next team call run alone, because it shows what the calls
// of the new design cost.
func (b *buildBudget) newDesign() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.known[teamCalls] = false
}

// refuse ends the build's spending.
func (b *buildBudget) refuse() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.refused = true
	b.stop()
	b.paid.Broadcast()
	return b.err()
}

func (b *buildBudget) notPaid(err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.unpaid == nil {
		b.unpaid = err
	}
}

func (b *buildBudget) err() error {
	return fmt.Errorf("the build reached its spending limit of $%.2f before its tests were finished; raise the spending limit and start it again", b.limit)
}

// exceeded reports a refused call. Whatever was being measured then is only
// half finished, so it must not decide anything.
func (b *buildBudget) exceeded() error {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.refused {
		return b.err()
	}
	return nil
}

func (b *buildBudget) total() float64 {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.spent
}

// remaining is what the build can still spend.
func (b *buildBudget) remaining() float64 {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return math.Max(0, b.limit-b.spent)
}

// left is what remains after paying for calls of this kind.
func (b *buildBudget) left(kind string, calls int) float64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.limit - b.spent - float64(calls)*b.dearest[kind]
}

// paidByBuild charges a provider's calls to the build this context belongs to.
// Other contexts get the provider back unchanged.
func paidByBuild(ctx context.Context, provider providers.Provider, kind string) providers.Provider {
	budget, _ := ctx.Value(buildBudgetKey{}).(*buildBudget)
	return budget.charge(provider, kind)
}

func (b *buildBudget) charge(provider providers.Provider, kind string) providers.Provider {
	if b == nil || provider == nil {
		return provider
	}
	return &paidProvider{Provider: provider, budget: b, kind: kind}
}

type paidProvider struct {
	providers.Provider
	budget *buildBudget
	kind   string
}

func (p *paidProvider) Model() string { return providers.ModelOf(p.Provider) }

func (p *paidProvider) SupportsWebSearch() bool { return providers.SupportsWebSearch(p.Provider) }

func (p *paidProvider) Complete(ctx context.Context, req providers.Request) (providers.Response, error) {
	held, err := p.budget.take(p.kind)
	if err != nil {
		return providers.Response{}, err
	}
	cost := 0.0
	defer func() { p.budget.pay(p.kind, held, cost) }()
	if ledger := p.budget.domain; ledger.reserve != nil {
		reservation, err := ledger.reserve(held)
		if err != nil && p.kind == checkCalls {
			return providers.Response{}, err
		}
		if err != nil {
			return providers.Response{}, p.budget.refuse()
		}
		defer func() {
			if err := ledger.settle(reservation, &cost); err != nil {
				p.budget.notPaid(err)
			}
		}()
	}
	resp, err := p.Provider.Complete(ctx, req)
	cost = usageCostModel(model.Domain{}, resp.Usage, 0, p.Model())
	return resp, err
}

const (
	stewardCalls = "steward"
	teamCalls    = "team"
	// checkCalls judge past answers. They only use money that nothing else needs.
	checkCalls = "check"
)
