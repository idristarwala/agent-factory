package forecast

import (
	"fmt"
	"math"
	"os"
	"strings"

	"github.com/idristarwala/agent-factory/internal/changepoint"
)

// Tool names advertised to agents.
const (
	ToolForecastSeries       = "forecast_series"
	ToolBacktestForecast     = "backtest_forecast"
	ToolSelectForecastModel  = "select_forecast_model"
	ToolForecastTSFM         = "forecast_tsfm"
	ToolClassifyDemand       = "classify_demand_pattern"
	ToolForecastIntermittent = "forecast_intermittent"
	ToolImputeStockouts      = "impute_stockouts"
	ToolReconcileHierarchy   = "reconcile_hierarchy"
	ToolCalibrateIntervals   = "calibrate_intervals"
	ToolForecastGlobalPanel  = "forecast_global_panel"
	ToolDetectRegimes        = "detect_regime_shifts"
	ToolResidualCritic       = "residual_regime_critic"
)

// Handle runs one forecasting tool on the labeled Go fallback unless a stricter
// backend is requested. Real library backends are served by the Python sidecar.
func Handle(name string, args map[string]any) (any, error) {
	if args == nil {
		args = map[string]any{}
	}
	backend := strings.TrimSpace(fmt.Sprint(args["backend"]))
	if backend == "<nil>" {
		backend = ""
	}
	if backend == "" {
		backend = strings.TrimSpace(os.Getenv("AGENT_FACTORY_FORECAST_BACKEND"))
	}
	if backend == "" {
		backend = "auto"
	}
	switch backend {
	case "statsforecast", "lightgbm", "chronos", "chronos-bolt", "chronos-2", "timesfm":
		return nil, fmt.Errorf("%s backend requires the Python forecasting sidecar; Go core refuses to silently substitute %s", backend, EngineGoFallback)
	}

	switch name {
	case ToolForecastSeries:
		return toolForecastSeries(args)
	case ToolBacktestForecast:
		return toolBacktest(args)
	case ToolSelectForecastModel:
		return toolSelect(args)
	case ToolForecastTSFM:
		return toolTSFM(args)
	case ToolClassifyDemand:
		return toolClassify(args)
	case ToolForecastIntermittent:
		return toolIntermittent(args)
	case ToolImputeStockouts:
		return toolImpute(args)
	case ToolReconcileHierarchy:
		return toolReconcile(args)
	case ToolCalibrateIntervals:
		return toolCalibrate(args)
	case ToolForecastGlobalPanel:
		return toolPanel(args)
	case ToolDetectRegimes:
		return toolRegimes(args)
	case ToolResidualCritic:
		return toolCritic(args)
	default:
		return nil, fmt.Errorf("unknown forecast tool %s", name)
	}
}

// ToolNames returns every forecasting tool.
func ToolNames() []string {
	return []string{
		ToolForecastSeries, ToolBacktestForecast, ToolSelectForecastModel, ToolForecastTSFM,
		ToolClassifyDemand, ToolForecastIntermittent, ToolImputeStockouts, ToolReconcileHierarchy,
		ToolCalibrateIntervals, ToolForecastGlobalPanel, ToolDetectRegimes, ToolResidualCritic,
	}
}

func pitSeries(args map[string]any) ([]float64, CutoffResult, error) {
	values, stamps, err := ParseSeries(args["values"])
	if err != nil {
		if args["history"] != nil {
			values, stamps, err = ParseSeries(args["history"])
		}
		if err != nil {
			return nil, CutoffResult{}, err
		}
	}
	asOf := strings.TrimSpace(fmt.Sprint(args["as_of"]))
	if asOf == "<nil>" {
		asOf = ""
	}
	cutoff := intArg(args["cutoff_index"], 0)
	refuse := boolArg(args["refuse_future"], false)
	cut, err := ApplyCutoff(values, stamps, asOf, cutoff, refuse)
	if err != nil {
		return nil, cut, err
	}
	if given, isList := args["inventory"].([]any); args["inventory"] != nil && (!isList || len(given) > 0) {
		inventory, _, err := ParseSeries(args["inventory"])
		if err != nil {
			return nil, cut, fmt.Errorf("inventory cannot be read: %w", err)
		}
		stockLevels, err := periodStock(values, inventory)
		if err != nil {
			return nil, cut, err
		}
		// Align on the full series first so a boundary reading stays with its
		// period, then apply the same cutoff that dropped future flows.
		stock, err := ApplyCutoff(stockLevels, stamps, asOf, cutoff, false)
		if err != nil {
			return nil, cut, err
		}
		if len(stock.Values) != len(cut.Values) {
			return nil, cut, fmt.Errorf("inventory cutoff left %d periods and the series has %d", len(stock.Values), len(cut.Values))
		}
		// Weeks with nothing to sell say nothing about demand.
		filled, windows, _ := ImputeStockouts(cut.Values, stock.Values)
		cut.Values, cut.ImputedStockouts = filled, windows
	}
	if len(cut.Values) == 0 {
		return nil, cut, fmt.Errorf("no observations remain at or before the cutoff")
	}
	return cut.Values, cut, nil
}

func toolForecastSeries(args map[string]any) (any, error) {
	history, cut, err := pitSeries(args)
	if err != nil {
		return nil, err
	}
	horizon := intArg(args["horizon"], 8)
	if horizon <= 0 {
		horizon = 8
	}
	if horizon > 512 {
		return nil, fmt.Errorf("horizon refuses more than 512 steps")
	}
	model := strings.TrimSpace(fmt.Sprint(args["model"]))
	if model == "" || model == "<nil>" || model == "auto" {
		model = "holt_winters"
	}
	period := intArg(args["period"], 0)
	if period <= 0 {
		period = DetectPeriod(history)
	}
	periods := DetectPeriods(history)
	point := forecastModel(model, history, horizon, period, periods)
	qs := parseQuantiles(args["quantiles"])
	fc := Forecast{
		Engine: EngineGoFallback, Model: "go-fallback-" + model, Horizon: horizon,
		Point: clipNonNegIfRequested(point, args), Quantiles: residualQuantiles(history, point, qs),
		Period: period, Periods: periods, Fallback: true,
		FallbackNote: "pure-Go fallback; not statsforecast AutoETS/AutoARIMA/Theta/MSTL",
	}
	return map[string]any{
		"forecast": fc, "cutoff": cut, "engine": fc.Engine, "model": fc.Model,
		"point": fc.Point, "quantiles": fc.Quantiles, "period": period, "periods": periods,
		"fallback": true, "leakage_events": cut.LeakageEvents,
	}, nil
}

func forecastModel(model string, history []float64, horizon, period int, periods []int) []float64 {
	switch model {
	case "seasonal_naive":
		return SeasonalNaive(history, horizon, period)
	case "theta":
		return Theta(history, horizon)
	case "arima", "autoarima":
		return AutoARIMALite(history, horizon)
	case "mstl":
		return MSTL(history, horizon, periods)
	case "holt", "ets", "holt_winters", "autoets":
		return HoltWinters(history, horizon, period)
	default:
		return HoltWinters(history, horizon, period)
	}
}

func clipNonNegIfRequested(point []float64, args map[string]any) []float64 {
	if boolArg(args["non_negative"], true) {
		return clipNonNeg(point)
	}
	return point
}

func toolBacktest(args map[string]any) (any, error) {
	values, stamps, err := ParseSeries(firstArg(args, "values", "history"))
	if err != nil {
		return nil, err
	}
	stock, err := alignedStock(values, args["inventory"])
	if err != nil {
		return nil, err
	}
	horizon := intArg(args["horizon"], 8)
	period := intArg(args["period"], 0)
	if period <= 0 {
		period = DetectPeriod(values)
	}
	origins := intArg(args["origins"], 3)
	if origins < 1 {
		origins = 1
	}
	model := strings.TrimSpace(fmt.Sprint(args["model"]))
	if model == "" || model == "<nil>" {
		model = "holt_winters"
	}
	minTrain := intArg(args["min_train"], max(period*2, 12))
	if minTrain >= len(values) {
		minTrain = max(4, len(values)/2)
	}
	step := intArg(args["step"], horizon)
	if step < 1 {
		step = 1
	}
	var folds []map[string]any
	maseSum, wqlSum := 0.0, 0.0
	leak := 0
	used := 0
	censoredHoldout := 0
	for o := 0; o < origins; o++ {
		end := len(values) - horizon - o*step
		if end < minTrain {
			break
		}
		// Impute only this fold's training window so a stockout at the origin
		// cannot borrow the held-back actuals.
		train := append([]float64{}, values[:end]...)
		if stock != nil {
			train, _, _ = ImputeStockouts(train, stock[:end])
		}
		actual := values[end : end+horizon]
		pointAll := clipNonNeg(forecastModel(model, train, horizon, period, DetectPeriods(train)))
		// Guard: training never sees actual.
		if end+horizon > len(values) {
			leak++
			break
		}
		_ = stamps
		scoredActual, scoredPoint, skipped := observedHoldout(actual, pointAll, values, stock, end)
		censoredHoldout += skipped
		if len(scoredActual) == 0 {
			continue
		}
		qs := residualQuantiles(train, pointAll, []float64{0.1, 0.5, 0.9})
		qmap := observedQuantiles(qs, actual, values, stock, end)
		mase := MASE(scoredActual, scoredPoint, train, period)
		wql := WQL(scoredActual, qmap)
		maseSum += mase
		wqlSum += wql
		used++
		folds = append(folds, map[string]any{
			"origin": end, "mase": round6(mase), "wql": round6(wql),
			"train_n": len(train), "horizon": horizon, "censored_holdout": skipped,
		})
	}
	if used == 0 {
		return nil, fmt.Errorf("rolling-origin backtest has no valid folds")
	}
	return map[string]any{
		"engine": EngineGoFallback, "model": "go-fallback-" + model, "fallback": true,
		"folds": folds, "mase": round6(maseSum / float64(used)), "wql": round6(wqlSum / float64(used)),
		"origins": used, "leakage_events": leak, "period": period, "censored_holdout": censoredHoldout,
	}, nil
}

// observedHoldout drops censored holdout periods from the score. Those weeks
// have no observed demand, so they are reported rather than filled.
func observedHoldout(actual, point, sales, stock []float64, start int) (scoredActual, scoredPoint []float64, skipped int) {
	for i := range actual {
		if stock != nil && sales[start+i] == 0 && stock[start+i] <= 0 {
			skipped++
			continue
		}
		scoredActual = append(scoredActual, actual[i])
		scoredPoint = append(scoredPoint, point[i])
	}
	return scoredActual, scoredPoint, skipped
}

func observedQuantiles(qs map[string][]float64, actual, sales, stock []float64, start int) map[float64][]float64 {
	out := map[float64][]float64{0.1: {}, 0.5: {}, 0.9: {}}
	keys := map[float64]string{0.1: "0.10", 0.5: "0.50", 0.9: "0.90"}
	for i := range actual {
		if stock != nil && sales[start+i] == 0 && stock[start+i] <= 0 {
			continue
		}
		for q, key := range keys {
			out[q] = append(out[q], qs[key][i])
		}
	}
	return out
}

func toolSelect(args map[string]any) (any, error) {
	history, cut, err := pitSeries(args)
	if err != nil {
		return nil, err
	}
	horizon := intArg(args["horizon"], 8)
	models := []string{"seasonal_naive", "holt_winters", "theta", "arima", "mstl"}
	class := ClassifyDemand(history)
	if class.Class == "intermittent" || class.Class == "lumpy" {
		models = []string{"croston", "sba", "tsb", "seasonal_naive"}
	}
	best := ""
	bestMASE := math.Inf(1)
	scores := map[string]float64{}
	weights := map[string]float64{}
	for _, model := range models {
		var mase float64
		if model == "croston" || model == "sba" || model == "tsb" {
			mase = intermittentBacktestMASE(history, horizon, model)
		} else {
			raw, err := toolBacktest(map[string]any{"values": history, "horizon": horizon, "model": model, "origins": 3})
			if err != nil {
				continue
			}
			mase = raw.(map[string]any)["mase"].(float64)
		}
		scores[model] = mase
		if mase < bestMASE {
			bestMASE = mase
			best = model
		}
	}
	invSum := 0.0
	for _, mase := range scores {
		invSum += 1 / (mase + 1e-6)
	}
	for model, mase := range scores {
		weights[model] = (1 / (mase + 1e-6)) / invSum
	}
	fc, err := toolForecastSeries(map[string]any{"values": history, "horizon": horizon, "model": best})
	if err != nil && (best == "croston" || best == "sba" || best == "tsb") {
		fc, err = toolIntermittent(map[string]any{"values": history, "horizon": horizon, "model": best})
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"engine": EngineGoFallback, "fallback": true, "selected": best, "scores": scores,
		"weights": weights, "demand_class": class, "forecast": fc, "cutoff": cut,
		"leakage_events": cut.LeakageEvents,
	}, nil
}

func intermittentBacktestMASE(history []float64, horizon int, model string) float64 {
	if len(history) <= horizon+4 {
		return 1
	}
	train := history[:len(history)-horizon]
	actual := history[len(history)-horizon:]
	var point []float64
	switch model {
	case "sba":
		point = Croston(train, horizon, 0.1, true)
	case "tsb":
		point = TSB(train, horizon, 0.1, 0.05)
	default:
		point = Croston(train, horizon, 0.1, false)
	}
	return MASE(actual, point, train, 1)
}

func toolTSFM(args map[string]any) (any, error) {
	history, cut, err := pitSeries(args)
	if err != nil {
		return nil, err
	}
	req := TSFMRequest{History: history, Horizon: intArg(args["horizon"], 8), Model: strings.TrimSpace(fmt.Sprint(args["model"]))}
	if req.Model == "<nil>" {
		req.Model = ""
	}
	fc, err := ForecastTSFM(req)
	if err != nil {
		return nil, err
	}
	return map[string]any{"forecast": fc, "cutoff": cut, "engine": fc.Engine, "latency_recorded": true, "leakage_events": cut.LeakageEvents}, nil
}

func toolClassify(args map[string]any) (any, error) {
	history, cut, err := pitSeries(args)
	if err != nil {
		return nil, err
	}
	class := ClassifyDemand(history)
	route := "holt_winters"
	if class.Class == "intermittent" || class.Class == "lumpy" {
		route = "tsb"
	}
	return map[string]any{"engine": EngineGoFallback, "fallback": true, "pattern": class, "route": route, "cutoff": cut, "leakage_events": cut.LeakageEvents}, nil
}

func toolIntermittent(args map[string]any) (any, error) {
	history, cut, err := pitSeries(args)
	if err != nil {
		return nil, err
	}
	horizon := intArg(args["horizon"], 8)
	model := strings.TrimSpace(fmt.Sprint(args["model"]))
	if model == "" || model == "<nil>" || model == "auto" {
		class := ClassifyDemand(history)
		if class.Class == "lumpy" {
			model = "tsb"
		} else {
			model = "sba"
		}
	}
	var point []float64
	switch model {
	case "croston":
		point = Croston(history, horizon, 0.1, false)
	case "tsb":
		point = TSB(history, horizon, 0.1, 0.05)
	default:
		model = "sba"
		point = Croston(history, horizon, 0.1, true)
	}
	return map[string]any{
		"engine": EngineGoFallback, "model": "go-fallback-" + model, "fallback": true,
		"point": point, "cutoff": cut, "leakage_events": cut.LeakageEvents,
	}, nil
}

func toolImpute(args map[string]any) (any, error) {
	sales, _, err := ParseSeries(firstArg(args, "sales", "values"))
	if err != nil {
		return nil, err
	}
	inv, _, err := ParseSeries(args["inventory"])
	if err != nil {
		return nil, fmt.Errorf("inventory is required for stockout imputation")
	}
	stock, err := stockForSales(sales, inv)
	if err != nil {
		return nil, err
	}
	imputed, windows, flags := ImputeStockouts(sales, stock)
	return map[string]any{
		"engine": EngineGoFallback, "fallback": true, "imputed": imputed,
		"windows": windows, "censored": flags, "n_windows": len(windows),
	}, nil
}

func toolReconcile(args map[string]any) (any, error) {
	raw, ok := args["nodes"].([]any)
	if !ok {
		return nil, fmt.Errorf("nodes are required")
	}
	nodes := make([]HierarchyNode, 0, len(raw))
	for _, item := range raw {
		row, _ := item.(map[string]any)
		fc, _, err := ParseSeries(row["forecast"])
		if err != nil {
			return nil, err
		}
		nodes = append(nodes, HierarchyNode{
			ID: strings.TrimSpace(fmt.Sprint(row["id"])), Parent: strings.TrimSpace(fmt.Sprint(row["parent"])), Forecast: fc,
		})
		if nodes[len(nodes)-1].Parent == "<nil>" {
			nodes[len(nodes)-1].Parent = ""
		}
	}
	res, err := ReconcileMinT(nodes, boolArg(args["non_negative"], true))
	if err != nil {
		return nil, err
	}
	return res, nil
}

func toolCalibrate(args map[string]any) (any, error) {
	point, _, err := ParseSeries(args["point"])
	if err != nil {
		history, _, herr := pitSeries(args)
		if herr != nil {
			return nil, err
		}
		raw, ferr := toolForecastSeries(map[string]any{"values": history, "horizon": intArg(args["horizon"], 8)})
		if ferr != nil {
			return nil, ferr
		}
		point = raw.(map[string]any)["point"].([]float64)
	}
	calibActual, _, _ := ParseSeries(args["calib_actual"])
	calibPred, _, _ := ParseSeries(args["calib_pred"])
	holdout, _, _ := ParseSeries(args["holdout"])
	method := strings.TrimSpace(fmt.Sprint(args["method"]))
	if method == "<nil>" {
		method = "split_conformal"
	}
	alpha := floatArg(args["alpha"], 0.1)
	out, err := CalibrateIntervals(method, point, calibActual, calibPred, holdout, alpha)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func toolPanel(args map[string]any) (any, error) {
	backend := strings.TrimSpace(fmt.Sprint(args["backend"]))
	if backend == "lightgbm" {
		return nil, fmt.Errorf("lightgbm backend requires the Python forecasting sidecar; Go core refuses to silently substitute %s", EngineGoFallback)
	}
	rows, err := parsePanel(args["rows"])
	if err != nil {
		return nil, err
	}
	horizon := intArg(args["horizon"], 8)
	cutoff := intArg(args["cutoff_time"], 0)
	fc, err := FitGlobalPanel(rows, horizon, cutoff)
	if err != nil {
		return nil, err
	}
	return fc, nil
}

func parsePanel(raw any) ([]PanelRow, error) {
	list, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("rows must be an array")
	}
	out := make([]PanelRow, 0, len(list))
	for _, item := range list {
		row, _ := item.(map[string]any)
		y, err := toFloat(firstPresent(row, "y", "value", "sales"))
		if err != nil {
			return nil, err
		}
		price, _ := toFloat(row["price"])
		promo, _ := toFloat(row["promo"])
		holiday, _ := toFloat(row["holiday"])
		out = append(out, PanelRow{
			SeriesID: strings.TrimSpace(fmt.Sprint(firstPresent(row, "series_id", "sku", "id"))),
			Time:     intArg(firstPresent(row, "t", "time", "day"), len(out)),
			Y:        y, Price: price, Promo: promo, Holiday: holiday,
		})
	}
	return out, nil
}

func toolRegimes(args map[string]any) (any, error) {
	history, cut, err := pitSeries(args)
	if err != nil {
		return nil, err
	}
	period := intArg(args["period"], DetectPeriod(history))
	method := strings.TrimSpace(fmt.Sprint(args["method"]))
	if method == "bocpd" {
		res := changepoint.BOCPD(history, changepoint.BOCPDOptions{})
		regs := make([]changepoint.Regime, 0, len(res.ChangePoints))
		for _, idx := range res.ChangePoints {
			regs = append(regs, changepoint.ClassifyChange(history, idx, period))
		}
		return map[string]any{"engine": EngineGoFallback, "method": "bocpd", "fallback": true, "regimes": regs, "bocpd": res, "cutoff": cut, "leakage_events": cut.LeakageEvents}, nil
	}
	regs := changepoint.DetectRegimes(history, period, intArg(args["max_changes"], 8))
	pelt := changepoint.PELT(history, changepoint.Options{MinSize: max(4, period)})
	return map[string]any{"engine": EngineGoFallback, "method": "pelt", "fallback": true, "regimes": regs, "pelt": pelt, "cutoff": cut, "leakage_events": cut.LeakageEvents}, nil
}

func toolCritic(args map[string]any) (any, error) {
	history, cut, err := pitSeries(args)
	if err != nil {
		return nil, err
	}
	idx := intArg(args["index"], -1)
	if idx < 0 {
		regs := changepoint.DetectRegimes(history, DetectPeriod(history), 1)
		if len(regs) == 0 {
			return map[string]any{"confirmed": false, "reason": "no change point", "engine": EngineGoFallback, "cutoff": cut}, nil
		}
		idx = regs[0].Index
	}
	if idx < 8 || idx > len(history)-8 {
		return map[string]any{"confirmed": false, "reason": "change too close to series edge", "index": idx, "engine": EngineGoFallback}, nil
	}
	left, right := history[:idx], history[idx:]
	period := DetectPeriod(history)
	h := min(8, min(len(left)/3, len(right)/3))
	if h < 2 {
		h = 2
	}
	leftMASE := holdoutMASE(left, h, period)
	rightMASE := holdoutMASE(right, h, period)
	// Confirm when post-change residual error is materially worse under the pre-change model
	// or when a freshly fit post-change model improves.
	preOnPost := forecastModel("holt_winters", left, min(h, len(right)), period, DetectPeriods(left))
	postActual := right[:min(h, len(right))]
	preFitPost := MASE(postActual, preOnPost[:len(postActual)], left, period)
	confirmed := preFitPost > leftMASE*1.15 || math.Abs(rightMASE-leftMASE) > 0.15
	return map[string]any{
		"engine": EngineGoFallback, "fallback": true, "index": idx, "confirmed": confirmed,
		"left_mase": round6(leftMASE), "right_mase": round6(rightMASE), "pre_model_on_post_mase": round6(preFitPost),
		"cutoff": cut, "leakage_events": cut.LeakageEvents,
	}, nil
}

func holdoutMASE(series []float64, horizon, period int) float64 {
	if len(series) <= horizon+4 {
		return 1
	}
	train := series[:len(series)-horizon]
	actual := series[len(series)-horizon:]
	point := HoltWinters(train, horizon, period)
	return MASE(actual, point, train, period)
}

// alignedStock maps inventory onto the series periods. A missing or empty
// inventory means the series is scored as observed.
func alignedStock(values []float64, raw any) ([]float64, error) {
	if raw == nil {
		return nil, nil
	}
	if given, isList := raw.([]any); isList && len(given) == 0 {
		return nil, nil
	}
	inventory, _, err := ParseSeries(raw)
	if err != nil {
		return nil, fmt.Errorf("inventory cannot be read: %w", err)
	}
	return periodStock(values, inventory)
}

// periodStock maps stock readings onto the series periods.
// Same length: one reading per period.
// One extra reading: levels sit at both ends of each period, so period i uses
// the level at its start and the last level is the close after the last flow.
// A series one longer than inventory is refused: that can be nine sales with a
// missing stock snapshot, which must not be forecast as if stock were unused.
func periodStock(series, inventory []float64) ([]float64, error) {
	switch {
	case len(inventory) == len(series):
		return inventory, nil
	case len(inventory) == len(series)+1:
		return append([]float64{}, inventory[:len(series)]...), nil
	default:
		return nil, inventoryShapeError(len(inventory), len(series))
	}
}

// stockForSales aligns inventory to a sales series for stockout imputation.
// Sales stay the period flows, so inventory may match that length or hold one
// extra boundary level. A longer sales series is not treated as stock levels.
func stockForSales(sales, inventory []float64) ([]float64, error) {
	return periodStock(sales, inventory)
}

func inventoryShapeError(invN, seriesN int) error {
	return fmt.Errorf("inventory has %d values and the series has %d; expected one stock level per period, or one more stock level than flows because a level is recorded at each end of a period. To forecast the levels themselves, pass them as values and omit inventory", invN, seriesN)
}

func firstArg(args map[string]any, keys ...string) any {
	for _, k := range keys {
		if v, ok := args[k]; ok && v != nil {
			return v
		}
	}
	return nil
}

func intArg(v any, fallback int) int {
	if v == nil {
		return fallback
	}
	f, err := toFloat(v)
	if err != nil {
		return fallback
	}
	return int(f)
}

func floatArg(v any, fallback float64) float64 {
	if v == nil {
		return fallback
	}
	f, err := toFloat(v)
	if err != nil {
		return fallback
	}
	return f
}

func boolArg(v any, fallback bool) bool {
	if v == nil {
		return fallback
	}
	switch t := v.(type) {
	case bool:
		return t
	case string:
		return t == "true" || t == "1"
	default:
		return fallback
	}
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
