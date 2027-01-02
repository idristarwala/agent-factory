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
	observed, inventory, cut, err := pitObserved(args)
	if err != nil {
		return nil, cut, err
	}
	if len(inventory) == len(observed) {
		// Weeks with nothing to sell say nothing about demand.
		filled, windows, _ := ImputeStockouts(observed, inventory)
		cut.Values, cut.ImputedStockouts = filled, windows
		return filled, cut, nil
	}
	return observed, cut, nil
}

// pitObserved keeps cutoff-aligned sales and inventory. Auto selection imputes
// each training fold from these observed values so later stockouts cannot
// rewrite earlier demand.
func pitObserved(args map[string]any) ([]float64, []float64, CutoffResult, error) {
	values, limit, err := givenSeries(args)
	if err != nil {
		return nil, nil, CutoffResult{}, err
	}
	cut, err := limit.apply(values, boolArg(args["refuse_future"], false))
	if err != nil {
		return nil, nil, cut, err
	}
	var inventory []float64
	if given, isList := args["inventory"].([]any); args["inventory"] != nil && (!isList || len(given) > 0) {
		parsed, _, err := ParseSeries(args["inventory"])
		if err != nil {
			return nil, nil, cut, fmt.Errorf("inventory cannot be read: %w", err)
		}
		stockLevels, err := periodStock(values, parsed)
		if err != nil {
			return nil, nil, cut, err
		}
		// Align on the full series first so a boundary reading stays with its
		// period, then apply the same cutoff that dropped future flows.
		stock, err := limit.apply(stockLevels, false)
		if err != nil {
			return nil, nil, cut, err
		}
		if len(stock.Values) != len(cut.Values) {
			return nil, nil, cut, fmt.Errorf("inventory cutoff left %d periods and the series has %d", len(stock.Values), len(cut.Values))
		}
		inventory = stock.Values
	}
	if len(cut.Values) == 0 {
		return nil, nil, cut, fmt.Errorf("no observations remain at or before the cutoff")
	}
	return cut.Values, inventory, cut, nil
}

// seriesLimit is the point-in-time cutoff of one call. Every list that runs
// beside the series goes through the same one.
type seriesLimit struct {
	stamps []string
	asOf   string
	index  int
}

func (l seriesLimit) apply(values []float64, refuseFuture bool) (CutoffResult, error) {
	return ApplyCutoff(values, l.stamps, l.asOf, l.index, refuseFuture)
}

// givenSeries reads the whole series of a call, before its cutoff.
func givenSeries(args map[string]any) ([]float64, seriesLimit, error) {
	values, stamps, err := ParseSeries(args["values"])
	if err != nil && args["history"] != nil {
		values, stamps, err = ParseSeries(args["history"])
	}
	if err == nil && args["timestamps"] != nil {
		stamps, err = parseTimestamps(args["timestamps"], len(values))
	}
	if err != nil {
		return nil, seriesLimit{}, err
	}
	limit := seriesLimit{stamps: stamps, asOf: strings.TrimSpace(fmt.Sprint(args["as_of"])), index: intArg(args["cutoff_index"], 0)}
	if limit.asOf == "<nil>" {
		limit.asOf = ""
	}
	return values, limit, nil
}

// parseTimestamps reads one timestamp per value, for callers that pass values
// as plain numbers.
func parseTimestamps(raw any, n int) ([]string, error) {
	var out []string
	switch list := raw.(type) {
	case []string:
		out = list
	case []any:
		for _, item := range list {
			ts, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("timestamps must be text")
			}
			out = append(out, ts)
		}
	default:
		return nil, fmt.Errorf("timestamps must be an array")
	}
	if len(out) == 0 {
		return nil, nil
	}
	if len(out) != n {
		return nil, fmt.Errorf("timestamps has %d entries and the series has %d values", len(out), n)
	}
	return out, nil
}

func imputedHistory(observed, inventory []float64) ([]float64, []StockoutWindow) {
	if len(inventory) != len(observed) {
		return observed, nil
	}
	filled, windows, _ := ImputeStockouts(observed, inventory)
	return filled, windows
}

func toolForecastSeries(args map[string]any) (any, error) {
	observed, inventory, cut, err := pitObserved(args)
	if err != nil {
		return nil, err
	}
	history, windows := imputedHistory(observed, inventory)
	cut.Values, cut.ImputedStockouts = history, windows
	horizon := intArg(args["horizon"], 8)
	if horizon <= 0 {
		horizon = 8
	}
	if horizon > 512 {
		return nil, fmt.Errorf("horizon refuses more than 512 steps")
	}
	requested := strings.TrimSpace(fmt.Sprint(args["model"]))
	requestedPeriod := intArg(args["period"], 0)
	nonNegative := boolArg(args["non_negative"], true)
	full, limit, err := givenSeries(args)
	if err != nil {
		return nil, err
	}
	known, err := parseCovariates(args, len(full), horizon, func(v []float64) ([]float64, error) {
		got, err := limit.apply(v, false)
		return got.Values, err
	})
	if err != nil {
		return nil, err
	}
	period := requestedPeriod
	if period <= 0 {
		period = DetectPeriod(history)
	}
	// The model sees the series without the effect of the covariates, and the
	// planned effect is added back to its forecast.
	base, stock, later := observed, inventory, make([]float64, horizon)
	modelHistory, clip := history, nonNegative
	if known != nil {
		var effect []float64
		effect, later = known.effect(history, len(history), horizon, period)
		modelHistory = subtract(history, effect)
		base, stock, clip = modelHistory, nil, false
	}
	model, choice := resolveForecastModel(requested, base, stock, horizon, requestedPeriod, clip)
	periods := DetectPeriods(modelHistory)
	point := addSeries(forecastCandidate(model, modelHistory, horizon, period, periods), later)
	qs := parseQuantiles(args["quantiles"])
	quantiles, quantileMethod := backtestQuantiles(observed, stockedOut(observed, inventory), history, point, qs, period, nonNegative, func(end, steps int) []float64 {
		train, _ := inventoryFold(observed, inventory, end, 0)
		foldPeriod := requestedPeriod
		if foldPeriod <= 0 {
			foldPeriod = DetectPeriod(train)
		}
		ahead := make([]float64, steps)
		if known != nil {
			var effect []float64
			effect, ahead = known.effect(train, end, steps, foldPeriod)
			train = subtract(train, effect)
		}
		return addSeries(forecastCandidate(model, train, steps, foldPeriod, DetectPeriods(train)), ahead)
	})
	fc := Forecast{
		Engine: EngineGoFallback, Model: "go-fallback-" + model, Horizon: horizon,
		Point: clipNonNegIfRequested(point, args), Quantiles: quantiles, QuantileMethod: quantileMethod,
		Period: period, Periods: periods, Fallback: true,
		FallbackNote: "pure-Go fallback; not statsforecast AutoETS/AutoARIMA/Theta/MSTL",
	}
	out := map[string]any{
		"forecast": fc, "cutoff": cut, "engine": fc.Engine, "model": fc.Model,
		"point": fc.Point, "quantiles": fc.Quantiles, "quantile_method": quantileMethod, "period": period, "periods": periods,
		"fallback": true, "leakage_events": cut.LeakageEvents, "selected": model,
	}
	if known != nil {
		out["covariates"] = known.names
	}
	if choice != nil {
		fc.Selected, fc.Reason, fc.Scores = choice.Model, choice.Reason, choice.Scores
		out["forecast"] = fc
		out["requested_model"] = "auto"
		out["selection_reason"] = choice.Reason
		out["scores"] = choice.Scores
		out["selection_folds"] = choice.Folds
	} else {
		fc.Selected = model
		fc.Reason = "caller named the model"
		out["forecast"] = fc
		out["requested_model"] = model
		out["selection_reason"] = fc.Reason
	}
	return out, nil
}

func forecastModel(model string, history []float64, horizon, period int, periods []int) []float64 {
	switch model {
	case "naive":
		return naiveForecast(history, horizon)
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
	case "croston":
		return Croston(history, horizon, 0.1, false)
	case "sba":
		return Croston(history, horizon, 0.1, true)
	case "tsb":
		return TSB(history, horizon, 0.1, 0.05)
	default:
		return HoltWinters(history, horizon, period)
	}
}

func isIntermittentModel(model string) bool {
	return model == "croston" || model == "sba" || model == "tsb"
}

func clipNonNegIfRequested(point []float64, args map[string]any) []float64 {
	if boolArg(args["non_negative"], true) {
		return clipNonNeg(point)
	}
	return point
}

func toolBacktest(args map[string]any) (any, error) {
	observed, inventory, _, err := pitObserved(args)
	if err != nil {
		return nil, err
	}
	var stock []float64
	if len(inventory) == len(observed) {
		stock = inventory
	}
	horizon := intArg(args["horizon"], 8)
	requestedPeriod := intArg(args["period"], 0)
	origins := intArg(args["origins"], 3)
	if origins < 1 {
		origins = 1
	}
	requested := strings.TrimSpace(fmt.Sprint(args["model"]))
	model := requested
	if isAutoModel(requested) {
		model = "auto"
	}
	minTrain := intArg(args["min_train"], max(requestedPeriod*2, 12))
	if minTrain >= len(observed) {
		minTrain = max(4, len(observed)/2)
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
	period := requestedPeriod // the newest fold's period when none was given
	for o := 0; o < origins; o++ {
		end := len(observed) - horizon - o*step
		if end < minTrain {
			break
		}
		// Guard: training never sees actual.
		if end+horizon > len(observed) {
			leak++
			break
		}
		// Impute only this fold's training window so a stockout at the origin
		// cannot borrow the held-back actuals.
		train, actual := inventoryFold(observed, inventory, end, horizon)
		foldModel := model
		// The held-back actuals must not influence the period either.
		foldPeriod := requestedPeriod
		if foldPeriod <= 0 {
			foldPeriod = DetectPeriod(train)
		}
		if model == "auto" {
			// Nested selection sees the same observed window and aligned stock.
			// Backtest points are clipped, so selection scores clipped forecasts.
			var foldInventory []float64
			if len(inventory) == len(observed) {
				foldInventory = inventory[:end]
			}
			foldModel = ChooseAutoModel(observed[:end], foldInventory, horizon, requestedPeriod, true).Model
		}
		point := clipNonNeg(forecastCandidate(foldModel, train, horizon, foldPeriod, DetectPeriods(train)))
		scoredActual, scoredPoint, skipped := observedHoldout(actual, point, observed, stock, end)
		censoredHoldout += skipped
		if len(scoredActual) == 0 {
			continue
		}
		qs := residualQuantiles(train, point, []float64{0.1, 0.5, 0.9})
		qmap := observedQuantiles(qs, actual, observed, stock, end)
		mase := MASE(scoredActual, scoredPoint, train, foldPeriod)
		wql := WQL(scoredActual, qmap)
		maseSum += mase
		wqlSum += wql
		used++
		if period <= 0 {
			period = foldPeriod
		}
		fold := map[string]any{
			"origin": end, "mase": round6(mase), "wql": round6(wql),
			"train_n": len(train), "horizon": horizon, "censored_holdout": skipped,
			"period": foldPeriod,
		}
		if model == "auto" {
			fold["selected"] = foldModel
		}
		folds = append(folds, fold)
	}
	if used == 0 {
		return nil, fmt.Errorf("rolling-origin backtest has no valid folds")
	}
	out := map[string]any{
		"engine": EngineGoFallback, "model": "go-fallback-" + model, "fallback": true,
		"folds": folds, "mase": round6(maseSum / float64(used)), "wql": round6(wqlSum / float64(used)),
		"origins": used, "leakage_events": leak, "period": period, "censored_holdout": censoredHoldout,
	}
	if model == "auto" {
		out["requested_model"] = "auto"
		out["selection_reason"] = "each fold re-selects a model from the training window only"
	}
	return out, nil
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
	observed, inventory, cut, err := pitObserved(args)
	if err != nil {
		return nil, err
	}
	history, windows := imputedHistory(observed, inventory)
	cut.Values, cut.ImputedStockouts = history, windows
	horizon := intArg(args["horizon"], 8)
	class := ClassifyDemand(history)
	best := ""
	bestMASE := math.Inf(1)
	scores := map[string]float64{}
	weights := map[string]float64{}
	reason := ""
	requestedPeriod := intArg(args["period"], 0)
	metric := "mase"
	if class.Class == "intermittent" || class.Class == "lumpy" {
		// Legacy MASE comparison is only for intermittent demand. A smooth or
		// trending series keeps the auto choice even when scores are empty.
		for _, model := range []string{"croston", "sba", "tsb", "seasonal_naive"} {
			// A short intermittent series still needs one fold. The default
			// min_train of 12 would otherwise leave every candidate unscored.
			btArgs := map[string]any{"values": observed, "horizon": horizon, "model": model, "origins": 3, "min_train": max(4, horizon)}
			if len(inventory) == len(observed) {
				btArgs["inventory"] = inventory
			}
			raw, err := toolBacktest(btArgs)
			if err != nil {
				continue
			}
			mase := raw.(map[string]any)["mase"].(float64)
			if math.IsInf(mase, 0) || math.IsNaN(mase) {
				continue
			}
			scores[model] = mase
			if mase < bestMASE {
				bestMASE = mase
				best = model
			}
		}
		reason = fmt.Sprintf("lowest backtest error among intermittent models: %s", best)
		if best == "" {
			best = "sba"
			if class.Class == "lumpy" {
				best = "tsb"
			}
			reason = "no intermittent model completed a backtest; using a demand-rate forecast"
		}
	} else {
		choice := ChooseAutoModel(observed, inventory, horizon, requestedPeriod, boolArg(args["non_negative"], true))
		best = choice.Model
		reason = choice.Reason
		metric = choice.Metric
		for model, score := range choice.Scores {
			scores[model] = score
		}
	}
	invSum := 0.0
	for _, mase := range scores {
		invSum += 1 / (mase + 1e-6)
	}
	for model, mase := range scores {
		weights[model] = (1 / (mase + 1e-6)) / invSum
	}
	fcArgs := map[string]any{"values": observed, "horizon": horizon, "model": best, "non_negative": boolArg(args["non_negative"], true)}
	if len(inventory) == len(observed) {
		fcArgs["inventory"] = inventory
	}
	if requestedPeriod > 0 {
		fcArgs["period"] = requestedPeriod
	}
	var fc any
	if isIntermittentModel(best) {
		// toolForecastSeries used to accept these names and fit Holt-Winters.
		fc, err = toolIntermittent(fcArgs)
	} else {
		fc, err = toolForecastSeries(fcArgs)
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"engine": EngineGoFallback, "fallback": true, "selected": best, "scores": scores,
		"weights": weights, "demand_class": class, "forecast": fc, "cutoff": cut,
		"leakage_events": cut.LeakageEvents, "selection_reason": reason, "metric": metric,
	}, nil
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
	if !isIntermittentModel(model) {
		model = "sba"
	}
	point := forecastModel(model, history, horizon, 1, nil)
	observed, inventory, _, err := pitObserved(args)
	if err != nil {
		return nil, err
	}
	quantiles, quantileMethod := backtestQuantiles(observed, stockedOut(observed, inventory), history, point, parseQuantiles(args["quantiles"]), 1, true, func(end, steps int) []float64 {
		train, _ := inventoryFold(observed, inventory, end, 0)
		return forecastModel(model, train, steps, 1, nil)
	})
	return map[string]any{
		"engine": EngineGoFallback, "model": "go-fallback-" + model, "fallback": true,
		"point": point, "quantiles": quantiles, "quantile_method": quantileMethod,
		"cutoff": cut, "leakage_events": cut.LeakageEvents,
	}, nil
}

func toolImpute(args map[string]any) (any, error) {
	cutArgs := map[string]any{"values": firstArg(args, "sales", "values")}
	for _, key := range []string{"timestamps", "inventory", "as_of", "cutoff_index", "refuse_future"} {
		cutArgs[key] = args[key]
	}
	// Later sales would otherwise fill an earlier stockout.
	sales, stock, cut, err := pitObserved(cutArgs)
	if err != nil {
		return nil, err
	}
	if len(stock) != len(sales) {
		return nil, fmt.Errorf("inventory is required for stockout imputation")
	}
	impute := ImputeStockouts
	if boolArg(args["past_only"], false) {
		impute = ImputeStockoutsFromPast
	}
	imputed, windows, flags := impute(sales, stock)
	return map[string]any{
		"engine": EngineGoFallback, "fallback": true, "imputed": imputed,
		"windows": windows, "censored": flags, "n_windows": len(windows),
		"cutoff": cut, "leakage_events": cut.LeakageEvents,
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
	planned, err := parsePlanned(args["future"])
	if err != nil {
		return nil, err
	}
	series, err := parsePanelSeries(args["series"])
	if err != nil {
		return nil, err
	}
	fc, err := FitGlobalPanel(PanelInput{
		Rows: rows, Planned: planned, Series: series, Horizon: intArg(args["horizon"], 8),
		Cutoff: intArg(args["cutoff_time"], 0), Quantiles: parseQuantiles(args["quantiles"]),
	})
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
		features, err := parseFeatures(row["features"])
		if err != nil {
			return nil, err
		}
		out = append(out, PanelRow{
			SeriesID: panelID(row),
			Time:     intArg(firstPresent(row, "t", "time", "day"), len(out)),
			Y:        y, Price: price, Promo: promo, Holiday: holiday, Features: features,
		})
	}
	return out, nil
}

// parsePlanned reads what is known about future periods. A row that holds an
// outcome is refused: it could only come from after the forecast was made.
func parsePlanned(raw any) ([]PlannedRow, error) {
	if raw == nil {
		return nil, nil
	}
	list, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("future must be an array")
	}
	out := make([]PlannedRow, 0, len(list))
	for i, item := range list {
		row, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("future row %d must be an object", i+1)
		}
		if firstPresent(row, "y", "value", "sales", "demand") != nil {
			return nil, fmt.Errorf("future row %d holds an outcome; give only plans, such as price, promo, and holiday", i+1)
		}
		when, err := toFloat(firstPresent(row, "t", "time", "day"))
		if err != nil {
			return nil, fmt.Errorf("future row %d needs a time t", i+1)
		}
		values, err := parseFeatures(row["features"])
		if err != nil {
			return nil, err
		}
		if values == nil {
			values = map[string]float64{}
		}
		for _, name := range knownCovariates {
			given := firstPresent(row, name, "future_"+name)
			if given == nil {
				continue
			}
			if values[name], err = toFloat(given); err != nil {
				return nil, fmt.Errorf("future row %d: %s: %w", i+1, name, err)
			}
		}
		out = append(out, PlannedRow{SeriesID: panelID(row), Time: int(when), Values: values})
	}
	return out, nil
}

func parseFeatures(raw any) (map[string]float64, error) {
	if raw == nil {
		return nil, nil
	}
	given, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("features must hold one number per name")
	}
	if len(given) > 32 {
		return nil, fmt.Errorf("at most 32 features are accepted")
	}
	out := make(map[string]float64, len(given))
	for name, v := range given {
		f, err := toFloat(v)
		if err != nil {
			return nil, fmt.Errorf("feature %s: %w", name, err)
		}
		if contains(knownCovariates, name) {
			return nil, fmt.Errorf("give %s beside features, not inside", name)
		}
		out[name] = f
	}
	return out, nil
}

func parsePanelSeries(raw any) ([]PanelSeries, error) {
	if raw == nil {
		return nil, nil
	}
	list, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("series must be an array")
	}
	out := make([]PanelSeries, 0, len(list))
	for i, item := range list {
		row, _ := item.(map[string]any)
		id := panelID(row)
		if id == "" {
			return nil, fmt.Errorf("series %d needs a series_id", i+1)
		}
		attributes := map[string]string{}
		given, _ := row["attributes"].(map[string]any)
		for name, v := range given {
			if v != nil {
				attributes[name] = fmt.Sprint(v)
			}
		}
		out = append(out, PanelSeries{ID: id, Attributes: attributes})
	}
	return out, nil
}

func panelID(row map[string]any) string {
	id := firstPresent(row, "series_id", "sku", "id")
	if id == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(id))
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
