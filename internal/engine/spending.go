package engine

import "github.com/idristarwala/agent-factory/internal/model"

// limitUSD is what the build may cost.
func (in BuildSwarmInput) limitUSD() float64 {
	return model.Domain{SpendingLimit: in.SpendingLimit, UnlimitedSpending: in.UnlimitedSpending}.LimitUSD()
}

// discoveryLimitUSD is what one search for patterns may cost. A limit given with
// the request always counts, also in a domain without a spending limit.
func discoveryLimitUSD(d model.Domain, policy model.SwarmPolicy, asked float64) float64 {
	switch {
	case asked > 0:
		return asked
	case d.UnlimitedSpending:
		return model.NoLimitUSD
	case policy.MaxDiscoveryCostUSD > 0:
		return policy.MaxDiscoveryCostUSD
	}
	return 2
}

// Spending reports what a domain has spent so far.
func (f *Factory) Spending(domainID string) (model.Spending, error) {
	d, err := f.getDomain(domainID)
	if err != nil {
		return model.Spending{}, err
	}
	budget, err := f.BudgetSnapshot(domainID)
	if err != nil {
		return model.Spending{}, err
	}
	return model.Spending{DomainID: domainID, LimitUSD: d.SpendingLimit, Unlimited: d.UnlimitedSpending, SpentUSD: budget["committed"]}, nil
}

// SetSpending gives a domain a new spending limit, or none. It applies from the
// next call, and what was spent so far keeps counting.
func (f *Factory) SetSpending(domainID, actorID string, limitUSD float64, unlimited bool) (model.Spending, error) {
	if err := f.authorizeDefine(actorID); err != nil {
		return model.Spending{}, err
	}
	if err := model.CheckSpending(limitUSD, unlimited); err != nil {
		return model.Spending{}, f.refuse("SetSpending", err.Error())
	}
	d, err := f.getDomain(domainID)
	if err != nil {
		return model.Spending{}, err
	}
	before := d
	d.SpendingLimit, d.UnlimitedSpending = limitUSD, unlimited
	if err := f.save("domain", d.ID, d); err != nil {
		return model.Spending{}, err
	}
	if err := f.Store.UpdateBudgetLimit(d.ID, d.LimitUSD()); err != nil {
		return model.Spending{}, err
	}
	f.event("spending_changed", map[string]any{
		"domain_id": d.ID, "actor_id": actorID, "spending_limit": limitUSD, "unlimited_spending": unlimited,
		"previous_limit": before.SpendingLimit, "previous_unlimited": before.UnlimitedSpending,
	})
	return f.Spending(domainID)
}
