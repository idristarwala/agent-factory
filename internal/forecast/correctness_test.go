package forecast

import (
	"math"
	"strings"
	"testing"
)

func assertClose(t *testing.T, what string, got, want, tol float64) {
	t.Helper()
	if math.Abs(got-want) > tol {
		t.Fatalf("%s = %v, want %v", what, got, want)
	}
}

func TestMSTLKeepsEachSeasonAtItsPhase(t *testing.T) {
	week := []float64{0, 5, -3, 8, -6, 2, -6}
	short := []float64{4, -1, -3}
	truth := map[string]func(i int) float64{
		"one season":  func(i int) float64 { return 100 + week[i%7] },
		"two seasons": func(i int) float64 { return 100 + week[i%7] + short[i%3] },
	}
	periods := map[string][]int{"one season": {7}, "two seasons": {3, 7}}
	for name, at := range truth {
		for _, n := range []int{42, 45, 65} { // whole and part seasons
			history := make([]float64, n)
			for i := range history {
				history[i] = at(i)
			}
			for h, got := range MSTL(history, 14, periods[name]) {
				// A part season leaves a small share of one profile in the other.
				assertClose(t, name, got, at(n+h), 1.5)
			}
		}
	}
}

func TestCRPSOfAPointForecastIsTheAbsoluteError(t *testing.T) {
	for _, q := range [][]float64{{0.5}, {0.1, 0.5, 0.9}} {
		quantiles := map[float64][]float64{}
		for _, level := range q {
			quantiles[level] = []float64{8}
		}
		assertClose(t, "CRPS", CRPSFromQuantiles([]float64{10}, quantiles), 2, 1e-9)
	}
}

func TestReconcileRefusesCyclesAndRepeatedNodes(t *testing.T) {
	node := func(id, parent string) HierarchyNode {
		return HierarchyNode{ID: id, Parent: parent, Forecast: []float64{1}}
	}
	for name, nodes := range map[string][]HierarchyNode{
		"own parent": {node("a", "a"), node("b", "")},
		"two nodes":  {node("a", "b"), node("b", "a"), node("leaf", "a")},
		"repeated":   {node("a", ""), node("b", "a"), node("b", "a")},
	} {
		if _, err := ReconcileMinT(nodes, true); err == nil {
			t.Fatalf("%s was accepted", name)
		}
	}
	got, err := ReconcileMinT([]HierarchyNode{node("leaf", "mid"), node("mid", "top"), node("top", "")}, true)
	if err != nil || !got.Coherent {
		t.Fatalf("a chain must still reconcile: %#v %v", got, err)
	}
}

func TestAsOfNeedsATimeForEveryValue(t *testing.T) {
	values := []float64{1, 2, 3}
	for name, stamps := range map[string][]string{
		"none":       nil,
		"too few":    {"2026-01-01"},
		"empty":      {"2026-01-01", "", "2026-01-03"},
		"unreadable": {"2026-01-01", "soon", "2026-01-03"},
	} {
		if got, err := ApplyCutoff(values, stamps, "2026-01-02", 0, false); err == nil {
			t.Fatalf("%s: kept %v", name, got.Values)
		}
	}
	// Both cutoffs hold when both are given.
	stamps := []string{"2026-01-01", "2026-01-02", "2026-01-03"}
	got, err := ApplyCutoff(values, stamps, "2026-01-01", 2, false)
	if err != nil || len(got.Values) != 1 || got.DroppedFuture != 2 {
		t.Fatalf("as_of was ignored beside cutoff_index: %#v %v", got, err)
	}
}

func TestPlainValuesCanCarryTimestamps(t *testing.T) {
	values, stamps := []any{}, []any{}
	for i := 0; i < 20; i++ {
		values = append(values, float64(i))
		stamps = append(stamps, "2026-01-"+string(rune('0'+(i+1)/10))+string(rune('0'+(i+1)%10)))
	}
	got, _, err := pitSeries(map[string]any{"values": values, "timestamps": stamps, "as_of": "2026-01-12"})
	if err != nil || len(got) != 12 {
		t.Fatalf("got %v %v", got, err)
	}
	for name, bad := range map[string]any{"short": stamps[:3], "numbers": []any{1.0}, "text": "2026-01-01"} {
		if _, _, err := pitSeries(map[string]any{"values": values, "timestamps": bad}); err == nil {
			t.Fatalf("%s timestamps were accepted", name)
		}
	}
}

func TestBacktestPeriodIgnoresTheHoldout(t *testing.T) {
	run := func(change bool) []any {
		values := make([]any, 60)
		for i := range values {
			v := 10 + 5*math.Sin(2*math.Pi*float64(i)/6)
			if change && i >= 54 {
				v = 400 * float64(i%2)
			}
			values[i] = v
		}
		raw, err := Handle(ToolBacktestForecast, map[string]any{"values": values, "horizon": 6, "model": "seasonal_naive", "origins": 1})
		if err != nil {
			t.Fatal(err)
		}
		out := raw.(map[string]any)
		return []any{out["period"], out["folds"].([]map[string]any)[0]["period"]}
	}
	plain, changed := run(false), run(true)
	if plain[0] != changed[0] || plain[1] != changed[1] || plain[0] != plain[1] {
		t.Fatalf("period moved with the holdout: %v then %v", plain, changed)
	}
}

func TestImputeStockoutsRespectsTheCutoff(t *testing.T) {
	sales := []any{10.0, 10.0, 0.0, 900.0, 900.0}
	stock := []any{5.0, 5.0, 0.0, 5.0, 5.0}
	stamps := []any{"2026-01-01", "2026-01-02", "2026-01-03", "2026-01-04", "2026-01-05"}
	for name, cut := range map[string]map[string]any{
		"index": {"cutoff_index": 3},
		"as_of": {"as_of": "2026-01-03", "timestamps": stamps},
	} {
		cut["sales"], cut["inventory"] = sales, stock
		raw, err := Handle(ToolImputeStockouts, cut)
		if err != nil {
			t.Fatal(err)
		}
		got := raw.(map[string]any)["imputed"].([]float64)
		if len(got) != 3 || got[2] != 10 {
			t.Fatalf("%s: later sales reached the imputed value: %v", name, got)
		}
	}
	_, err := Handle(ToolImputeStockouts, map[string]any{"sales": sales})
	if err == nil || !strings.Contains(err.Error(), "inventory is required") {
		t.Fatalf("err=%v", err)
	}
}
