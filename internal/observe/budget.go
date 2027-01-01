package observe

import "sync"

// BudgetGuard enforces a hard cost cap outside the agent loop.
type BudgetGuard struct {
	mu       sync.Mutex
	limit    float64
	spent    float64
	reserved float64
	stopped  bool
	reason   string
}

func NewBudgetGuard(limit float64) *BudgetGuard {
	return &BudgetGuard{limit: limit}
}

func (g *BudgetGuard) Remaining() float64 {
	if g == nil {
		return 0
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.limit <= 0 {
		return 1e18
	}
	return g.limit - g.spent - g.reserved
}

func (g *BudgetGuard) Reserve(cost float64) bool {
	if g == nil {
		return true
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopped {
		return false
	}
	if cost < 0 {
		cost = 0
	}
	if g.limit > 0 && g.spent+g.reserved+cost > g.limit+1e-12 {
		g.stopped = true
		g.reason = "hard_budget_cap"
		return false
	}
	g.reserved += cost
	return true
}

func (g *BudgetGuard) Spent() float64 {
	if g == nil {
		return 0
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.spent
}

func (g *BudgetGuard) Commit(reserved, actual float64) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.reserved -= reserved
	if g.reserved < 0 {
		g.reserved = 0
	}
	g.spent += actual
	if g.limit > 0 && g.spent > g.limit+1e-12 {
		g.stopped = true
		g.reason = "hard_budget_cap"
	}
}

func (g *BudgetGuard) Release(reserved float64) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.reserved -= reserved
	if g.reserved < 0 {
		g.reserved = 0
	}
}

func (g *BudgetGuard) Stopped() (bool, string) {
	if g == nil {
		return false, ""
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.stopped, g.reason
}
