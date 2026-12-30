package engine

import (
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/forecast"
	"github.com/idristarwala/agent-factory/internal/model"
)

func (f *Factory) forecastBuiltinTools() []registeredTool {
	schemaValues := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"values":        map[string]any{"type": "array"},
			"history":       map[string]any{"type": "array"},
			"horizon":       map[string]any{"type": "integer"},
			"period":        map[string]any{"type": "integer"},
			"model":         map[string]any{"type": "string"},
			"backend":       map[string]any{"type": "string"},
			"as_of":         map[string]any{"type": "string"},
			"cutoff_index":  map[string]any{"type": "integer"},
			"refuse_future": map[string]any{"type": "boolean"},
			"quantiles":     map[string]any{"type": "array"},
		},
	}
	return []registeredTool{
		builtinTool(forecast.ToolForecastSeries, "Forecast a series with a labeled engine. Agents must call this instead of inventing numbers. Go fallbacks are named go-fallback and are never reported as statsforecast.", schemaValues),
		builtinTool(forecast.ToolBacktestForecast, "Rolling-origin forecast backtest with point-in-time cutoffs and zero future leakage.", schemaValues),
		builtinTool(forecast.ToolSelectForecastModel, "Select a forecast model by rolling-origin error and return ensemble weights.", schemaValues),
		builtinTool(forecast.ToolForecastTSFM, "Call a time-series foundation model adapter. Fails explicitly when weights or the HTTP adapter are missing.", schemaValues),
		builtinTool(forecast.ToolClassifyDemand, "Classify demand as smooth, erratic, intermittent, or lumpy and route intermittent series.", schemaValues),
		builtinTool(forecast.ToolForecastIntermittent, "Forecast intermittent demand with Croston, SBA, or TSB.", schemaValues),
		builtinTool(forecast.ToolImputeStockouts, "Flag zero-sales with zero-inventory windows and impute censored demand before fitting.", map[string]any{
			"type": "object",
			"properties": map[string]any{
				"sales":     map[string]any{"type": "array"},
				"values":    map[string]any{"type": "array"},
				"inventory": map[string]any{"type": "array"},
			},
		}),
		builtinTool(forecast.ToolReconcileHierarchy, "Reconcile hierarchical forecasts with MinT OLS and optional non-negativity so children sum to parents.", map[string]any{
			"type": "object",
			"properties": map[string]any{
				"nodes":        map[string]any{"type": "array"},
				"non_negative": map[string]any{"type": "boolean"},
			},
			"required": []any{"nodes"},
		}),
		builtinTool(forecast.ToolCalibrateIntervals, "Calibrate forecast intervals with split conformal, EnbPI, or adaptive conformal inference.", map[string]any{
			"type": "object",
			"properties": map[string]any{
				"point":        map[string]any{"type": "array"},
				"values":       map[string]any{"type": "array"},
				"calib_actual": map[string]any{"type": "array"},
				"calib_pred":   map[string]any{"type": "array"},
				"holdout":      map[string]any{"type": "array"},
				"method":       map[string]any{"type": "string"},
				"alpha":        map[string]any{"type": "number"},
				"horizon":      map[string]any{"type": "integer"},
			},
		}),
		builtinTool(forecast.ToolForecastGlobalPanel, "Fit a global panel forecaster with lag, calendar, price, and promotion features. The Go path is labeled go-fallback-panel, never LightGBM.", map[string]any{
			"type": "object",
			"properties": map[string]any{
				"rows":        map[string]any{"type": "array"},
				"horizon":     map[string]any{"type": "integer"},
				"cutoff_time": map[string]any{"type": "integer"},
				"backend":     map[string]any{"type": "string"},
			},
			"required": []any{"rows"},
		}),
		builtinTool(forecast.ToolDetectRegimes, "Detect level, slope, seasonality, variance, and intermittency regimes with PELT or BOCPD.", schemaValues),
		builtinTool(forecast.ToolResidualCritic, "Compare rolling-origin residuals before and after a candidate change before confirming a regime shift.", schemaValues),
	}
}

func forecastToolsEnabled(d model.Domain) bool {
	if len(d.PatternVocab.SliceKeys) > 0 || len(d.PatternVocab.Mechanisms) > 0 {
		return true
	}
	for _, task := range d.PatternVocab.Tasks {
		if strings.EqualFold(task, "forecasting") {
			return true
		}
	}
	return d.Scoring != nil && strings.EqualFold(d.Scoring.Mode, "numeric")
}

func (f *Factory) handleForecastTool(name string, args map[string]any) (any, bool, error) {
	for _, tool := range forecast.ToolNames() {
		if tool == name {
			got, err := forecast.Handle(name, args)
			return got, true, err
		}
	}
	return nil, false, nil
}

func forecastMCPTools() []map[string]any {
	out := make([]map[string]any, 0, 12)
	for _, tool := range (&Factory{}).forecastBuiltinTools() {
		out = append(out, map[string]any{
			"name": tool.Name, "description": tool.Description, "inputSchema": tool.InputSchema,
		})
	}
	return out
}

func (f *Factory) callForecastMCP(name string, args map[string]any) (any, error) {
	got, handled, err := f.handleForecastTool(name, args)
	if !handled {
		return nil, fmt.Errorf("unknown tool %s", name)
	}
	if err != nil {
		return nil, err
	}
	return got, nil
}
