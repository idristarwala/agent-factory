package model

import "errors"

// NoLimitUSD stands for "no limit" wherever money is compared with one.
const NoLimitUSD = 1e12

// LimitUSD is what the domain may spend in all.
func (d Domain) LimitUSD() float64 {
	if d.UnlimitedSpending {
		return NoLimitUSD
	}
	return d.SpendingLimit
}

// CheckSpending accepts a positive limit, or none at all when that was chosen.
func CheckSpending(limit float64, unlimited bool) error {
	switch {
	case unlimited && limit != 0:
		return errors.New("choose spending_limit or unlimited_spending, not both")
	case !unlimited && !(limit > 0 && limit < NoLimitUSD):
		return errors.New("spending_limit must be positive; set unlimited_spending to have no limit")
	}
	return nil
}

// Spending is what a domain has spent and what it may spend.
type Spending struct {
	DomainID  string  `json:"domain_id"`
	LimitUSD  float64 `json:"spending_limit"`
	Unlimited bool    `json:"unlimited_spending"`
	SpentUSD  float64 `json:"spent_usd"`
}
