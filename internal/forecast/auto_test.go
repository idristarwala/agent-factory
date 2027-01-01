package forecast

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
)

func weeklyStockHistory() []float64 {
	// Short weekly stock that flattens. Holt-Winters keeps extrapolating the
	// earlier decline; repeating the last value and ARIMA stay close.
	return []float64{42, 41.5, 41, 40.2, 39.8, 39.5, 39.4, 39.3, 39.25, 39.2, 39.18, 39.15}
}

func asAnySeries(values []float64) []any {
	raw := make([]any, len(values))
	for i, v := range values {
		raw[i] = v
	}
	return raw
}

func holdoutMAENamed(history, actual []float64, horizon, period int, model string) float64 {
	pred := clipNonNeg(forecastCandidate(model, history, horizon, period, DetectPeriods(history)))
	return mae(actual, pred)
}

func TestAutoPicksBetterModelThanHoltWintersOnShortWeeklyStock(t *testing.T) {
	series := weeklyStockHistory()
	horizon := 2
	history, actual := series[:len(series)-horizon], series[len(series)-horizon:]
	period := DetectPeriod(history)
	hwMAE := holdoutMAENamed(history, actual, horizon, period, "holt_winters")

	got, err := Handle(ToolForecastSeries, map[string]any{
		"values": asAnySeries(history), "horizon": horizon,
	})
	if err != nil {
		t.Fatal(err)
	}
	row := got.(map[string]any)
	if row["requested_model"] != "auto" {
		t.Fatalf("requested_model=%v", row["requested_model"])
	}
	selected := row["selected"].(string)
	if selected == "holt_winters" {
		t.Fatalf("auto still chose holt_winters: %#v", row)
	}
	if !strings.Contains(row["model"].(string), selected) {
		t.Fatalf("model label %v does not name selected %s", row["model"], selected)
	}
	if strings.TrimSpace(row["selection_reason"].(string)) == "" {
		t.Fatal("auto must report why it chose the model")
	}
	if _, ok := row["scores"].(map[string]float64); !ok {
		t.Fatalf("scores missing: %#v", row["scores"])
	}
	autoMAE := mae(actual, row["point"].([]float64))
	if autoMAE >= hwMAE {
		t.Fatalf("auto MAE %.4f did not beat holt_winters MAE %.4f (selected %s)", autoMAE, hwMAE, selected)
	}
	if row["engine"] != EngineGoFallback || row["fallback"] != true {
		t.Fatalf("auto must stay labeled go-fallback: %#v", row)
	}
	if strings.Contains(fmtModel(row), "statsforecast") {
		t.Fatal("auto must not be reported as statsforecast")
	}
}

func fmtModel(row map[string]any) string {
	return row["engine"].(string) + " " + row["model"].(string)
}

func TestNamedHoltWintersIsUnchanged(t *testing.T) {
	history := weeklyStockHistory()
	got, err := Handle(ToolForecastSeries, map[string]any{
		"values": asAnySeries(history), "horizon": 2, "model": "holt_winters", "period": 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	row := got.(map[string]any)
	if row["model"] != "go-fallback-holt_winters" || row["selected"] != "holt_winters" {
		t.Fatalf("named model changed: %#v", row)
	}
	if row["selection_reason"] != "caller named the model" {
		t.Fatalf("reason=%v", row["selection_reason"])
	}
	want := clipNonNeg(HoltWinters(history, 2, 2))
	gotPoint := row["point"].([]float64)
	if math.Abs(gotPoint[0]-want[0]) > 1e-9 || math.Abs(gotPoint[1]-want[1]) > 1e-9 {
		t.Fatalf("named holt_winters forecast changed: %v vs %v", gotPoint, want)
	}
}

func TestAutoShortSeriesFallsBackToLastValue(t *testing.T) {
	history := []float64{10, 11, 10.5, 10.8, 10.6}
	got, err := Handle(ToolForecastSeries, map[string]any{"values": asAnySeries(history), "horizon": 2})
	if err != nil {
		t.Fatal(err)
	}
	row := got.(map[string]any)
	if row["selected"] != "naive" {
		t.Fatalf("short series selected %v, want naive", row["selected"])
	}
	reason := row["selection_reason"].(string)
	if !strings.Contains(reason, "too short") {
		t.Fatalf("reason=%q", reason)
	}
	for _, v := range row["point"].([]float64) {
		if math.Abs(v-10.6) > 1e-9 {
			t.Fatalf("naive forecast %v", row["point"])
		}
	}
}

func TestAutoCanChooseHoltWintersWhenItWinsTheBacktest(t *testing.T) {
	series := seasonalTrend(56, 7)
	got, err := Handle(ToolForecastSeries, map[string]any{
		"values": asAnySeries(series), "horizon": 7, "period": 7,
	})
	if err != nil {
		t.Fatal(err)
	}
	row := got.(map[string]any)
	selected := row["selected"].(string)
	if selected == "" {
		t.Fatal("missing selected model")
	}
	scores := row["scores"].(map[string]float64)
	if scores[selected] > scores["holt_winters"]+1e-9 && selected != "holt_winters" {
		t.Fatalf("selected %s scored worse than holt_winters: %#v", selected, scores)
	}
}

func TestAutoBacktestHasZeroLeakage(t *testing.T) {
	series := weeklyStockHistory()
	got, err := Handle(ToolBacktestForecast, map[string]any{
		"values": asAnySeries(series), "horizon": 2, "origins": 3, "model": "auto",
	})
	if err != nil {
		t.Fatal(err)
	}
	row := got.(map[string]any)
	if row["leakage_events"].(int) != 0 {
		t.Fatalf("leakage %#v", row)
	}
	if row["model"] != "go-fallback-auto" {
		t.Fatalf("model=%v", row["model"])
	}
	for _, fold := range row["folds"].([]map[string]any) {
		if fold["selected"] == nil || fold["selected"] == "" {
			t.Fatalf("fold missing selected model: %#v", fold)
		}
	}
}

func TestAutoScoresUnclippedForecastsWhenNegativesAreAllowed(t *testing.T) {
	history := []float64{-10, -12, -14, -16, -18, -20, -22, -24, -26, -28, -30, -32}
	got, err := Handle(ToolForecastSeries, map[string]any{
		"values": asAnySeries(history), "horizon": 2, "non_negative": false,
	})
	if err != nil {
		t.Fatal(err)
	}
	row := got.(map[string]any)
	scores := row["scores"].(map[string]float64)
	if len(scores) == 0 {
		t.Fatal("expected backtest scores")
	}
	same := true
	var first float64
	for i, model := range []string{"naive", "seasonal_naive", "theta", "arima", "holt_winters", "mstl"} {
		if i == 0 {
			first = scores[model]
			continue
		}
		if math.Abs(scores[model]-first) > 1e-9 {
			same = false
		}
	}
	if same {
		t.Fatalf("clipped scoring made every model tie: %#v", scores)
	}
	if scores["naive"] > 10 {
		t.Fatalf("naive score %.4f looks like clipped error, not the returned forecast", scores["naive"])
	}
	for _, v := range row["point"].([]float64) {
		if v >= 0 {
			t.Fatalf("non_negative false should keep a negative forecast, got %v", row["point"])
		}
	}
}

func TestAutoDetectsPeriodFromTrainingFoldsOnly(t *testing.T) {
	// A late seasonal swing changes the period inferred from the full history.
	// Selection must not use that held-out stretch when the caller omitted period.
	history := make([]float64, 16)
	for i := range history {
		history[i] = 10
	}
	for i := 12; i < 16; i++ {
		if i%2 == 0 {
			history[i] = 20
		} else {
			history[i] = 4
		}
	}
	if DetectPeriod(history) == DetectPeriod(history[:10]) {
		t.Fatalf("fixture does not change the detected period: full=%d train=%d", DetectPeriod(history), DetectPeriod(history[:10]))
	}
	leaked := ChooseAutoModel(history, nil, 2, DetectPeriod(history), true)
	honest := ChooseAutoModel(history, nil, 2, 0, true)
	if leaked.Scores["holt_winters"] == honest.Scores["holt_winters"] && leaked.Scores["seasonal_naive"] == honest.Scores["seasonal_naive"] {
		t.Fatalf("omitted period still scored with the full-history period: leaked=%#v honest=%#v", leaked.Scores, honest.Scores)
	}
}

func TestSelectForwardsNonNegativeAndPeriod(t *testing.T) {
	history := []float64{-10, -12, -14, -16, -18, -20, -22, -24, -26, -28, -30, -32}
	got, err := Handle(ToolSelectForecastModel, map[string]any{
		"values": asAnySeries(history), "horizon": 2, "non_negative": false, "period": 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	row := got.(map[string]any)
	fc := row["forecast"].(map[string]any)
	point := fc["point"].([]float64)
	for _, v := range point {
		if v >= 0 {
			t.Fatalf("select clipped a negative forecast: %v", point)
		}
	}
	if fc["period"].(int) != 2 {
		t.Fatalf("period=%v", fc["period"])
	}
}

func TestSelectIntermittentCanPreferSBA(t *testing.T) {
	history := []float64{0, 0, 4, 0, 0, 0, 5, 0, 0, 3, 0, 0}
	got, err := Handle(ToolSelectForecastModel, map[string]any{
		"values": asAnySeries(history), "horizon": 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	row := got.(map[string]any)
	scores := row["scores"].(map[string]float64)
	best := row["selected"].(string)
	for model, score := range scores {
		if score < scores[best]-1e-12 {
			t.Fatalf("%s scored %.4f but selected %s at %.4f", model, score, best, scores[best])
		}
	}
}

func TestSelectShortSeriesKeepsLastValueFallback(t *testing.T) {
	history := []any{10.0, 11.0, 12.0, 11.0, 12.0, 13.0, 12.0}
	got, err := Handle(ToolSelectForecastModel, map[string]any{"values": history, "horizon": 2})
	if err != nil {
		t.Fatal(err)
	}
	row := got.(map[string]any)
	if row["selected"] != "naive" {
		t.Fatalf("selected=%v, want naive", row["selected"])
	}
	reason := row["selection_reason"].(string)
	if !strings.Contains(reason, "too short") || !strings.Contains(reason, "last value") {
		t.Fatalf("reason=%q", reason)
	}
	if row["metric"] != "mae" {
		t.Fatalf("metric=%v", row["metric"])
	}
	fc, err := Handle(ToolForecastSeries, map[string]any{"values": history, "horizon": 2})
	if err != nil {
		t.Fatal(err)
	}
	if fc.(map[string]any)["selected"] != "naive" {
		t.Fatalf("forecast_series selected %v", fc.(map[string]any)["selected"])
	}

	longHorizon := []any{10.0, 11.0, 12.0, 13.0, 14.0, 15.0, 16.0, 17.0, 18.0}
	got, err = Handle(ToolSelectForecastModel, map[string]any{"values": longHorizon, "horizon": 4})
	if err != nil {
		t.Fatal(err)
	}
	row = got.(map[string]any)
	if row["selected"] != "naive" {
		t.Fatalf("horizon 4 selected=%v, want naive", row["selected"])
	}
	if !strings.Contains(row["selection_reason"].(string), "last value") {
		t.Fatalf("reason=%q", row["selection_reason"])
	}
	if row["metric"] != "mae" {
		t.Fatalf("horizon 4 metric=%v", row["metric"])
	}
	scores, ok := row["scores"].(map[string]float64)
	if !ok {
		t.Fatalf("horizon 4 scores type %T", row["scores"])
	}
	if len(scores) != 0 {
		t.Fatalf("horizon 4 scores=%v, want empty", scores)
	}
	fc, err = Handle(ToolForecastSeries, map[string]any{"values": longHorizon, "horizon": 4})
	if err != nil {
		t.Fatal(err)
	}
	if fc.(map[string]any)["selected"] != "naive" {
		t.Fatalf("forecast_series horizon 4 selected %v", fc.(map[string]any)["selected"])
	}
}

func stockoutLeakFixture() (values, inventory []any, observed, stock []float64) {
	observed = []float64{10, 10, 10, 10, 10, 10, 10, 10, 10, 0, 100, 100}
	stock = []float64{5, 5, 5, 5, 5, 5, 5, 5, 5, 0, 5, 5}
	return asAnySeries(observed), asAnySeries(stock), observed, stock
}

func TestAutoImputesEachTrainingFoldSeparately(t *testing.T) {
	values, inventory, observed, stock := stockoutLeakFixture()
	full, _, _ := ImputeStockouts(observed, stock)
	if full[9] != 40 {
		t.Fatalf("full-history impute filled %v, want 40", full[9])
	}
	trainOnly, _, _ := ImputeStockouts(observed[:10], stock[:10])
	if trainOnly[9] != 10 {
		t.Fatalf("training-only impute filled %v, want 10", trainOnly[9])
	}

	honest := ChooseAutoModel(observed, stock, 2, 0, true)
	leaked := ChooseAutoModel(full, nil, 2, 0, true)
	if honest.Scores["naive"] == leaked.Scores["naive"] {
		t.Fatalf("fixture does not distinguish leaked imputation: honest=%v leaked=%v", honest.Scores["naive"], leaked.Scores["naive"])
	}

	got, err := Handle(ToolForecastSeries, map[string]any{
		"values": values, "inventory": inventory, "horizon": 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	row := got.(map[string]any)
	scores := row["scores"].(map[string]float64)
	if scores["naive"] != honest.Scores["naive"] {
		t.Fatalf("forecast_series naive score %v, want leak-free %v (leaked %v)", scores["naive"], honest.Scores["naive"], leaked.Scores["naive"])
	}
	if scores["naive"] == leaked.Scores["naive"] {
		t.Fatalf("forecast_series scored the full-history imputed fold: %v", scores)
	}

	sel, err := Handle(ToolSelectForecastModel, map[string]any{
		"values": values, "inventory": inventory, "horizon": 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	selScores := sel.(map[string]any)["scores"].(map[string]float64)
	if selScores["naive"] != honest.Scores["naive"] {
		t.Fatalf("select_forecast_model naive score %v, want leak-free %v", selScores["naive"], honest.Scores["naive"])
	}
}

func TestAutoBacktestUsesInventoryAwareTrainingWindow(t *testing.T) {
	values := []any{10.0, 10.0, 10.0, 10.0, 10.0, 10.0, 0.0, 10.0, 10.0}
	inventory := []any{5.0, 5.0, 5.0, 5.0, 5.0, 5.0, 0.0, 5.0, 5.0}
	raw, err := Handle(ToolBacktestForecast, map[string]any{
		"values": values, "horizon": 2, "origins": 1, "model": "auto",
	})
	if err != nil {
		t.Fatal(err)
	}
	if raw.(map[string]any)["mase"].(float64) != 6 {
		t.Fatalf("raw-sales auto backtest mase=%v, want 6 so the fixture still shows the old leak", raw.(map[string]any)["mase"])
	}

	got, err := Handle(ToolBacktestForecast, map[string]any{
		"values": values, "inventory": inventory, "horizon": 2, "origins": 1, "model": "auto",
	})
	if err != nil {
		t.Fatal(err)
	}
	row := got.(map[string]any)
	if row["mase"].(float64) == 6 {
		t.Fatalf("inventory-aware auto backtest still scored the raw terminal zero: %#v", row)
	}
	fc, err := Handle(ToolForecastSeries, map[string]any{
		"values": values[:7], "inventory": inventory[:7], "horizon": 2, "model": "naive",
	})
	if err != nil {
		t.Fatal(err)
	}
	point := fc.(map[string]any)["point"].([]float64)
	if len(point) != 2 || point[0] != 10 || point[1] != 10 {
		t.Fatalf("training-window naive forecast=%v, want [10 10]", point)
	}
	if row["mase"].(float64) != 0 {
		t.Fatalf("inventory-aware auto backtest mase=%v, want 0 after imputing the terminal stockout", row["mase"])
	}
	folds := row["folds"].([]map[string]any)
	if len(folds) != 1 || folds[0]["selected"] != "naive" {
		t.Fatalf("folds=%#v", folds)
	}
}

func risingWeeklyStock() (values, stock []float64) {
	values = make([]float64, 24)
	stock = make([]float64, 24)
	for i := range values {
		values[i] = 100 + 4*float64(i)
		stock[i] = 50
	}
	return values, stock
}

func TestAutoIgnoresSoldOutHoldoutWeeks(t *testing.T) {
	values, stock := risingWeeklyStock()
	full, err := Handle(ToolForecastSeries, map[string]any{
		"values": asAnySeries(values), "inventory": asAnySeries(stock), "horizon": 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	if full.(map[string]any)["selected"] != "arima" {
		t.Fatalf("full-stock auto selected %v, want arima", full.(map[string]any)["selected"])
	}

	censored := append([]float64{}, values...)
	censoredStock := append([]float64{}, stock...)
	for i := 20; i < 24; i++ {
		censored[i] = 0
		censoredStock[i] = 0
	}
	scoredZeros := ChooseAutoModel(censored, nil, 4, 0, true)
	if scoredZeros.Model == "arima" {
		t.Fatalf("fixture does not change the choice when sold-out weeks are scored as zero: %#v", scoredZeros)
	}

	got, err := Handle(ToolForecastSeries, map[string]any{
		"values": asAnySeries(censored), "inventory": asAnySeries(censoredStock), "horizon": 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	row := got.(map[string]any)
	if row["selected"] != "arima" {
		t.Fatalf("sold-out holdout changed auto to %v, want arima; scores=%v", row["selected"], row["scores"])
	}
	honest := ChooseAutoModel(censored, censoredStock, 4, 0, true)
	if honest.Model != "arima" {
		t.Fatalf("ChooseAutoModel selected %v, want arima", honest.Model)
	}
}

func TestSelectSoldOutNewestWindowMarshals(t *testing.T) {
	values := make([]any, 36)
	stock := make([]any, 36)
	for i := 0; i < 36; i++ {
		stock[i] = 5.0
		if i%4 == 0 {
			values[i] = 2.0
		} else {
			values[i] = 0.0
		}
	}
	for i := 32; i < 36; i++ {
		values[i] = 0.0
		stock[i] = 0.0
	}
	got, err := Handle(ToolSelectForecastModel, map[string]any{
		"values": values, "inventory": stock, "horizon": 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	row := got.(map[string]any)
	scores := row["scores"].(map[string]float64)
	for model, score := range scores {
		if math.IsInf(score, 0) || math.IsNaN(score) {
			t.Fatalf("%s score %v cannot be encoded", model, score)
		}
	}
	if _, err := json.Marshal(got); err != nil {
		t.Fatalf("select result does not marshal: %v", err)
	}
	for _, model := range []string{"croston", "sba", "tsb", "seasonal_naive"} {
		if _, ok := scores[model]; !ok {
			t.Fatalf("%s missing from scores %#v", model, scores)
		}
	}
}

func TestSelectShortIntermittentDoesNotForecastZeros(t *testing.T) {
	values := make([]any, 15)
	for i := 0; i < 15; i++ {
		if i%4 == 0 {
			values[i] = 4.0
		} else {
			values[i] = 0.0
		}
	}
	got, err := Handle(ToolSelectForecastModel, map[string]any{"values": values, "horizon": 4})
	if err != nil {
		t.Fatal(err)
	}
	row := got.(map[string]any)
	if row["selected"] == "naive" {
		t.Fatalf("short intermittent series selected naive: %#v", row)
	}
	fc := row["forecast"].(map[string]any)
	point := fc["point"].([]float64)
	allZero := true
	for _, v := range point {
		if v != 0 {
			allZero = false
			break
		}
	}
	if allZero {
		t.Fatalf("short intermittent forecast is all zeros: selected=%v point=%v", row["selected"], point)
	}
}

func TestSelectForecastModelReportsReason(t *testing.T) {
	history := weeklyStockHistory()
	got, err := Handle(ToolSelectForecastModel, map[string]any{
		"values": asAnySeries(history), "horizon": 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	row := got.(map[string]any)
	if row["selected"] == "holt_winters" {
		t.Fatalf("select still chose holt_winters: %#v", row)
	}
	if strings.TrimSpace(row["selection_reason"].(string)) == "" {
		t.Fatal("select must report why")
	}
	if row["metric"] != "mae" {
		t.Fatalf("metric=%v", row["metric"])
	}
	scores := row["scores"].(map[string]float64)
	if _, ok := scores[row["selected"].(string)]; !ok {
		t.Fatalf("selected %v missing from scores %#v", row["selected"], scores)
	}
}
