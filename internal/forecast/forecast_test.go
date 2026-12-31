package forecast

import (
	"fmt"
	"math"
	"strings"
	"testing"
)

func seasonalTrend(n, period int) []float64 {
	out := make([]float64, n)
	for i := 0; i < n; i++ {
		out[i] = 20 + 0.15*float64(i) + 6*math.Sin(2*math.Pi*float64(i)/float64(period))
	}
	return out
}

func TestHoltWintersBeatsSeasonalNaiveOnTrend(t *testing.T) {
	series := seasonalTrend(84, 7)
	history, actual := series[:56], series[56:]
	period := 7
	naive := SeasonalNaive(history, len(actual), period)
	hw := HoltWinters(history, len(actual), period)
	maseN := MASE(actual, naive, history, period)
	maseH := MASE(actual, hw, history, period)
	if maseH >= maseN*0.8 {
		t.Fatalf("holt-winters MASE %.3f did not beat seasonal naive %.3f by 20%%", maseH, maseN)
	}
}

func TestCutoffDropsFutureAndCanRefuse(t *testing.T) {
	values := []float64{1, 2, 3, 4, 5}
	stamps := []string{"2026-01-01", "2026-01-02", "2026-01-03", "2026-01-04", "2026-01-05"}
	cut, err := ApplyCutoff(values, stamps, "2026-01-03", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(cut.Values) != 3 || cut.DroppedFuture != 2 {
		t.Fatalf("cut=%#v", cut)
	}
	if _, err := ApplyCutoff(values, stamps, "2026-01-03", 0, true); err == nil {
		t.Fatal("expected refuse_future error")
	}
}

func TestForecastSeriesLabelsGoFallback(t *testing.T) {
	series := seasonalTrend(40, 7)
	raw := make([]any, len(series))
	for i, v := range series {
		raw[i] = v
	}
	got, err := Handle(ToolForecastSeries, map[string]any{"values": raw, "horizon": 7, "period": 7})
	if err != nil {
		t.Fatal(err)
	}
	row := got.(map[string]any)
	if row["engine"] != EngineGoFallback {
		t.Fatalf("engine=%v", row["engine"])
	}
	if row["fallback"] != true {
		t.Fatal("fallback must be labeled")
	}
	if _, err := Handle(ToolForecastSeries, map[string]any{"values": raw, "horizon": 7, "backend": "statsforecast"}); err == nil {
		t.Fatal("statsforecast backend must fail without sidecar")
	}
}

func TestTSFMFailsWithoutWeights(t *testing.T) {
	t.Setenv("AGENT_FACTORY_TSFM_HTTP_URL", "")
	t.Setenv("AGENT_FACTORY_TSFM_MODEL_DIR", "")
	_, err := Handle(ToolForecastTSFM, map[string]any{"values": []any{1.0, 2.0, 3.0, 4.0}, "horizon": 2})
	if err == nil {
		t.Fatal("expected missing weights error")
	}
}

func TestMinTCoherenceAndNonNeg(t *testing.T) {
	nodes := []HierarchyNode{
		{ID: "total", Forecast: []float64{10, 12}},
		{ID: "a", Parent: "total", Forecast: []float64{7, 3}},
		{ID: "b", Parent: "total", Forecast: []float64{5, 4}},
	}
	got, err := ReconcileMinT(nodes, true)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Coherent || got.MaxAbsGap >= 1e-6 {
		t.Fatalf("incoherent: %#v", got)
	}
	for _, fc := range got.Forecasts {
		for _, v := range fc {
			if v < -1e-12 {
				t.Fatalf("negative reconciled value %v", v)
			}
		}
	}
}

func TestStockoutImputationAndDemandClass(t *testing.T) {
	sales := []float64{4, 5, 0, 0, 6, 5}
	inv := []float64{3, 2, 0, 0, 4, 3}
	imputed, windows, flags := ImputeStockouts(sales, inv)
	if len(windows) != 1 || !flags[2] || imputed[2] == 0 {
		t.Fatalf("impute windows=%v flags=%v imputed=%v", windows, flags, imputed)
	}
	intermittent := []float64{0, 0, 4, 0, 0, 0, 5, 0, 0, 3, 0, 0}
	class := ClassifyDemand(intermittent)
	if class.Class != "intermittent" && class.Class != "lumpy" {
		t.Fatalf("class=%s adi=%v cv2=%v", class.Class, class.ADI, class.CV2)
	}
}

func TestConformalCoverageOnHoldout(t *testing.T) {
	series := seasonalTrend(80, 7)
	history := series[:50]
	point := HoltWinters(history, 20, 7)
	actual := series[50:70]
	calibPred := HoltWinters(series[:40], 10, 7)
	calibActual := series[40:50]
	out, err := CalibrateIntervals("split_conformal", point, calibActual, calibPred, actual, 0.1)
	if err != nil {
		t.Fatal(err)
	}
	if out.Coverage < 0.7 {
		t.Fatalf("coverage %.3f too low", out.Coverage)
	}
}

func TestBacktestZeroLeakage(t *testing.T) {
	series := seasonalTrend(70, 7)
	raw := make([]any, len(series))
	for i, v := range series {
		raw[i] = v
	}
	got, err := Handle(ToolBacktestForecast, map[string]any{"values": raw, "horizon": 7, "period": 7, "origins": 3})
	if err != nil {
		t.Fatal(err)
	}
	if got.(map[string]any)["leakage_events"].(int) != 0 {
		t.Fatalf("leakage %#v", got)
	}
}

func TestGlobalPanelUsesPromo(t *testing.T) {
	var rows []any
	for s := 0; s < 6; s++ {
		id := string(rune('A' + s))
		for t := 0; t < 40; t++ {
			promo := 0.0
			y := 10.0 + float64(s)
			if t%9 == 0 {
				promo = 1
				y += 8
			}
			rows = append(rows, map[string]any{"series_id": id, "t": t, "y": y, "promo": promo, "price": 2.0})
		}
	}
	got, err := Handle(ToolForecastGlobalPanel, map[string]any{"rows": rows, "horizon": 5, "cutoff_time": 39})
	if err != nil {
		t.Fatal(err)
	}
	fc := got.(PanelForecast)
	if fc.Engine != EngineGoFallback || !fc.Fallback {
		t.Fatalf("%#v", fc)
	}
	if len(fc.Drivers) == 0 {
		t.Fatal("missing drivers")
	}
}

func TestInventoryStaysBesideItsPeriod(t *testing.T) {
	// The first row is after the cutoff, so dropping it must drop its stock too.
	values := []any{map[string]any{"ts": "2026-02-01", "value": 50.0}}
	inventory := []any{0.0}
	for day := 1; day <= 9; day++ {
		sold, stock := 10.0, 5.0
		if day == 9 {
			sold, stock = 0, 0
		}
		values = append(values, map[string]any{"ts": fmt.Sprintf("2026-01-%02d", day), "value": sold})
		inventory = append(inventory, stock)
	}
	args := map[string]any{"values": values, "inventory": inventory, "as_of": "2026-01-31"}
	got, cut, err := pitSeries(args)
	if err != nil || len(got) != 9 || got[8] != 10 || len(cut.ImputedStockouts) != 1 {
		t.Fatalf("series %v, stockouts %v, %v", got, cut.ImputedStockouts, err)
	}
	for _, bad := range []any{[]any{1.0, 2.0}, "lots", []any{"many"}} {
		args["inventory"] = bad
		if _, _, err := pitSeries(args); err == nil || !strings.Contains(err.Error(), "inventory") {
			t.Fatalf("inventory %v was ignored: %v", bad, err)
		}
	}
	args["inventory"] = []any{}
	if _, _, err := pitSeries(args); err != nil {
		t.Fatalf("an empty inventory is no inventory: %v", err)
	}
}
