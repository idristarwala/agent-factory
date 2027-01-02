// Package rollout decides whether a change is worth trying, which units try it
// first, and what the measured result means. It sends nothing and stores nothing.
package rollout

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/causal"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/optimize"
)

// Statuses of a rollout.
const (
	Proposed    = "proposed"
	Rejected    = "rejected"           // the numbers speak against it
	Waiting     = "waiting_for_person" // the governance mode wants a person
	Refused     = "refused"            // the arbiter or a limit said no
	Canary      = "canary"
	Full        = "full"
	Complete    = "complete"
	RolledBack  = "rolled_back"
	UndoFailed  = "undo_failed"
	Unknown     = "delivery_unknown"
	NotSent     = "not_sent"
	Practice    = "practice"
	Stopped     = "stopped"
	StageCanary = "canary"
	StageFull   = "full"
)

// Columns that are added to the rows of a readout.
const (
	groupColumn = "rollout_group"
	pairColumn  = "rollout_pair"
)

// Metric is a column and the direction that is good.
type Metric struct {
	Column         string `json:"column"`
	HigherIsBetter *bool  `json:"higher_is_better"`
}

// Measure says how the result is read.
type Measure struct {
	Metric
	Unit string `json:"unit"`
	Time string `json:"time"`
	// Periods is how long each stage is measured, in periods of the history.
	Periods int `json:"periods"`
	// MinEffect is the smallest effect worth finding, in percent.
	MinEffect float64 `json:"min_effect_percent"`
	// Guards are metrics that must not get worse, such as gross margin.
	Guards []Metric `json:"guards,omitempty"`
}

// Check reports what is missing.
func (m Measure) Check() error {
	if m.Unit == "" || m.Time == "" || m.Periods < 1 || m.MinEffect <= 0 {
		return fmt.Errorf("measure needs unit, time, periods, and min_effect_percent")
	}
	for _, metric := range append([]Metric{m.Metric}, m.Guards...) {
		if strings.TrimSpace(metric.Column) == "" || metric.HigherIsBetter == nil {
			return fmt.Errorf("every metric needs its column and higher_is_better")
		}
	}
	return nil
}

// Simulation compares the change with what is done today, for all units together.
type Simulation struct {
	Price *PriceChange `json:"price,omitempty"`
	Stock *StockChange `json:"stock,omitempty"`
}

// PriceChange is a new price. Its plan gives the current price, units, and cost.
type PriceChange struct {
	optimize.PricePlan
	NewPrice float64 `json:"new_price"`
}

// StockChange is a new stock policy. Its plan gives the demand and the costs.
type StockChange struct {
	optimize.StockPlan
	Current optimize.StockPolicy `json:"current_policy"`
	New     optimize.StockPolicy `json:"new_policy"`
}

// Value is what the change should bring, before its cost. Stake is the most that
// the change could move in either direction. Both are nil when nobody can say.
type Value struct {
	ProfitUSD *float64 `json:"profit_usd,omitempty"`
	StakeUSD  *float64 `json:"stake_usd,omitempty"`
	CostUSD   float64  `json:"cost_usd"`
	// Units is the simulated change in units sold.
	Units *float64 `json:"units,omitempty"`
	// BetterShare is how often the change beat today in the simulation.
	BetterShare *float64 `json:"better_share,omitempty"`
	Basis       string   `json:"basis"`
	Flags       []string `json:"flags,omitempty"`
	// Reject says why the numbers speak against the change.
	Reject string `json:"reject,omitempty"`
}

// Simulate plays the change against today and rejects one that loses profit, also
// when it sells more.
func Simulate(ctx context.Context, s Simulation, cost float64) (Value, error) {
	var (
		runs     []optimize.Outcome
		err      error
		now, new string
		basis    string
	)
	switch {
	case (s.Price == nil) == (s.Stock == nil):
		return Value{}, fmt.Errorf("the simulation needs a price change or a stock change")
	case s.Price != nil:
		p := s.Price.PricePlan
		switch {
		case p.UnitCost <= 0:
			return Value{}, fmt.Errorf("the unit cost is unknown, so the margin is too: give unit_cost")
		case p.ElasticitySE <= 0:
			return Value{}, fmt.Errorf("an elasticity is never certain: give its standard error as elasticity_se")
		case s.Price.NewPrice == p.CurrentPrice:
			return Value{}, fmt.Errorf("the new price is the current price")
		}
		p.Prices = []float64{p.CurrentPrice, s.Price.NewPrice}
		now, new, basis = fmt.Sprintf("price %g", p.CurrentPrice), fmt.Sprintf("price %g", s.Price.NewPrice), "price simulation"
		runs, err = optimize.SimulatePrices(ctx, p)
	default:
		p := s.Stock.StockPlan
		if p.UnitMargin <= 0 || p.UnitCost <= 0 {
			return Value{}, fmt.Errorf("the margin is unknown: give unit_margin and unit_cost")
		}
		now, new, basis = "today", "change", "stock simulation"
		a, b := s.Stock.Current, s.Stock.New
		a.Name, b.Name = now, new
		p.Policies = []optimize.StockPolicy{a, b}
		runs, err = optimize.SimulateStock(ctx, p)
	}
	if err != nil {
		return Value{}, err
	}
	var before, after optimize.Outcome
	for _, r := range runs {
		switch r.Name {
		case now:
			before = r
		case new:
			after = r
		}
	}
	profit, units := after.Profit-before.Profit, after.Units-before.Units
	stake := math.Max(math.Abs(after.High-before.Low), math.Abs(before.High-after.Low))
	out := Value{ProfitUSD: &profit, StakeUSD: &stake, CostUSD: cost, Units: &units, BetterShare: &after.BestShare, Basis: basis}
	if profit < 0 && units > 0 {
		out.Reject = fmt.Sprintf("it sells %.4g more units and loses %.4g of profit", units, -profit)
	} else if profit < 0 {
		out.Reject = fmt.Sprintf("it loses %.4g of profit", -profit)
	} else {
		out.judgeCost()
	}
	if out.Reject == "" && after.BestShare < 0.9 {
		out.Flags = append(out.Flags, fmt.Sprintf("the change beats today in only %.0f%% of the simulated runs", 100*after.BestShare))
	}
	return out, nil
}

// Estimated values a measured effect. perUnit is the change of the metric for one
// unit in one period, and worth is the profit of one step of the metric.
func Estimated(basis string, estimate, low, high float64, worth *float64, units, periods int, cost float64) Value {
	out := Value{CostUSD: cost, Basis: basis}
	if worth == nil {
		out.Flags = append(out.Flags, "the value is unknown, because nobody said what the metric is worth in profit")
		return out
	}
	scale := *worth * float64(units*periods)
	profit, stake := estimate*scale, math.Max(math.Abs(low*scale), math.Abs(high*scale))
	out.ProfitUSD, out.StakeUSD = &profit, &stake
	if profit < 0 {
		out.Reject = fmt.Sprintf("it loses %.4g of profit", -profit)
	} else {
		out.judgeCost()
	}
	return out
}

func (v *Value) judgeCost() {
	if *v.ProfitUSD <= v.CostUSD {
		v.Reject = fmt.Sprintf("it brings %.4g of profit and costs %.4g", *v.ProfitUSD, v.CostUSD)
	}
}

// Policy fills in the limits that a domain left out.
func Policy(p model.RolloutPolicy) model.RolloutPolicy {
	def := func(v *float64, to float64) {
		if *v == 0 {
			*v = to
		}
	}
	def(&p.MaterialityUSD, 1000)
	def(&p.CanaryShare, 0.2)
	def(&p.CanaryCostUSD, 500)
	def(&p.CostUSD, 5000)
	if p.CanaryUnits == 0 {
		p.CanaryUnits = 10
	}
	return p
}

// NeedsPerson says why a stage has to wait for a person, or returns nothing.
// share is the part of all units that the stage changes.
func NeedsPerson(mode string, p model.RolloutPolicy, v Value, share, cost float64) string {
	switch mode {
	case model.GovernanceAutonomous:
		return ""
	case model.GovernanceHybrid:
		limit := Policy(p).MaterialityUSD
		switch {
		case v.StakeUSD == nil:
			return "the value is unknown, so it may be material"
		case *v.StakeUSD*share >= limit:
			return fmt.Sprintf("up to %.4g is at stake, and a person decides from %.4g", *v.StakeUSD*share, limit)
		case cost >= limit:
			return fmt.Sprintf("it costs %.4g, and a person decides from %.4g", cost, limit)
		}
		return ""
	}
	return "this domain wants a person to sign off every change"
}

// Groups are the units of a rollout. The control units keep the old way to the
// end, so that every stage has something to compare with.
type Groups struct {
	Canary  []string       `json:"canary"`
	Control []string       `json:"control"`
	Rest    []string       `json:"rest"`
	Pairs   map[string]int `json:"pairs"`
	// Power is the chance that the canary shows the smallest effect worth finding.
	Power  float64  `json:"power"`
	Notes  []string `json:"notes,omitempty"`
	Period int      `json:"period_days"`
}

// Split chooses the canary and its controls from the history, within the limits.
func Split(ctx context.Context, rows []map[string]any, units []string, m Measure, p model.RolloutPolicy, seed int64) (Groups, error) {
	p = Policy(p)
	days, err := periodDays(rows, m.Time)
	if err != nil {
		return Groups{}, err
	}
	in := map[string]bool{}
	for _, u := range units {
		in[u] = true
	}
	var own []map[string]any
	for _, row := range rows {
		if in[text(row[m.Unit])] {
			own = append(own, row)
		}
	}
	size := min(p.CanaryUnits, int(p.CanaryShare*float64(len(in))+1e-9))
	if size < 2 {
		return Groups{}, fmt.Errorf("a canary needs at least 2 units, and the limits allow %d of %d", size, len(in))
	}
	var out Groups
	for try := range maxDraws {
		d, err := causal.DesignExperiment(ctx, own, causal.DesignSpec{
			Kind: causal.MatchedPairs, Outcome: m.Column, Unit: m.Unit, Time: m.Time, Periods: m.Periods, MinEffect: m.MinEffect, Pairs: size, Seed: seed + int64(try),
		})
		if err != nil {
			return Groups{}, err
		}
		out = Groups{Pairs: map[string]int{}, Power: d.Power, Notes: d.Notes, Period: days}
		for _, a := range d.Assignments {
			out.Pairs[a.Unit] = a.Pair
			if a.Group == "treatment" {
				out.Canary = append(out.Canary, a.Unit)
			} else {
				out.Control = append(out.Control, a.Unit)
			}
		}
		// Groups that already moved apart by chance could prove nothing later, so
		// they are drawn again while nothing has been changed.
		rows, spec := out.label(own, m, out.Canary), m.spec(StageCanary)
		if check, err := causal.BeforeTest(rows, spec); err != nil {
			return Groups{}, err
		} else if check.Passed {
			break
		}
		if try == maxDraws-1 {
			return Groups{}, fmt.Errorf("no split of these units moved alike before the change")
		}
	}
	for u := range in {
		if _, taken := out.Pairs[u]; !taken {
			out.Rest = append(out.Rest, u)
		}
	}
	sort.Strings(out.Canary)
	sort.Strings(out.Control)
	sort.Strings(out.Rest)
	return out, nil
}

const maxDraws = 20

// label keeps the columns a readout needs, for the units that take part.
func (g Groups) label(rows []map[string]any, m Measure, treated []string) []map[string]any {
	arm := map[string]string{}
	for _, u := range treated {
		arm[u] = "treatment"
	}
	for _, u := range g.Control {
		arm[u] = "control"
	}
	var out []map[string]any
	for _, row := range rows {
		unit := text(row[m.Unit])
		if arm[unit] == "" {
			continue
		}
		kept := map[string]any{m.Unit: unit, m.Time: row[m.Time], groupColumn: arm[unit], pairColumn: fmt.Sprint(g.Pairs[unit]), m.Column: row[m.Column]}
		for _, guard := range m.Guards {
			kept[guard.Column] = row[guard.Column]
		}
		out = append(out, kept)
	}
	return out
}

func (m Measure) spec(stage string) causal.ReadoutSpec {
	out := causal.ReadoutSpec{Kind: causal.MatchedPairs, Outcome: m.Column, Unit: m.Unit, Time: m.Time, Group: groupColumn}
	if stage == StageCanary {
		out.Pair = pairColumn
	}
	return out
}

// periodDays is the usual distance between two periods, in days.
func periodDays(rows []map[string]any, column string) (int, error) {
	seen := map[time.Time]bool{}
	for _, row := range rows {
		v := text(row[column])
		if v == "" {
			continue
		}
		at, err := day(v)
		if err != nil {
			return 0, err
		}
		seen[at] = true
	}
	var all []time.Time
	for at := range seen {
		all = append(all, at)
	}
	if len(all) < 2 {
		return 0, fmt.Errorf("the history needs more than one period")
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Before(all[j]) })
	var gaps []int
	for i := 1; i < len(all); i++ {
		gaps = append(gaps, int(all[i].Sub(all[i-1]).Hours()/24))
	}
	sort.Ints(gaps)
	return gaps[len(gaps)/2], nil
}

func day(v string) (time.Time, error) {
	if at, err := time.Parse(time.RFC3339, v); err == nil {
		v = at.UTC().Format("2006-01-02")
	}
	at, err := time.Parse("2006-01-02", v)
	if err != nil {
		return time.Time{}, fmt.Errorf("the time %q is not a date such as 2026-03-31", v)
	}
	return at, nil
}

func text(v any) string {
	if v == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(v))
}
