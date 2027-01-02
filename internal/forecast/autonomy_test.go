package forecast

import (
	"fmt"
	"math"
	"math/rand"
	"reflect"
	"strings"
	"testing"
)

// shop builds daily rows for stores of size 1, 2, 3 and so on, with a weekly
// pattern, promotions that add 20 and holidays that take 6 away, all times size.
func shop(stores, days int, seed int64) []any {
	rng := rand.New(rand.NewSource(seed))
	week := []float64{0, 9, -4, 7, -6, 3, -9}
	var rows []any
	for s := 0; s < stores; s++ {
		for t := 0; t < days; t++ {
			promo, holiday := 0.0, 0.0
			if rng.Intn(8) == 0 {
				promo = 1
			}
			if t%29 == 11 {
				holiday = 1
			}
			y := float64(s+1) * (40 + week[t%7] + 20*promo - 6*holiday + rng.NormFloat64())
			rows = append(rows, map[string]any{"series_id": fmt.Sprintf("s%d", s), "t": t, "y": y, "promo": promo, "holiday": holiday, "price": 2.0})
		}
	}
	return rows
}

func panel(t *testing.T, args map[string]any) PanelForecast {
	t.Helper()
	got, err := Handle(ToolForecastGlobalPanel, args)
	if err != nil {
		t.Fatal(err)
	}
	return got.(PanelForecast)
}

func TestPanelUsesThePlannedCalendar(t *testing.T) {
	rows := shop(5, 90, 1)
	plain := panel(t, map[string]any{"rows": rows, "horizon": 7})
	if len(plain.Assumed) != 2 {
		t.Fatalf("assumptions about promo and holiday are not reported: %v", plain.Assumed)
	}
	var future []any
	for d := 90; d < 97; d++ {
		future = append(future, map[string]any{"t": d, "promo": 0.0, "holiday": 0.0, "price": 2.0})
	}
	future[2].(map[string]any)["holiday"] = 1.0
	future = append(future, map[string]any{"series_id": "s1", "t": 94, "promo": 1.0})
	planned := panel(t, map[string]any{"rows": rows, "horizon": 7, "future": future})
	if len(planned.Assumed) != 0 {
		t.Fatalf("a full plan left assumptions: %v", planned.Assumed)
	}
	assertClose(t, "promotion", planned.Point["s1"][4]-plain.Point["s1"][4], 2*20, 4)
	assertClose(t, "holiday", planned.Point["s2"][2]-plain.Point["s2"][2], 3*-6, 6)
	assertClose(t, "another store's promotion", planned.Point["s2"][4]-plain.Point["s2"][4], 0, 2)
}

func TestPanelCannotSeeOutcomesAfterTheOrigin(t *testing.T) {
	rows := shop(3, 80, 2)
	want := panel(t, map[string]any{"rows": rows, "horizon": 5, "cutoff_time": 69})
	for _, raw := range rows {
		if row := raw.(map[string]any); row["t"].(int) > 69 {
			row["y"], row["promo"] = 1e6, 1.0
		}
	}
	if got := panel(t, map[string]any{"rows": rows, "horizon": 5, "cutoff_time": 69}); !reflect.DeepEqual(got, want) {
		t.Fatal("rows after the cutoff changed the forecast")
	}
	for name, future := range map[string]any{
		"an outcome":      []any{map[string]any{"t": 71, "promo": 1.0, "y": 50.0}},
		"a past period":   []any{map[string]any{"t": 69, "promo": 1.0}},
		"unknown feature": []any{map[string]any{"t": 71, "features": map[string]any{"rain": 1.0}}},
		"no time":         []any{map[string]any{"promo": 1.0}},
		"the same twice":  []any{map[string]any{"t": 71}, map[string]any{"t": 71}},
		"not a list":      "promo",
	} {
		if _, err := Handle(ToolForecastGlobalPanel, map[string]any{"rows": rows, "horizon": 5, "cutoff_time": 69, "future": future}); err == nil {
			t.Errorf("future with %s was accepted", name)
		}
	}
}

func TestPanelTakesFurtherFeatures(t *testing.T) {
	rng := rand.New(rand.NewSource(3))
	var rows, future []any
	for d := 0; d < 80; d++ {
		heat := rng.Float64() * 10
		rows = append(rows, map[string]any{"series_id": "a", "t": d, "y": 30 + 4*heat + rng.NormFloat64(), "features": map[string]any{"heat": heat}})
	}
	for d, heat := range []float64{0, 10} {
		future = append(future, map[string]any{"t": 80 + d, "features": map[string]any{"heat": heat}})
	}
	got := panel(t, map[string]any{"rows": rows, "horizon": 2, "future": future}).Point["a"]
	assertClose(t, "cold day", got[0], 30, 3)
	assertClose(t, "hot day", got[1], 70, 3)
	if _, err := Handle(ToolForecastGlobalPanel, map[string]any{"rows": rows, "horizon": 3, "future": future}); err == nil || !strings.Contains(err.Error(), "heat") {
		t.Fatalf("a missing future feature must be refused: %v", err)
	}
	delete(rows[5].(map[string]any), "features")
	if _, err := Handle(ToolForecastGlobalPanel, map[string]any{"rows": rows, "horizon": 2, "future": future}); err == nil {
		t.Fatal("a past row without the feature was accepted")
	}
}

func TestPanelModelsEachWeekdayAndKeepsLevels(t *testing.T) {
	rows := shop(4, 84, 4)
	got := panel(t, map[string]any{"rows": rows, "horizon": 7}).Point["s0"]
	for h, want := range []float64{40, 49, 36, 47, 34, 43, 31} {
		assertClose(t, fmt.Sprintf("weekday %d", h), got[h], want, 4)
	}
	var flat []any
	for s, level := range []float64{3, 500} {
		for d := 0; d < 40; d++ {
			flat = append(flat, map[string]any{"series_id": fmt.Sprint(s), "t": d, "y": level})
		}
	}
	levels := panel(t, map[string]any{"rows": flat, "horizon": 14}).Point
	for h := 0; h < 14; h++ {
		assertClose(t, "low level", levels["0"][h], 3, 2)
		assertClose(t, "high level", levels["1"][h], 500, 2)
	}
}

func TestRidgeIgnoresTheUnitOfAFeature(t *testing.T) {
	rng := rand.New(rand.NewSource(6))
	var x, scaled [][]float64
	var y []float64
	for i := 0; i < 50; i++ {
		a, b := rng.NormFloat64(), rng.NormFloat64()
		x, scaled = append(x, []float64{a, b, 7}), append(scaled, []float64{a * 1e-4, b + 1000, 7})
		y = append(y, 900+3*a-2*b)
	}
	one, two := fitRidge(x, y, 1), fitRidge(scaled, y, 1)
	assertClose(t, "prediction", one.predict([]float64{1, 1, 7}), two.predict([]float64{1e-4, 1001, 7}), 1e-6)
	assertClose(t, "the level", one.predict([]float64{0, 0, 7}), 900, 0.2)
}

func TestNewSeriesFollowsItsPeers(t *testing.T) {
	var rows []any
	rng := rand.New(rand.NewSource(7))
	series := []any{map[string]any{"series_id": "new", "attributes": map[string]any{"kind": "city"}}}
	for s := 0; s < 6; s++ {
		kind, level := "city", 200.0
		if s >= 3 {
			kind, level = "village", 20
		}
		id := fmt.Sprintf("s%d", s)
		series = append(series, map[string]any{"series_id": id, "attributes": map[string]any{"kind": kind}})
		for d := 0; d < 60; d++ {
			rows = append(rows, map[string]any{"series_id": id, "t": d, "y": level * (1 + 0.3*float64(d%7)/6 + 0.02*rng.NormFloat64())})
		}
	}
	got := panel(t, map[string]any{"rows": rows, "horizon": 7, "series": series})
	if cold := got.ColdStart["new"]; cold.Peers != 3 || cold.Observations != 0 || len(cold.MatchedOn) != 1 {
		t.Fatalf("cold start %#v", got.ColdStart)
	}
	if len(got.ColdStart) != 1 {
		t.Fatalf("series with history were treated as new: %#v", got.ColdStart)
	}
	assertClose(t, "city level", mean(got.Point["new"]), 230, 25)
	// A few real rows move the level, and still leave the peers' pattern.
	for d := 56; d < 60; d++ {
		rows = append(rows, map[string]any{"series_id": "new", "t": d, "y": 400.0})
	}
	after := panel(t, map[string]any{"rows": rows, "horizon": 7, "series": series})
	if after.ColdStart["new"].Observations != 4 || mean(after.Point["new"]) < 260 {
		t.Fatalf("own rows were ignored: %v", after.Point["new"])
	}
	// Without attributes the series is still forecast, from all others.
	lone := panel(t, map[string]any{"rows": rows, "horizon": 7})
	if len(lone.Point["new"]) != 7 || lone.ColdStart["new"].Peers != 6 {
		t.Fatalf("short series dropped: %#v", lone.ColdStart)
	}
}

// Demand with rare large days: most are near 10, and some reach far higher.
func skewed(rng *rand.Rand) float64 { return 8 + 3*math.Exp(rng.NormFloat64()) }

func TestQuantilesAreAsymmetricAndCover(t *testing.T) {
	levels := []any{0.05, 0.5, 0.8, 0.95}
	below := map[string]map[string]int{"forecast_series": {}, "forecast_intermittent": {}, "panel": {}}
	total := map[string]int{}
	up, down := map[string]float64{}, map[string]float64{}
	count := func(tool string, quantiles map[string][]float64, actual []float64) {
		for h, v := range actual {
			for _, key := range []string{"0.80", "0.95"} {
				if v <= quantiles[key][h] {
					below[tool][key]++
				}
			}
			total[tool]++
		}
		middle := quantiles["0.50"][0]
		up[tool] += (quantiles["0.95"][0] - middle) / middle
		down[tool] += (middle - quantiles["0.05"][0]) / middle
	}
	for seed := int64(0); seed < 60; seed++ {
		rng := rand.New(rand.NewSource(seed))
		values := make([]any, 120)
		for i := range values {
			values[i] = skewed(rng)
		}
		actual := make([]float64, 7)
		for h := range actual {
			actual[h] = skewed(rng)
		}
		for _, tool := range []string{ToolForecastSeries, ToolForecastIntermittent} {
			args := map[string]any{"values": values, "horizon": 7, "quantiles": levels}
			if tool == ToolForecastSeries {
				args["model"] = "theta"
			}
			raw, err := Handle(tool, args)
			if err != nil {
				t.Fatal(err)
			}
			out := raw.(map[string]any)
			if out["quantile_method"] != quantilesBacktest {
				t.Fatalf("method %v", out["quantile_method"])
			}
			count(tool, out["quantiles"].(map[string][]float64), actual)
		}
	}
	for seed := int64(0); seed < 15; seed++ {
		rng := rand.New(rand.NewSource(seed))
		var rows []any
		future := map[string][]float64{}
		for s := 0; s < 6; s++ {
			id, size := fmt.Sprint(s), math.Pow(3, float64(s))
			for d := 0; d < 97; d++ {
				if y := size * skewed(rng); d < 90 {
					rows = append(rows, map[string]any{"series_id": id, "t": d, "y": y})
				} else {
					future[id] = append(future[id], y)
				}
			}
		}
		got := panel(t, map[string]any{"rows": rows, "horizon": 7, "quantiles": levels})
		if got.QuantileMethod != quantilesBacktest {
			t.Fatalf("method %v", got.QuantileMethod)
		}
		for id, actual := range future {
			count("panel", got.Quantiles[id], actual)
		}
	}
	for tool, got := range below {
		if up[tool] < 1.4*down[tool] {
			t.Errorf("%s: on average the range reaches %v up and %v down for skewed demand", tool, up[tool], down[tool])
		}
		for key, want := range map[string]float64{"0.80": 0.80, "0.95": 0.95} {
			if share := float64(got[key]) / float64(total[tool]); math.Abs(share-want) > 0.05 {
				t.Errorf("%s: %s covers %.3f of %d", tool, key, share, total[tool])
			}
		}
	}
}

func TestShortSeriesSaysItsRangeIsApproximate(t *testing.T) {
	raw, err := Handle(ToolForecastSeries, map[string]any{"values": []any{1.0, 2.0, 1.0, 3.0, 2.0}, "horizon": 2})
	if err != nil {
		t.Fatal(err)
	}
	if out := raw.(map[string]any); out["quantile_method"] != quantilesNormal || out["quantiles"].(map[string][]float64)["0.10"][0] < 0 {
		t.Fatalf("%#v", out)
	}
}

func TestSeriesForecastUsesPlannedCovariates(t *testing.T) {
	rng := rand.New(rand.NewSource(8))
	var values, promo, stamps []any
	for i := 0; i < 100; i++ {
		on := 0.0
		if rng.Intn(6) == 0 {
			on = 1
		}
		promo = append(promo, on)
		values = append(values, 50+10*math.Sin(2*math.Pi*float64(i)/7)+30*on+rng.NormFloat64())
		stamps = append(stamps, fmt.Sprintf("2026-%02d-%02d", 1+i/28, 1+i%28))
	}
	run := func(args map[string]any) []float64 {
		t.Helper()
		args["values"], args["horizon"] = values, 7
		raw, err := Handle(ToolForecastSeries, args)
		if err != nil {
			t.Fatal(err)
		}
		return raw.(map[string]any)["point"].([]float64)
	}
	with := func(day float64) map[string]any {
		return map[string]any{
			"covariates":        map[string]any{"promo": promo},
			"future_covariates": map[string]any{"promo": []any{0.0, 0.0, day, 0.0, 0.0, 0.0, 0.0}},
		}
	}
	off, on := run(with(0)), run(with(1))
	assertClose(t, "promotion", on[2]-off[2], 30, 3)
	assertClose(t, "the day after", on[3]-off[3], 0, 1e-9)
	for h, got := range off {
		assertClose(t, "a plain week", got, 50+10*math.Sin(2*math.Pi*float64(100+h)/7), 6)
	}
	// Under a cutoff the covariate is cut with the series.
	early := with(0)
	early["as_of"], early["timestamps"] = "2026-03-10", stamps
	want := run(early)
	for i := 80; i < 100; i++ {
		promo[i] = 1.0
	}
	if got := run(early); !reflect.DeepEqual(got, want) {
		t.Fatal("covariate values after the cutoff changed the forecast")
	}
	for name, bad := range map[string]map[string]any{
		"no plan":      {"covariates": map[string]any{"promo": promo}},
		"short plan":   {"covariates": map[string]any{"promo": promo}, "future_covariates": map[string]any{"promo": []any{1.0}}},
		"longer past":  {"covariates": map[string]any{"promo": append(append([]any{}, promo...), 1.0)}, "future_covariates": map[string]any{"promo": promo}},
		"only a plan":  {"future_covariates": map[string]any{"promo": promo}},
		"wrong shape":  {"covariates": promo},
		"wrong future": {"covariates": map[string]any{"promo": promo}, "future_covariates": promo},
	} {
		bad["values"], bad["horizon"] = values, 7
		if _, err := Handle(ToolForecastSeries, bad); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestStockoutsDoNotReadLaterStockoutsAsZero(t *testing.T) {
	sales := []float64{10, 10, 0, 10, 0, 0, 10, 10}
	stock := []float64{5, 5, 0, 5, 0, 0, 5, 5}
	got, windows, _ := ImputeStockouts(sales, stock)
	if len(windows) != 2 || got[2] != 10 || got[4] != 10 || got[5] != 10 {
		t.Fatalf("imputed %v windows %v", got, windows)
	}
	sales[6], sales[7] = 1e6, 1e6
	raw, err := Handle(ToolImputeStockouts, map[string]any{"sales": []any{0.0, 10.0, 0.0, 900.0}, "inventory": []any{0.0, 5.0, 0.0, 5.0}, "past_only": true})
	if err != nil {
		t.Fatal(err)
	}
	if past := raw.(map[string]any)["imputed"].([]float64); past[2] != 10 || past[0] != 0 {
		t.Fatalf("past-only imputation read later sales: %v", past)
	}
	if past, _, flags := ImputeStockoutsFromPast(sales, stock); past[4] != 10 || !flags[4] {
		t.Fatalf("past %v flags %v", past, flags)
	}
}
