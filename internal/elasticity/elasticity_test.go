package elasticity

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"strings"
	"testing"
)

// shelf plants an own-price elasticity of -1.8, a cross-price elasticity of 0.6, a
// promotion lift of 50%, a dip of 20% after it, and a loss of 25% when the related
// item is on promotion. Dear items sell less, and the busy season has high prices.
func shelf(seed int64, scale float64, count bool) []map[string]any {
	rng := rand.New(rand.NewSource(seed))
	rows := []map[string]any{}
	for store := range 12 {
		for item := range 4 {
			level := rng.NormFloat64()
			last := 0.0
			for week := range 50 {
				// Prices and promotions of both items of a pair come from one seed.
				at := func(item int) (float64, float64) {
					r := rand.New(rand.NewSource(seed + int64(store*100000+item*1000+week)))
					promo := 0.0
					if r.Float64() < 0.2 {
						promo = 1
					}
					season := 0.2 * math.Sin(float64(week)/5)
					return math.Log(float64(1+3*item)) + season + 0.25*r.NormFloat64(), promo
				}
				price, promo := at(item)
				other, otherPromo := at(item ^ 1)
				eta := math.Log(scale) + level - 0.5*float64(item) + 2*math.Sin(float64(week)/5) - 1.8*price + 0.6*other + math.Log(1.5)*promo + math.Log(0.8)*last + math.Log(0.75)*otherPromo
				units := math.Exp(eta + 0.1*rng.NormFloat64())
				if count {
					units = poisson(rng, math.Exp(eta))
				}
				rows = append(rows, map[string]any{"store": fmt.Sprint(store), "item": fmt.Sprint(item), "week": week, "pair": item / 2, "units": units, "price": math.Exp(price), "promo": promo == 1})
				last = promo
			}
		}
	}
	return rows
}

func poisson(rng *rand.Rand, mean float64) float64 {
	if mean > 50 {
		return math.Max(0, math.Round(mean+math.Sqrt(mean)*rng.NormFloat64()))
	}
	limit, product, k := math.Exp(-mean), rng.Float64(), 0.0
	for product > limit {
		product *= rng.Float64()
		k++
	}
	return k
}

var full = Spec{Units: "units", Price: "price", Promo: "promo", Item: "item", Places: []string{"store"}, Time: "week", Related: "pair"}

func near(t *testing.T, what string, got, want, within float64) {
	t.Helper()
	if math.Abs(got-want) > within {
		t.Fatalf("%s is %v, want %v within %v", what, got, want, within)
	}
}

func TestThePlantedElasticityIsRecovered(t *testing.T) {
	for _, c := range []struct {
		method string
		scale  float64
		count  bool
	}{{LogLog, 1000, false}, {Poisson, 20, true}} {
		got, err := Estimate(context.Background(), shelf(1, c.scale, c.count), full)
		if err != nil {
			t.Fatal(err)
		}
		if got.Method != c.method || got.Series != 48 || got.Periods != 50 {
			t.Fatalf("method %s with %d series and %d periods", got.Method, got.Series, got.Periods)
		}
		near(t, c.method+" elasticity", got.Elasticity.Estimate, -1.8, 0.1)
		near(t, c.method+" cross price", got.CrossPrice.Estimate, 0.6, 0.15)
		near(t, c.method+" promotion", got.PromoLift.Percent, 50, 8)
		near(t, c.method+" after promotion", got.PullForward.Percent, -20, 6)
		near(t, c.method+" related promotion", got.RelatedPromo.Percent, -25, 6)
		if got.Elasticity.Low > -1.8 || got.Elasticity.High < -1.8 {
			t.Fatalf("the interval leaves out the truth: %+v", got.Elasticity)
		}
	}
}

func TestPricesThatMoveTogetherAreReported(t *testing.T) {
	rng := rand.New(rand.NewSource(2))
	rows := []map[string]any{}
	for store := range 12 {
		for week := range 30 {
			price := 5 + math.Mod(float64(week*7), 4)
			rows = append(rows, map[string]any{"store": store, "week": week, "price": price, "units": 1000*math.Pow(price, -1.2)*math.Exp(0.05*rng.NormFloat64()) + 1, "rain": rng.Float64()})
		}
	}
	got, err := Estimate(context.Background(), rows, Spec{Units: "units", Price: "price", Places: []string{"store"}, Time: "week", Controls: []string{"rain"}})
	if err != nil {
		t.Fatal(err)
	}
	near(t, "elasticity", got.Elasticity.Estimate, -1.2, 0.1)
	if !strings.Contains(strings.Join(got.Notes, " "), "everywhere at the same time") || len(got.Controls) != 1 {
		t.Fatalf("result = %+v", got)
	}
}

func TestUnusableRequestsAreRefused(t *testing.T) {
	flat := []map[string]any{}
	for i := range 20 {
		flat = append(flat, map[string]any{"units": i % 3, "price": 2.0, "week": i})
	}
	for name, c := range map[string]struct {
		rows []map[string]any
		spec Spec
	}{
		"no columns": {flat, Spec{}}, "no rows": {nil, Spec{Units: "units", Price: "price"}}, "one price": {flat, Spec{Units: "units", Price: "price"}},
		"related without items": {flat, Spec{Units: "units", Price: "price", Related: "x"}}, "method": {flat, Spec{Units: "units", Price: "price", Method: "magic"}},
		"logs of zero": {flat, Spec{Units: "units", Price: "price", Method: LogLog}},
	} {
		if _, err := Estimate(context.Background(), c.rows, c.spec); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}
