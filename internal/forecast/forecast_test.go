package forecast

import (
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/changepoint"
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

func TestEightFlowsAcceptNineStockLevels(t *testing.T) {
	flows := []any{12.0, 9.0, 11.0, 8.0, 10.0, 7.0, 9.0, 6.0}
	levels := []any{40.0, 28.0, 19.0, 30.0, 22.0, 12.0, 25.0, 16.0, 10.0}
	for _, tool := range []string{
		ToolForecastSeries, ToolBacktestForecast, ToolSelectForecastModel, ToolClassifyDemand,
		ToolForecastIntermittent, ToolDetectRegimes, ToolResidualCritic,
	} {
		if _, err := Handle(tool, map[string]any{
			"values": flows, "inventory": levels, "horizon": 2.0, "model": "arima",
		}); err != nil {
			t.Fatalf("%s rejected 8 flows with 9 levels: %v", tool, err)
		}
	}

	// Period i uses the level at its start. The last of the nine levels is the
	// close after the last flow, so a stockout is kept beside the matching week.
	sold := []any{10.0, 0.0, 10.0, 10.0, 10.0, 10.0, 10.0, 10.0}
	boundary := []any{5.0, 0.0, 0.0, 5.0, 5.0, 5.0, 5.0, 5.0, 5.0}
	got, cut, err := pitSeries(map[string]any{"values": sold, "inventory": boundary})
	if err != nil || len(got) != 8 || got[1] == 0 || len(cut.ImputedStockouts) != 1 || cut.ImputedStockouts[0].Start != 1 {
		t.Fatalf("aligned stockouts series=%v windows=%v err=%v", got, cut.ImputedStockouts, err)
	}

	// Start-of-period alignment: the first week opened empty, so that week is
	// the stockout. Dropping the opening level instead would miss it.
	openedEmpty := []any{0.0, 10.0, 10.0}
	openedLevels := []any{0.0, 5.0, 5.0, 5.0}
	got, cut, err = pitSeries(map[string]any{"values": openedEmpty, "inventory": openedLevels})
	if err != nil || len(cut.ImputedStockouts) != 1 || cut.ImputedStockouts[0].Start != 0 || got[0] == 0 {
		t.Fatalf("opening stockout series=%v windows=%v err=%v", got, cut.ImputedStockouts, err)
	}

	imputed, err := Handle(ToolImputeStockouts, map[string]any{"sales": sold, "inventory": boundary})
	if err != nil {
		t.Fatal(err)
	}
	row := imputed.(map[string]any)
	if row["n_windows"] != 1 {
		t.Fatalf("impute_stockouts missed the aligned stockout: %#v", row)
	}

	// Forecasting the nine Friday levels uses those levels as values and omits
	// inventory. Pairing them with eight flows is refused: the same lengths
	// also describe nine sales with a missing stock snapshot.
	if _, err := Handle(ToolForecastSeries, map[string]any{
		"values": levels, "horizon": 2.0, "model": "arima",
	}); err != nil {
		t.Fatalf("forecasting nine levels without inventory failed: %v", err)
	}
}

func TestBoundaryStockKeepsCutoffAlignment(t *testing.T) {
	values := []any{}
	inventory := []any{8.0}
	for day := 1; day <= 8; day++ {
		sold, close := 10.0, 6.0
		if day == 2 {
			close = 0.0
		}
		if day == 3 {
			sold, close = 0.0, 0.0
		}
		values = append(values, map[string]any{"ts": fmt.Sprintf("2026-01-%02d", day), "value": sold})
		inventory = append(inventory, close)
	}
	got, cut, err := pitSeries(map[string]any{"values": values, "inventory": inventory, "as_of": "2026-01-06"})
	if err != nil || len(got) != 6 || got[2] == 0 || len(cut.ImputedStockouts) != 1 || cut.ImputedStockouts[0].Start != 2 {
		t.Fatalf("cutoff series=%v windows=%v err=%v", got, cut.ImputedStockouts, err)
	}
}

func TestMismatchedStockShapeNamesExpectedLengths(t *testing.T) {
	flows := []any{12.0, 9.0, 11.0, 8.0, 10.0, 7.0, 9.0, 6.0}
	for _, bad := range [][]any{{1.0, 2.0, 3.0}, {1.0, 2.0, 3.0, 4.0, 5.0, 6.0, 7.0, 8.0, 9.0, 10.0}} {
		_, err := Handle(ToolForecastSeries, map[string]any{"values": flows, "inventory": bad, "horizon": 2.0, "model": "arima"})
		if err == nil || !strings.Contains(err.Error(), "inventory has") || !strings.Contains(err.Error(), "one more stock level than flows") {
			t.Fatalf("mismatch %v: %v", bad, err)
		}
		_, err = Handle(ToolImputeStockouts, map[string]any{"sales": flows, "inventory": bad})
		if err == nil || !strings.Contains(err.Error(), "one more stock level than flows") {
			t.Fatalf("impute mismatch %v: %v", bad, err)
		}
	}
	// Nine sales with eight stock readings is a missing snapshot, not a
	// levels-plus-flows pair. Both forecast_series and impute_stockouts refuse it
	// so a censored zero is not fitted as real demand.
	missingSnapshot := map[string]any{
		"values":    []any{10.0, 0.0, 10.0, 10.0, 10.0, 10.0, 10.0, 10.0, 10.0},
		"sales":     []any{10.0, 0.0, 10.0, 10.0, 10.0, 10.0, 10.0, 10.0, 10.0},
		"inventory": []any{5.0, 0.0, 5.0, 5.0, 5.0, 5.0, 5.0, 5.0},
		"horizon":   2.0, "model": "arima",
	}
	_, err := Handle(ToolForecastSeries, missingSnapshot)
	if err == nil || !strings.Contains(err.Error(), "inventory has 8 values and the series has 9") || !strings.Contains(err.Error(), "omit inventory") {
		t.Fatalf("forecast_series accepted 9 sales with 8 stock readings: %v", err)
	}
	_, err = Handle(ToolBacktestForecast, missingSnapshot)
	if err == nil || !strings.Contains(err.Error(), "inventory has 8 values and the series has 9") {
		t.Fatalf("backtest_forecast accepted 9 sales with 8 stock readings: %v", err)
	}
	_, err = Handle(ToolImputeStockouts, missingSnapshot)
	if err == nil || !strings.Contains(err.Error(), "inventory has") {
		t.Fatalf("impute accepted 9 sales with 8 inventory values: %v", err)
	}
}

func TestBacktestImputesStockoutsWithoutHoldoutLeakage(t *testing.T) {
	values := make([]any, 0, 16)
	inventory := make([]any, 0, 16)
	for i := 0; i < 11; i++ {
		values = append(values, 10.0)
		inventory = append(inventory, 5.0)
	}
	values = append(values, 0.0)
	inventory = append(inventory, 0.0)
	for i := 0; i < 4; i++ {
		values = append(values, 100.0)
		inventory = append(inventory, 5.0)
	}
	raw, _, err := ParseSeries(values)
	if err != nil {
		t.Fatal(err)
	}
	stock, _, err := ParseSeries(inventory)
	if err != nil {
		t.Fatal(err)
	}
	train, _, _ := ImputeStockouts(append([]float64{}, raw[:12]...), stock[:12])
	if train[11] != 10 {
		t.Fatalf("training fill used holdout demand: %v", train[11])
	}
	leaked, _, _ := ImputeStockouts(raw, stock)
	if leaked[11] == train[11] {
		t.Fatalf("fixture does not distinguish a holdout leak: train=%v full=%v", train[11], leaked[11])
	}
	got, err := Handle(ToolBacktestForecast, map[string]any{
		"values": values, "inventory": inventory, "horizon": 4.0, "origins": 1.0, "min_train": 8.0, "model": "arima",
	})
	if err != nil {
		t.Fatal(err)
	}
	row := got.(map[string]any)
	if row["leakage_events"] != 0 {
		t.Fatalf("backtest reported leakage: %#v", row)
	}

	// Score the fold from the training slice imputed on its own. Skipping
	// imputation, or filling the stockout from the holdout, changes MASE and WQL.
	wantMASE, wantWQL := backtestFoldScore(t, raw, train, 12, 4, "arima")
	skipMASE, skipWQL := backtestFoldScore(t, raw, append([]float64{}, raw[:12]...), 12, 4, "arima")
	leakMASE, leakWQL := backtestFoldScore(t, raw, append([]float64{}, leaked[:12]...), 12, 4, "arima")
	if skipMASE == wantMASE && skipWQL == wantWQL {
		t.Fatalf("fixture does not distinguish skipped imputation: mase=%v wql=%v", wantMASE, wantWQL)
	}
	if leakMASE == wantMASE && leakWQL == wantWQL {
		t.Fatalf("fixture does not distinguish a holdout leak: mase=%v wql=%v", wantMASE, wantWQL)
	}
	if row["mase"] != wantMASE || row["wql"] != wantWQL {
		t.Fatalf("backtest score mase=%v wql=%v, want fold-local mase=%v wql=%v (skipped %v/%v, leaked %v/%v)",
			row["mase"], row["wql"], wantMASE, wantWQL, skipMASE, skipWQL, leakMASE, leakWQL)
	}
}

func backtestFoldScore(t *testing.T, series, train []float64, end, horizon int, model string) (float64, float64) {
	t.Helper()
	period := DetectPeriod(series)
	point := clipNonNeg(forecastModel(model, train, horizon, period, DetectPeriods(train)))
	actual := series[end : end+horizon]
	qs := residualQuantiles(train, point, []float64{0.1, 0.5, 0.9})
	qmap := map[float64][]float64{0.1: qs["0.10"], 0.5: qs["0.50"], 0.9: qs["0.90"]}
	return round6(MASE(actual, point, train, period)), round6(WQL(actual, qmap))
}

func TestOnlineRegimeShiftsAreReported(t *testing.T) {
	values := make([]any, 80)
	for i := range values {
		values[i] = 1000 + float64(i*37%11)*5
		if i >= 40 {
			values[i] = values[i].(float64) + 400
		}
	}
	out, err := Handle(ToolDetectRegimes, map[string]any{"values": values, "method": "bocpd"})
	if err != nil {
		t.Fatal(err)
	}
	regimes := out.(map[string]any)["regimes"].([]changepoint.Regime)
	if len(regimes) != 1 || regimes[0].Index < 38 || regimes[0].Index > 42 {
		t.Fatalf("regimes %+v, want one near 40", regimes)
	}
}

func TestNumbersThatAreNotFiniteAreRefused(t *testing.T) {
	for _, bad := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		floats, mixed := make([]float64, 80), make([]any, 80)
		for i := range floats {
			floats[i] = 1000 + float64(i/40)*400
			mixed[i] = floats[i]
		}
		floats[10], mixed[10] = bad, bad
		for _, values := range []any{floats, mixed} {
			for _, method := range []string{"bocpd", "pelt"} {
				if out, err := Handle(ToolDetectRegimes, map[string]any{"values": values, "method": method}); err == nil {
					t.Fatalf("%v in %T with %s gave %v", bad, values, method, out)
				}
			}
		}
	}
}
