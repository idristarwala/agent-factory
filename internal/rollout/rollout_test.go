package rollout

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/optimize"
)

var (
	yes, no = true, false
	start   = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
)

func measure() Measure {
	return Measure{Metric: Metric{Column: "sales", HigherIsBetter: &yes}, Unit: "store", Time: "week", Periods: 4, MinEffect: 5, Guards: []Metric{{Column: "margin", HigherIsBetter: &yes}}}
}

func units(n int) []string {
	var out []string
	for i := range n {
		out = append(out, fmt.Sprintf("S%02d", i))
	}
	return out
}

// weeks makes weekly rows. after says what the change adds to sales and margin in
// the stores of treated, in each week that begins after the change.
func weeks(seed int64, n int, treated []string, changed time.Time, sales, margin float64) []map[string]any {
	rng := rand.New(rand.NewSource(seed))
	on := map[string]bool{}
	for _, u := range treated {
		on[u] = true
	}
	var out []map[string]any
	for i, u := range units(20) {
		for w := range n {
			at := start.AddDate(0, 0, 7*w)
			s, m := 100+4*float64(i)+rng.NormFloat64(), 30+rng.NormFloat64()
			if on[u] && at.After(changed) {
				s, m = s+sales, m+margin
			}
			out = append(out, map[string]any{"store": u, "week": at.Format("2006-01-02"), "sales": s, "margin": m})
		}
	}
	return out
}

func TestSimulate(t *testing.T) {
	ctx := context.Background()
	price := func(to float64) Simulation {
		return Simulation{Price: &PriceChange{NewPrice: to, PricePlan: optimize.PricePlan{CurrentPrice: 10, CurrentUnits: 100, Elasticity: -2, ElasticitySE: 0.3, UnitCost: 6, Periods: 4}}}
	}
	got, err := Simulate(ctx, price(8), 0)
	if err != nil || *got.Units <= 0 || *got.ProfitUSD >= 0 || !strings.Contains(got.Reject, "more units") {
		t.Fatalf("a discount that destroys margin: %+v %v", got, err)
	}
	got, err = Simulate(ctx, price(11), 0)
	if err != nil || got.Reject != "" || *got.ProfitUSD <= 0 || *got.StakeUSD < *got.ProfitUSD {
		t.Fatalf("a better price: %+v %v", got, err)
	}
	if got, err = Simulate(ctx, price(11), 1e6); err != nil || !strings.Contains(got.Reject, "costs") {
		t.Fatalf("a cost above the gain: %+v %v", got, err)
	}
	demand := make([]float64, 60)
	for i := range demand {
		demand[i] = 10 + 6*math.Sin(float64(i*i))
	}
	stock := Simulation{Stock: &StockChange{StockPlan: optimize.StockPlan{Demand: demand, LeadTime: 2, UnitMargin: 5, UnitCost: 5, CarryingRate: 0.2, DaysPerPeriod: 1}, Current: optimize.StockPolicy{ReorderPoint: 5, OrderUpTo: 25}, New: optimize.StockPolicy{ReorderPoint: 35, OrderUpTo: 60}}}
	if got, err = Simulate(ctx, stock, 0); err != nil || got.Reject != "" || *got.Units <= 0 {
		t.Fatalf("more safety stock: %+v %v", got, err)
	}
	stock.Stock.UnitMargin = 0
	for name, s := range map[string]Simulation{"nothing": {}, "no margin": stock, "both": {Price: price(9).Price, Stock: stock.Stock}, "same price": price(10)} {
		if _, err := Simulate(ctx, s, 0); err == nil {
			t.Errorf("%s was simulated", name)
		}
	}
}

func TestEstimatedValueStaysUnknownWithoutAWorth(t *testing.T) {
	if got := Estimated("experiment", 2, 1, 3, nil, 10, 4, 5); got.ProfitUSD != nil || got.StakeUSD != nil || len(got.Flags) == 0 || got.Reject != "" {
		t.Fatalf("%+v", got)
	}
	worth := 0.5
	if got := Estimated("experiment", 2, 1, 3, &worth, 10, 4, 5); *got.ProfitUSD != 40 || *got.StakeUSD != 60 || got.Reject != "" {
		t.Fatalf("%+v", got)
	}
	worth = -0.5
	if got := Estimated("experiment", 2, 1, 3, &worth, 10, 4, 5); got.Reject == "" {
		t.Fatalf("each extra step loses money, and it was not rejected: %+v", got)
	}
}

func TestNeedsPerson(t *testing.T) {
	small, large := 100.0, 10000.0
	for name, c := range map[string]struct {
		mode  string
		v     Value
		share float64
		cost  float64
		want  bool
	}{
		"autonomous never":       {model.GovernanceAutonomous, Value{StakeUSD: &large}, 1, large, false},
		"human_governed always":  {model.GovernanceHumanGoverned, Value{StakeUSD: &small}, 0.1, 0, true},
		"an unknown mode always": {"", Value{StakeUSD: &small}, 0.1, 0, true},
		"hybrid small":           {model.GovernanceHybrid, Value{StakeUSD: &small}, 1, 0, false},
		"hybrid large":           {model.GovernanceHybrid, Value{StakeUSD: &large}, 1, 0, true},
		"hybrid small canary":    {model.GovernanceHybrid, Value{StakeUSD: &large}, 0.05, 0, false},
		"hybrid costly":          {model.GovernanceHybrid, Value{StakeUSD: &small}, 1, 1000, true},
		"hybrid unknown value":   {model.GovernanceHybrid, Value{}, 0.1, 0, true},
	} {
		if got := NeedsPerson(c.mode, model.RolloutPolicy{}, c.v, c.share, c.cost); (got != "") != c.want {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func TestSplitKeepsTheLimitsAndBalancesTheGroups(t *testing.T) {
	ctx := context.Background()
	for seed := range int64(30) {
		g, err := Split(ctx, weeks(seed, 16, nil, start, 0, 0), units(20), measure(), model.RolloutPolicy{CanaryShare: 0.25, CanaryUnits: 4}, seed)
		if err != nil {
			t.Fatal(err)
		}
		if len(g.Canary) != 4 || len(g.Control) != 4 || len(g.Rest) != 12 || g.Period != 7 {
			t.Fatalf("%+v", g)
		}
	}
	rows := weeks(1, 16, nil, start, 0, 0)
	for name, c := range map[string]struct {
		rows  []map[string]any
		units []string
	}{
		"too few units":    {rows, units(6)},
		"no history":       {nil, units(20)},
		"short history":    {weeks(1, 5, nil, start, 0, 0), units(20)},
		"time is no date":  {[]map[string]any{{"store": "S00", "week": "W1", "sales": 1}}, units(20)},
		"units never seen": {rows, []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j"}},
	} {
		if _, err := Split(ctx, c.rows, c.units, measure(), model.RolloutPolicy{}, 1); err == nil {
			t.Errorf("%s was split", name)
		}
	}
}

func TestRead(t *testing.T) {
	ctx := context.Background()
	m := measure()
	g, err := Split(ctx, weeks(3, 16, nil, start, 0, 0), units(20), m, model.RolloutPolicy{}, 3)
	if err != nil {
		t.Fatal(err)
	}
	// The change is made in the middle of week 16, which then counts for neither side.
	changed := start.AddDate(0, 0, 16*7+3)
	after := func(w int) time.Time { return changed.AddDate(0, 0, 4+7*w) }
	for name, c := range map[string]struct {
		sales, margin float64
		weeks         int
		want          string
		periods       int
	}{
		"gain":              {8, 0, 4, Advance, 4},
		"loss":              {-8, 0, 4, RollBack, 4},
		"early loss":        {-20, 0, 2, RollBack, 2},
		"early gain":        {8, 0, 3, Wait, 3},
		"first week":        {-20, 0, 1, Wait, 1},
		"no change":         {0, 0, 4, RollBack, 4},
		"margin destroyed":  {8, -10, 4, RollBack, 4},
		"looks later again": {8, 0, 7, Advance, 4},
	} {
		rows := weeks(4, 30, g.Canary, changed, c.sales, c.margin)
		got, err := Read(ctx, rows, m, g, changed, time.Time{}, after(c.weeks))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got.Decision != c.want || got.Periods != c.periods || got.Stage != StageCanary {
			t.Errorf("%s: %s after %d periods: %s", name, got.Decision, got.Periods, got.Reason)
		}
		for _, row := range got.Rows {
			if row["week"] == start.AddDate(0, 0, 16*7).Format("2006-01-02") {
				t.Fatalf("%s: the week of the change was counted", name)
			}
		}
	}
	m.HigherIsBetter = &no
	rows := weeks(4, 30, g.Canary, changed, 8, 0)
	if got, err := Read(ctx, rows, m, g, changed, time.Time{}, after(4)); err != nil || got.Decision != RollBack {
		t.Fatalf("a rise where a fall is good: %+v %v", got, err)
	}
	if _, err := Read(ctx, []map[string]any{{"store": g.Canary[0], "week": "soon"}}, m, g, changed, time.Time{}, after(4)); err == nil {
		t.Fatal("a time that is no date was read")
	}
}

func TestReadFullRollout(t *testing.T) {
	ctx := context.Background()
	m := measure()
	g, err := Split(ctx, weeks(3, 16, nil, start, 0, 0), units(20), m, model.RolloutPolicy{}, 3)
	if err != nil {
		t.Fatal(err)
	}
	canary, full := start.AddDate(0, 0, 16*7), start.AddDate(0, 0, 21*7)
	treated := append(append([]string{}, g.Canary...), g.Rest...)
	for name, c := range map[string]struct {
		lift float64
		want string
	}{"gain": {8, Advance}, "nothing": {0, Advance}, "loss": {-8, RollBack}} {
		got, err := Read(ctx, weeks(5, 40, treated, full, c.lift, 0), m, g, canary, full, full.AddDate(0, 0, 5*7))
		if err != nil || got.Decision != c.want || got.Stage != StageFull || got.Result.Treated != 16 {
			t.Errorf("%s: %+v %v", name, got, err)
		}
	}
}

func TestEarlyLooksRarelyStopAHarmlessChange(t *testing.T) {
	ctx := context.Background()
	m := measure()
	m.Guards = nil
	m.Periods = 8
	stopped := 0
	const runs = 200
	for seed := range int64(runs) {
		g, err := Split(ctx, weeks(seed, 32, nil, start, 0, 0), units(20), m, model.RolloutPolicy{}, seed)
		if err != nil {
			t.Fatal(err)
		}
		changed := start.AddDate(0, 0, 32*7)
		rows := weeks(seed, 41, nil, changed, 0, 0)
		for w := 3; w < 8; w++ {
			got, err := Read(ctx, rows, m, g, changed, time.Time{}, changed.AddDate(0, 0, 7*(w+1)))
			if err != nil {
				t.Fatal(err)
			}
			if got.Decision == RollBack {
				stopped++
				break
			}
		}
	}
	if stopped > runs/20 {
		t.Fatalf("%d of %d harmless changes were stopped early", stopped, runs)
	}
}
