package optimize

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"strings"
	"testing"
	"time"
)

func limit(v float64) *float64 { return &v }

func near(t *testing.T, what string, got, want, within float64) {
	t.Helper()
	if math.Abs(got-want) > within {
		t.Fatalf("%s is %v, want %v within %v", what, got, want, within)
	}
}

func solve(t *testing.T, p Problem) Solution {
	t.Helper()
	got, err := Solve(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestALinearPlanIsOptimal(t *testing.T) {
	// The textbook case: 3x+5y with x<=4, 2y<=12, 3x+2y<=18 is 36 at (2, 6).
	p := Problem{Maximize: true, Variables: []Variable{{Name: "x", Objective: 3}, {Name: "y", Objective: 5}}, Constraints: []Constraint{
		{Terms: map[string]float64{"x": 1}, Op: "<=", Value: 4}, {Terms: map[string]float64{"y": 2}, Op: "<=", Value: 12},
		{Name: "labor", Terms: map[string]float64{"x": 3, "y": 2}, Op: "<=", Value: 18},
	}}
	got := solve(t, p)
	if got.Status != StatusOptimal || *got.Objective != 36 || got.Values["x"] != 2 || got.Values["y"] != 6 {
		t.Fatalf("solution = %+v", got)
	}
	if got.Constraints[0].Binding || !got.Constraints[2].Binding || got.Constraints[0].Slack != 2 {
		t.Fatalf("constraints = %+v", got.Constraints)
	}
	// A diet: least cost with minimums, an equality, and a low limit.
	got = solve(t, Problem{Variables: []Variable{{Name: "a", Objective: 2, Low: 1}, {Name: "b", Objective: 3, Low: -5, High: limit(10)}}, Constraints: []Constraint{
		{Terms: map[string]float64{"a": 1, "b": 1}, Op: "=", Value: 8}, {Terms: map[string]float64{"a": 1}, Op: "<=", Value: 6}, {Terms: map[string]float64{"a": 2, "b": 2}, Op: "=", Value: 16},
	}})
	if got.Status != StatusOptimal || *got.Objective != 18 {
		t.Fatalf("solution = %+v", got)
	}
}

func TestNoPlanIsReportedAsSuch(t *testing.T) {
	x := []Variable{{Name: "x", Objective: 1}}
	more, less := Constraint{Terms: map[string]float64{"x": 1}, Op: ">=", Value: 5}, Constraint{Terms: map[string]float64{"x": 1}, Op: "<=", Value: 4}
	if got := solve(t, Problem{Variables: x, Constraints: []Constraint{more, less}}); got.Status != StatusInfeasible || got.Values != nil || got.Objective != nil {
		t.Fatalf("solution = %+v", got)
	}
	if got := solve(t, Problem{Variables: x, Maximize: true, Constraints: []Constraint{more}}); got.Status != StatusUnbounded {
		t.Fatalf("solution = %+v", got)
	}
	if got := solve(t, Problem{Variables: []Variable{{Name: "x", Low: 3, High: limit(1)}}}); got.Status != StatusInfeasible {
		t.Fatalf("solution = %+v", got)
	}
	// Two x's make an odd number only in halves.
	whole := Problem{Variables: []Variable{{Name: "x", Integer: true, High: limit(9)}}, Constraints: []Constraint{{Terms: map[string]float64{"x": 2}, Op: "=", Value: 5}}}
	if got := solve(t, whole); got.Status != StatusInfeasible {
		t.Fatalf("solution = %+v", got)
	}
}

func TestWholePlansMatchTryingEverything(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	for trial := range 60 {
		n := 3 + rng.Intn(4)
		p := Problem{Maximize: true}
		for i := range n {
			p.Variables = append(p.Variables, Variable{Name: fmt.Sprint("v", i), Objective: float64(rng.Intn(20) - 4), High: limit(3), Integer: true})
		}
		for range 2 {
			c := Constraint{Terms: map[string]float64{}, Op: "<=", Value: float64(10 + rng.Intn(20))}
			for i := range n {
				c.Terms[fmt.Sprint("v", i)] = float64(1 + rng.Intn(9))
			}
			p.Constraints = append(p.Constraints, c)
		}
		best := math.Inf(-1)
		for code := range int(math.Pow(4, float64(n))) {
			x := make([]float64, n)
			for i, rest := 0, code; i < n; i, rest = i+1, rest/4 {
				x[i] = float64(rest % 4)
			}
			if ok := p.verify(x, make([]float64, n), []float64{3, 3, 3, 3, 3, 3}[:n]); ok == nil {
				best = math.Max(best, p.objective(x))
			}
		}
		if got := solve(t, p); got.Status != StatusOptimal || math.Abs(*got.Objective-best) > 1e-6 {
			t.Fatalf("trial %d: %+v, want %v", trial, got, best)
		}
	}
}

func TestEveryPlanKeepsItsConstraints(t *testing.T) {
	rng := rand.New(rand.NewSource(2))
	kinds := map[string]int{}
	for range 200 {
		p := Problem{}
		for i := range 8 {
			p.Variables = append(p.Variables, Variable{Name: fmt.Sprint("v", i), Objective: rng.NormFloat64(), High: limit(5), Integer: i%3 == 0})
		}
		for range 4 {
			c := Constraint{Terms: map[string]float64{}, Op: []string{"<=", ">=", "="}[rng.Intn(3)], Value: 5 * rng.NormFloat64()}
			for i := range 8 {
				if rng.Intn(2) == 0 {
					c.Terms[fmt.Sprint("v", i)] = rng.NormFloat64()
				}
			}
			if len(c.Terms) > 0 {
				p.Constraints = append(p.Constraints, c)
			}
		}
		got := solve(t, p)
		kinds[got.Status]++
		if got.Status != StatusOptimal {
			continue
		}
		for i, c := range p.Constraints {
			sum := 0.0
			for name, w := range c.Terms {
				sum += w * got.Values[name]
			}
			if c.Op != ">=" && sum > c.Value+1e-4 || c.Op != "<=" && sum < c.Value-1e-4 {
				t.Fatalf("constraint %d: %v %s %v", i, sum, c.Op, c.Value)
			}
		}
	}
	if kinds[StatusOptimal] < 20 || kinds[StatusInfeasible] < 20 {
		t.Fatalf("the trials need both kinds: %v", kinds)
	}
}

func TestALimitStopsTheSearch(t *testing.T) {
	// Every plan of an even sum misses an odd target, and nothing shows it early.
	p := Problem{Variables: []Variable{}, Constraints: []Constraint{{Terms: map[string]float64{}, Op: "=", Value: 31}}}
	for i := range 40 {
		name := fmt.Sprint("v", i)
		p.Variables = append(p.Variables, Variable{Name: name, High: limit(1), Integer: true})
		p.Constraints[0].Terms[name] = 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	got, err := Solve(ctx, p)
	if err != nil || got.Status != StatusLimit {
		t.Fatalf("solution = %+v, %v", got, err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("the solver went on for %v", took)
	}
	p.Variables = make([]Variable, MaxVariables+1)
	if _, err := Solve(context.Background(), p); err == nil || !strings.Contains(err.Error(), "variables") {
		t.Fatalf("a problem over the limit was accepted: %v", err)
	}
}

func TestBadProblemsAreRefused(t *testing.T) {
	x := []Variable{{Name: "x"}}
	for name, p := range map[string]Problem{
		"twice": {Variables: []Variable{{Name: "x"}, {Name: "x"}}}, "nan": {Variables: []Variable{{Name: "x", Objective: math.NaN()}}},
		"operator": {Variables: x, Constraints: []Constraint{{Terms: map[string]float64{"x": 1}, Op: "<"}}}, "no terms": {Variables: x, Constraints: []Constraint{{Op: "<="}}},
		"unknown": {Variables: x, Constraints: []Constraint{{Terms: map[string]float64{"y": 1}, Op: "<="}}}, "weight": {Variables: x, Constraints: []Constraint{{Terms: map[string]float64{"x": math.Inf(1)}, Op: "<="}}},
	} {
		if _, err := Solve(context.Background(), p); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestStockPoliciesAreComparedOnTheSameDemand(t *testing.T) {
	rng := rand.New(rand.NewSource(3))
	demand := make([]float64, 200)
	for i := range demand {
		demand[i] = math.Max(0, 20+5*rng.NormFloat64())
	}
	plan := StockPlan{Demand: demand, LeadTime: 3, UnitMargin: 4, UnitCost: 6, CarryingRate: 0.3, StockoutCharge: 10, Seed: 1,
		Policies: []StockPolicy{{Name: "thin", ReorderPoint: 30, OrderUpTo: 60}, {Name: "right", ReorderPoint: 90, OrderUpTo: 130}, {Name: "hoard", ReorderPoint: 5000, OrderUpTo: 6000}}}
	got, err := SimulateStock(context.Background(), plan)
	if err != nil {
		t.Fatal(err)
	}
	if got[0].Name != "right" || got[0].FillRate < 0.98 || got[0].BestShare < 0.9 || got[0].Low >= got[0].High {
		t.Fatalf("outcomes = %+v", got)
	}
	again, _ := SimulateStock(context.Background(), plan)
	if again[0] != got[0] {
		t.Fatal("the same seed gave another answer")
	}
	// Without waiting and with steady demand the sum can be done by hand: 10 units a
	// day at 2 each, and a full day of stock left over every other day.
	steady := StockPlan{Demand: []float64{10, 10, 10, 10, 10, 10, 10, 10}, UnitMargin: 2, UnitCost: 365, CarryingRate: 0.1, Policies: []StockPolicy{{ReorderPoint: 0, OrderUpTo: 20}}}
	got, err = SimulateStock(context.Background(), steady)
	if err != nil {
		t.Fatal(err)
	}
	near(t, "profit", got[0].Profit, 8*10*2-4*10*0.1, 1e-6)
}

func TestPricesAreComparedByProfit(t *testing.T) {
	// With an elasticity of -3 the best price is 1.5 times the cost.
	plan := PricePlan{Prices: []float64{5, 6, 7, 8, 9, 10}, CurrentPrice: 8, CurrentUnits: 100, Elasticity: -3, UnitCost: 4, Periods: 1}
	got, err := SimulatePrices(context.Background(), plan)
	if err != nil || got[0].Name != "price 6" {
		t.Fatalf("outcomes = %+v, %v", got, err)
	}
	near(t, "profit", got[0].Profit, 100*math.Pow(6.0/8, -3)*2, 1e-3)
	plan.ElasticitySE = 0.8
	wide, err := SimulatePrices(context.Background(), plan)
	if err != nil || wide[0].High-wide[0].Low < 10 {
		t.Fatalf("an uncertain elasticity gave a sure answer: %+v, %v", wide, err)
	}
	// With little to sell, a low price gives money away.
	plan.Stock, plan.ElasticitySE = limit(50), 0
	if got, err = SimulatePrices(context.Background(), plan); err != nil || got[0].Name != "price 10" || got[0].Units != 50 {
		t.Fatalf("outcomes = %+v, %v", got, err)
	}
}

func TestSimulationsRefuseWhatTheyCannotPlay(t *testing.T) {
	ctx, demand := context.Background(), make([]float64, 20)
	ok := []StockPolicy{{ReorderPoint: 1, OrderUpTo: 2}}
	for i, p := range []StockPlan{
		{Demand: demand[:3], Policies: ok}, {Demand: demand, Policies: ok, LeadTime: -1}, {Demand: demand, Policies: ok, UnitCost: -1},
		{Demand: demand, Policies: []StockPolicy{{ReorderPoint: 3, OrderUpTo: 2}}}, {Demand: demand}, {Demand: demand, Policies: ok, Runs: MaxRuns + 1},
	} {
		if _, err := SimulateStock(ctx, p); err == nil {
			t.Errorf("stock plan %d was accepted", i)
		}
	}
	good := PricePlan{Prices: []float64{1}, CurrentPrice: 1, CurrentUnits: 1, Periods: 1, Elasticity: -1}
	for i, change := range []func(*PricePlan){
		func(p *PricePlan) { p.CurrentPrice = 0 }, func(p *PricePlan) { p.UnitCost = -1 }, func(p *PricePlan) { p.Elasticity = 1 }, func(p *PricePlan) { p.Prices = []float64{0} },
	} {
		p := good
		change(&p)
		if _, err := SimulatePrices(ctx, p); err == nil {
			t.Errorf("price plan %d was accepted", i)
		}
	}
	stop, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := SimulatePrices(stop, good); err == nil {
		t.Error("a cancelled simulation ran")
	}
}
