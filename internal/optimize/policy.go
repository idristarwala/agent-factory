package optimize

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"sort"

	"github.com/idristarwala/agent-factory/internal/economics"
)

const (
	// MaxRuns and MaxPolicies bound the time of one simulation.
	MaxRuns     = 2000
	MaxPolicies = 50
	maxPeriods  = 1000
	maxLeadTime = 200
	defaultRuns = 500
)

// StockPolicy orders up to a level when stock, with what is on the way, falls to
// the reorder point.
type StockPolicy struct {
	Name         string  `json:"name,omitempty"`
	ReorderPoint float64 `json:"reorder_point"`
	OrderUpTo    float64 `json:"order_up_to"`
}

// StockPlan is a set of policies to compare on the same demand.
type StockPlan struct {
	// Demand is what was asked for in each past period. Sales are less than demand
	// when the shelf was empty.
	Demand         []float64     `json:"demand"`
	Policies       []StockPolicy `json:"policies"`
	LeadTime       int           `json:"lead_time"`
	UnitMargin     float64       `json:"unit_margin"`
	UnitCost       float64       `json:"unit_cost"`
	CarryingRate   float64       `json:"annual_carrying_rate"`
	StockoutCharge float64       `json:"stockout_penalty_per_event"`
	OrderCost      float64       `json:"order_cost"`
	DaysPerPeriod  float64       `json:"days_per_period"`
	Runs           int           `json:"runs"`
	Seed           int64         `json:"seed"`
}

// Outcome is what one policy led to, over as many periods as the demand has.
// Low and High hold nine in ten of the runs.
type Outcome struct {
	Name     string  `json:"name"`
	Profit   float64 `json:"profit"`
	Low      float64 `json:"low"`
	High     float64 `json:"high"`
	FillRate float64 `json:"fill_rate,omitempty"`
	AvgStock float64 `json:"average_stock,omitempty"`
	Units    float64 `json:"units"`
	// BestShare is how often this policy beat all others on the same demand.
	BestShare float64 `json:"best_share"`
}

// SimulateStock plays every policy against the same made-up futures. Each future
// is stitched from stretches of the past, so that busy weeks stay together.
func SimulateStock(ctx context.Context, p StockPlan) ([]Outcome, error) {
	if len(p.Demand) < 8 || len(p.Demand) > maxPeriods {
		return nil, fmt.Errorf("the simulation needs 8 to %d periods of demand and has %d", maxPeriods, len(p.Demand))
	}
	if p.LeadTime < 0 || p.LeadTime > maxLeadTime {
		return nil, fmt.Errorf("the lead time must be 0 to %d periods", maxLeadTime)
	}
	for _, v := range append([]float64{p.UnitMargin, p.UnitCost, p.CarryingRate, p.StockoutCharge, p.OrderCost, p.DaysPerPeriod}, p.Demand...) {
		if !finite(v) || v < 0 {
			return nil, fmt.Errorf("demand, costs, and rates must be numbers of zero or more")
		}
	}
	names := make([]string, len(p.Policies))
	for i, s := range p.Policies {
		if !finite(s.ReorderPoint) || !finite(s.OrderUpTo) || s.ReorderPoint < 0 || s.OrderUpTo < s.ReorderPoint {
			return nil, fmt.Errorf("policy %d must order up to at least its reorder point", i+1)
		}
		names[i] = s.Name
		if s.Name == "" {
			names[i] = fmt.Sprintf("reorder at %g up to %g", s.ReorderPoint, s.OrderUpTo)
		}
	}
	if p.DaysPerPeriod == 0 {
		p.DaysPerPeriod = 1
	}
	block := min(7, len(p.Demand)/2)
	return compare(ctx, names, p.Runs, p.Seed, func(rng *rand.Rand) func(int) play {
		future := make([]float64, 0, len(p.Demand)+block)
		for len(future) < len(p.Demand) {
			at := rng.Intn(len(p.Demand) - block + 1)
			future = append(future, p.Demand[at:at+block]...)
		}
		future = future[:len(p.Demand)]
		return func(i int) play { return p.run(p.Policies[i], future) }
	})
}

type play struct{ profit, units, wanted, stock float64 }

func (p StockPlan) run(s StockPolicy, demand []float64) play {
	// Orders placed in period t arrive before the sales of period t+lead time.
	arriving := make([]float64, len(demand)+p.LeadTime+1)
	stock, coming := s.OrderUpTo, 0.0
	out := play{}
	for t, want := range demand {
		stock, coming = stock+arriving[t], coming-arriving[t]
		if stock+coming <= s.ReorderPoint && s.OrderUpTo > stock+coming {
			order := s.OrderUpTo - stock - coming
			out.profit -= p.OrderCost
			if p.LeadTime == 0 {
				stock += order
			} else {
				arriving[t+p.LeadTime] += order
				coming += order
			}
		}
		sold := math.Min(stock, want)
		events := 0.0
		if want > sold {
			events = 1
		}
		stock -= sold
		out.profit += sold*p.UnitMargin - events*p.StockoutCharge - economics.CarryingCost(stock, p.UnitCost, p.CarryingRate, p.DaysPerPeriod)
		out.units, out.wanted, out.stock = out.units+sold, out.wanted+want, out.stock+stock/float64(len(demand))
	}
	return out
}

// PricePlan is a set of prices to compare. The elasticity comes with its standard
// error, and every run draws one, so an uncertain elasticity gives a wide answer.
type PricePlan struct {
	Prices       []float64 `json:"prices"`
	CurrentPrice float64   `json:"current_price"`
	// CurrentUnits is what sells in one period at the current price.
	CurrentUnits float64 `json:"current_units"`
	Elasticity   float64 `json:"elasticity"`
	ElasticitySE float64 `json:"elasticity_se"`
	UnitCost     float64 `json:"unit_cost"`
	Periods      float64 `json:"periods"`
	// Stock is what there is to sell. Nil is no limit.
	Stock *float64 `json:"stock,omitempty"`
	// Salvage is what a unit that is left over brings.
	Salvage float64 `json:"salvage"`
	Runs    int     `json:"runs"`
	Seed    int64   `json:"seed"`
}

// SimulatePrices compares prices by the profit they bring.
func SimulatePrices(ctx context.Context, p PricePlan) ([]Outcome, error) {
	for _, v := range []float64{p.CurrentPrice, p.CurrentUnits, p.Periods} {
		if !finite(v) || v <= 0 {
			return nil, fmt.Errorf("the current price, current units, and periods must be above zero")
		}
	}
	for _, v := range []float64{p.ElasticitySE, p.UnitCost, p.Salvage} {
		if !finite(v) || v < 0 {
			return nil, fmt.Errorf("costs, salvage, and the standard error must be zero or more")
		}
	}
	if !finite(p.Elasticity) || p.Elasticity > 0 || p.Stock != nil && (!finite(*p.Stock) || *p.Stock < 0) {
		return nil, fmt.Errorf("the elasticity must be zero or less and the stock zero or more")
	}
	names := make([]string, len(p.Prices))
	for i, price := range p.Prices {
		if !finite(price) || price <= 0 {
			return nil, fmt.Errorf("every price must be above zero")
		}
		names[i] = fmt.Sprintf("price %g", price)
	}
	return compare(ctx, names, p.Runs, p.Seed, func(rng *rand.Rand) func(int) play {
		slope := math.Min(0, p.Elasticity+p.ElasticitySE*rng.NormFloat64())
		return func(i int) play {
			price := p.Prices[i]
			want := p.CurrentUnits * p.Periods * math.Pow(price/p.CurrentPrice, slope)
			sold := want
			out := play{wanted: want}
			if p.Stock != nil {
				sold = math.Min(want, *p.Stock)
				// The stock is paid for either way.
				out.profit = sold*price + (*p.Stock-sold)*p.Salvage - *p.Stock*p.UnitCost
			} else {
				out.profit = sold * (price - p.UnitCost)
			}
			out.units = sold
			return out
		}
	})
}

// compare plays all options against the same futures and sorts them by profit.
func compare(ctx context.Context, names []string, runs int, seed int64, future func(*rand.Rand) func(int) play) ([]Outcome, error) {
	if len(names) == 0 || len(names) > MaxPolicies {
		return nil, fmt.Errorf("the simulation compares 1 to %d options and has %d", MaxPolicies, len(names))
	}
	if runs == 0 {
		runs = defaultRuns
	}
	if runs < 20 || runs > MaxRuns {
		return nil, fmt.Errorf("the simulation needs 20 to %d runs", MaxRuns)
	}
	rng := rand.New(rand.NewSource(seed))
	profits, totals, wins := make([][]float64, len(names)), make([]play, len(names)), make([]float64, len(names))
	for range runs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		try := future(rng)
		best, top := 0, math.Inf(-1)
		for i := range names {
			got := try(i)
			profits[i] = append(profits[i], got.profit)
			totals[i].units, totals[i].wanted, totals[i].stock = totals[i].units+got.units, totals[i].wanted+got.wanted, totals[i].stock+got.stock
			if got.profit > top {
				best, top = i, got.profit
			}
		}
		wins[best]++
	}
	out := make([]Outcome, len(names))
	for i, name := range names {
		sort.Float64s(profits[i])
		sum := 0.0
		for _, v := range profits[i] {
			sum += v
		}
		n := float64(runs)
		o := Outcome{Name: name, Profit: round(sum / n), Low: round(profits[i][runs/20]), High: round(profits[i][runs-1-runs/20]), Units: round(totals[i].units / n), AvgStock: round(totals[i].stock / n), BestShare: wins[i] / n}
		if totals[i].wanted > 0 {
			o.FillRate = round(totals[i].units / totals[i].wanted)
		}
		out[i] = o
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Profit > out[j].Profit })
	return out, nil
}
