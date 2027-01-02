package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/idristarwala/agent-factory/internal/codemode"
	"github.com/idristarwala/agent-factory/internal/forecast"
	"github.com/idristarwala/agent-factory/internal/investigate"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func (f *Factory) forecastBuiltinTools() []registeredTool {
	numberSeries := func() map[string]any {
		return map[string]any{"type": "array", "items": map[string]any{"type": "number"}}
	}
	timestamps := map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "The time of each value, such as 2026-01-31. Required with as_of."}
	asOf := map[string]any{"type": "string", "description": "Use only values at or before this time. Needs timestamps."}
	schemaValues := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"values":        numberSeries(),
			"history":       numberSeries(),
			"inventory":     map[string]any{"type": "array", "items": map[string]any{"type": "number"}, "description": "Stock for the same periods, or one more level than flows when a level is recorded at each end of a period. Periods with no stock and no sales are filled in before fitting."},
			"horizon":       map[string]any{"type": "integer"},
			"period":        map[string]any{"type": "integer"},
			"model":         map[string]any{"type": "string"},
			"backend":       map[string]any{"type": "string"},
			"timestamps":    timestamps,
			"as_of":         asOf,
			"cutoff_index":  map[string]any{"type": "integer"},
			"refuse_future": map[string]any{"type": "boolean"},
			"quantiles":     map[string]any{"type": "array", "items": map[string]any{"type": "number"}, "description": "Shares between 0 and 1. For a service level of 95%, ask for 0.95 and order up to it."},
		},
	}
	seriesProps := map[string]any{}
	for name, prop := range schemaValues["properties"].(map[string]any) {
		seriesProps[name] = prop
	}
	byName := "One list of numbers per name, such as promo, price, or holiday. "
	// Gemini refuses an object without named properties, so the usual ones are listed.
	usual := map[string]any{"promo": numberSeries(), "price": numberSeries(), "holiday": numberSeries()}
	seriesProps["covariates"] = map[string]any{"type": "object", "properties": usual, "description": byName + "Same length as values."}
	seriesProps["future_covariates"] = map[string]any{"type": "object", "properties": usual, "description": byName + "The planned values for each step of the horizon, as known when the forecast is made. Never outcomes."}
	schemaSeries := map[string]any{"type": "object", "properties": seriesProps}
	features := map[string]any{"type": "object", "properties": map[string]any{"temperature": map[string]any{"type": "number"}}, "description": "Further numbers by name, such as a temperature forecast. Every row needs the same names."}
	tools := []registeredTool{
		builtinTool(forecast.ToolForecastSeries, "Forecast a series with a labeled engine. Agents must call this instead of inventing numbers. Go fallbacks are named go-fallback and are never reported as statsforecast.", schemaSeries),
		builtinTool(forecast.ToolBacktestForecast, "Rolling-origin forecast backtest with point-in-time cutoffs and zero future leakage.", schemaValues),
		builtinTool(forecast.ToolSelectForecastModel, "Select a forecast model by rolling-origin error and return ensemble weights.", schemaValues),
		builtinTool(forecast.ToolForecastTSFM, "Call a time-series foundation model adapter. Fails explicitly when weights or the HTTP adapter are missing.", schemaValues),
		builtinTool(forecast.ToolClassifyDemand, "Classify demand as smooth, erratic, intermittent, or lumpy and route intermittent series.", schemaValues),
		builtinTool(forecast.ToolForecastIntermittent, "Forecast intermittent demand with Croston, SBA, or TSB.", schemaValues),
		builtinTool(forecast.ToolImputeStockouts, "Flag zero-sales with zero-inventory windows and impute censored demand before fitting.", map[string]any{
			"type": "object",
			"properties": map[string]any{
				"sales":      map[string]any{"type": "array", "items": map[string]any{"type": "number"}},
				"values":     map[string]any{"type": "array", "items": map[string]any{"type": "number"}},
				"inventory":  map[string]any{"type": "array", "items": map[string]any{"type": "number"}, "description": "Stock for the same periods, or one more level than sales when a level is recorded at each end of a period."},
				"timestamps": timestamps, "as_of": asOf,
				"cutoff_index": map[string]any{"type": "integer"}, "refuse_future": map[string]any{"type": "boolean"},
				"past_only": map[string]any{"type": "boolean", "description": "Fill a stockout only from the periods before it."},
			},
		}),
		builtinTool(forecast.ToolReconcileHierarchy, "Reconcile hierarchical forecasts with MinT OLS and optional non-negativity so children sum to parents.", map[string]any{
			"type": "object",
			"properties": map[string]any{
				"nodes": map[string]any{"type": "array", "items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"id":       map[string]any{"type": "string"},
						"parent":   map[string]any{"type": "string"},
						"forecast": map[string]any{"type": "array", "items": map[string]any{"type": "number"}},
					},
					"required": []any{"id", "forecast"},
				}},
				"non_negative": map[string]any{"type": "boolean"},
			},
			"required": []any{"nodes"},
		}),
		builtinTool(forecast.ToolCalibrateIntervals, "Calibrate forecast intervals with split conformal, EnbPI, or adaptive conformal inference.", map[string]any{
			"type": "object",
			"properties": map[string]any{
				"point":        map[string]any{"type": "array", "items": map[string]any{"type": "number"}},
				"values":       map[string]any{"type": "array", "items": map[string]any{"type": "number"}},
				"calib_actual": map[string]any{"type": "array", "items": map[string]any{"type": "number"}},
				"calib_pred":   map[string]any{"type": "array", "items": map[string]any{"type": "number"}},
				"holdout":      map[string]any{"type": "array", "items": map[string]any{"type": "number"}},
				"method":       map[string]any{"type": "string"},
				"alpha":        map[string]any{"type": "number"},
				"horizon":      map[string]any{"type": "integer"},
			},
		}),
		builtinTool(forecast.ToolForecastGlobalPanel, "Fit a global panel forecaster with lag, weekday, price, promotion, and holiday features. Pass planned promotions, prices, and holidays in future. New series are forecast from similar ones. The Go path is labeled go-fallback-panel, never LightGBM.", map[string]any{
			"type": "object",
			"properties": map[string]any{
				"rows": map[string]any{"type": "array", "items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"series_id": map[string]any{"type": "string"},
						"t":         map[string]any{"type": "integer"},
						"y":         map[string]any{"type": "number"},
						"price":     map[string]any{"type": "number"},
						"promo":     map[string]any{"type": "number"},
						"holiday":   map[string]any{"type": "number"},
						"features":  features,
					},
				}},
				"future": map[string]any{"type": "array", "description": "What is already planned after the last row. Never outcomes. Leave out series_id when a row applies to every series.", "items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"series_id": map[string]any{"type": "string"},
						"t":         map[string]any{"type": "integer"},
						"price":     map[string]any{"type": "number"},
						"promo":     map[string]any{"type": "number"},
						"holiday":   map[string]any{"type": "number"},
						"features":  features,
					},
					"required": []any{"t"},
				}},
				"series": map[string]any{"type": "array", "description": "Attributes of each series, such as category or region. A new series needs them to find similar ones.", "items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"series_id":  map[string]any{"type": "string"},
						"attributes": map[string]any{"type": "object", "properties": map[string]any{"category": map[string]any{"type": "string"}, "region": map[string]any{"type": "string"}}},
					},
					"required": []any{"series_id"},
				}},
				"quantiles":   numberSeries(),
				"horizon":     map[string]any{"type": "integer"},
				"cutoff_time": map[string]any{"type": "integer"},
				"backend":     map[string]any{"type": "string"},
			},
			"required": []any{"rows"},
		}),
		builtinTool(forecast.ToolDetectRegimes, "Detect level, slope, seasonality, variance, and intermittency regimes with PELT or BOCPD.", schemaValues),
		builtinTool(forecast.ToolResidualCritic, "Compare rolling-origin residuals before and after a candidate change before confirming a regime shift.", schemaValues),
	}
	for i := range tools {
		tools[i].InputSchema = withSeriesNames(tools[i].InputSchema)
	}
	return tools
}

// seriesArgs are the arguments that hold one number per period.
var seriesArgs = []string{"values", "history", "sales", "inventory"}

// withSeriesNames lets an agent name the evidence that holds a series, so it
// never has to copy the numbers.
func withSeriesNames(schema map[string]any) map[string]any {
	props, _ := schema["properties"].(map[string]any)
	out := map[string]any{}
	for name, prop := range props {
		out[name] = prop
	}
	for _, name := range seriesArgs {
		if props[name] != nil {
			out[name+"_from"] = map[string]any{"type": "string", "description": "Name of the case evidence that holds " + name + ". Prefer this to copying numbers."}
		}
	}
	copied := map[string]any{}
	for key, value := range schema {
		copied[key] = value
	}
	copied["properties"] = out
	return copied
}

// fillSeries replaces each "<name>_from" argument with the numbers it points at.
func (f *Factory) fillSeries(ctx context.Context, c model.Case, args map[string]any) (map[string]any, error) {
	out := map[string]any{}
	for key, value := range args {
		out[key] = value
	}
	var known map[string]any
	var status map[string]model.EvidenceStatus
	for _, name := range seriesArgs {
		from := strings.TrimSpace(asString(args[name+"_from"]))
		delete(out, name+"_from")
		if from == "" {
			continue
		}
		if known == nil {
			var facts []model.Evidence
			if c.SnapshotID != "" {
				var err error
				if facts, err = f.snapshotFacts(ctx, c.SnapshotID); err != nil {
					return nil, err
				}
			}
			known, status = knownEvidence(c.Input, facts)
		}
		value, ok := known[from]
		if state := status[from]; ok && state != model.EvidencePresent {
			return nil, fmt.Errorf("the evidence %q is %s, so it has no numbers to use", from, state)
		}
		if !ok {
			names := make([]string, 0, len(known))
			for key := range known {
				names = append(names, key)
			}
			sort.Strings(names)
			return nil, fmt.Errorf("the case has no evidence named %q; it has %s", from, strings.Join(names, ", "))
		}
		numbers, err := seriesNumbers(value)
		if err != nil {
			return nil, fmt.Errorf("%s is not a series of numbers: %w", from, err)
		}
		out[name] = numbers
	}
	return out, nil
}

// knownEvidence is what an agent may read by name, with the state of each item.
// Secret and removed facts are left out, along with any input of the same name.
func knownEvidence(input map[string]any, facts []model.Evidence) (map[string]any, map[string]model.EvidenceStatus) {
	known, status := map[string]any{}, map[string]model.EvidenceStatus{}
	for key, value := range input {
		known[key], status[key] = value, model.EvidencePresent
	}
	for _, fact := range facts {
		if skipFact(fact) {
			delete(known, fact.Name)
		}
	}
	for _, fact := range facts {
		if !skipFact(fact) {
			known[fact.Name], status[fact.Name] = fact.Value, fact.Status
		}
	}
	return known, status
}

func seriesNumbers(value any) (any, error) {
	text, ok := value.(string)
	if !ok {
		return value, nil
	}
	var parsed []any
	if json.Unmarshal([]byte(text), &parsed) == nil {
		return parsed, nil
	}
	for i, part := range strings.FieldsFunc(text, func(r rune) bool { return r == ',' || r == ';' || r == '|' || unicode.IsSpace(r) }) {
		number, err := strconv.ParseFloat(part, 64)
		if err != nil || math.IsNaN(number) || math.IsInf(number, 0) {
			return nil, fmt.Errorf("item %d is not a number", i+1)
		}
		parsed = append(parsed, number)
	}
	if len(parsed) == 0 {
		return nil, fmt.Errorf("it is empty")
	}
	return parsed, nil
}

// withoutEcho drops the input series from a result, because the agent has it.
func withoutEcho(result any) any {
	raw, err := json.Marshal(result)
	if err != nil {
		return result
	}
	var doc map[string]any
	if json.Unmarshal(raw, &doc) != nil {
		return result
	}
	drop := func(doc map[string]any) {
		if cutoff, ok := doc["cutoff"].(map[string]any); ok {
			delete(cutoff, "values")
		}
	}
	drop(doc)
	if inner, ok := doc["forecast"].(map[string]any); ok {
		drop(inner)
	}
	return doc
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
	return false
}

// stewardGrants are the calculating tools a steward may give its agents. They
// read nothing, reach no network, and change nothing. calculatingGrants adds the
// foundation model, and grantsFor adds web search
// and the investigation tools.
var stewardGrants = slices.DeleteFunc(forecast.ToolNames(), func(name string) bool {
	return name == forecast.ToolForecastTSFM
})

// calculatingGrants adds the foundation model when the owner has set one up. It
// sends the series to that address, and without one every call fails.
func calculatingGrants() []string {
	if !forecast.TSFMConfigured() {
		return stewardGrants
	}
	return append(slices.Clone(stewardGrants), forecast.ToolForecastTSFM)
}

// investigationGrants are the read-only investigation tools a steward may give.
// They read only the dataset tables of the run, stay inside the sandbox, and
// reach no network.
var investigationGrants = investigate.ToolNames()

// codeModeModuleGrants are the built-in Starlark analytics modules a steward may grant.
var codeModeModuleGrants = codemode.KnownModules()

// grantsFor lists the tools the steward may give in this build. Web search is one
// when the worker model can search and the owner has not switched it off.
func (f *Factory) grantsFor(in BuildSwarmInput) []string {
	grants := append(slices.Clone(calculatingGrants()), investigationGrants...)
	grants = append(grants, codeModeModuleGrants...)
	if (in.WebSearch() != nil && !*in.WebSearch()) || !providers.SupportsWebSearch(f.workerProvider()) {
		return grants
	}
	return append(grants, toolWebSearch)
}

func grantable(names, grants []string) []string {
	var out []string
	for _, name := range names {
		if contains(grants, name) && !contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

func stewardTools(grants []string) []map[string]any {
	var out []map[string]any
	for _, tool := range append((&Factory{}).forecastBuiltinTools(), webSearchTool()) {
		if contains(grants, tool.Name) {
			out = append(out, map[string]any{"name": tool.Name, "purpose": tool.Description})
		}
	}
	for _, tool := range investigate.Tools() {
		if contains(grants, tool.Name) {
			out = append(out, map[string]any{"name": tool.Name, "purpose": tool.Description})
		}
	}
	for _, mod := range codeModeModuleDescriptions() {
		if contains(grants, mod.name) {
			out = append(out, map[string]any{"name": mod.name, "purpose": mod.purpose})
		}
	}
	return out
}

type moduleDesc struct {
	name    string
	purpose string
}

func codeModeModuleDescriptions() []moduleDesc {
	return []moduleDesc{
		{name: "stats", purpose: "Built-in Starlark statistics module (stats.mean, stats.stdev, stats.welch_t, stats.mann_whitney, stats.binomial, stats.sign_test)."},
		{name: "pattern", purpose: "Built-in Starlark pattern module (pattern.score_anomalies, pattern.score_subsequences, pattern.vus, pattern.detect_changepoints, pattern.discover_causal_graph, pattern.estimate_causal_effect, pattern.localize_multidim_rca)."},
		{name: "retail", purpose: "Built-in Starlark retail analytics module (retail.phantom_inventory, retail.safety_stock, retail.perishable_spoilage, retail.cohort_retention, retail.rfm_clv, retail.case_pack_mismatch, retail.space_elasticity, retail.kmeans, retail.knn_peer_residuals, retail.mahalanobis_outliers)."},
		{name: "text", purpose: "Built-in Starlark PII-gated free-text module (text.redact_and_fence, text.ngram_lift, text.emerging_phrases, text.theme_clusters)."},
	}
}

// nonModuleTools filters built-in Starlark module names out of PatternVocab.Tools
// so naming only modules never disables forecasting or investigation tools.
func nonModuleTools(tools []string) []string {
	var out []string
	for _, name := range tools {
		if !codemode.IsKnownModule(name) {
			out = append(out, name)
		}
	}
	return out
}

// namedForecastTools returns the forecasting tools an agent was given by name.
func (f *Factory) namedForecastTools(d model.Domain, names []string) []registeredTool {
	var out []registeredTool
	for _, tool := range f.domainForecastTools(d) {
		if contains(names, tool.Name) {
			out = append(out, tool)
		}
	}
	return out
}

// domainForecastTools returns the forecasting tools a domain offers its agents:
// none, the ones it names, or all of them.
func (f *Factory) domainForecastTools(d model.Domain) []registeredTool {
	if !forecastToolsEnabled(d) {
		return nil
	}
	allowed := nonModuleTools(d.PatternVocab.Tools)
	var out []registeredTool
	for _, tool := range f.forecastBuiltinTools() {
		if len(allowed) == 0 || contains(allowed, tool.Name) {
			out = append(out, tool)
		}
	}
	return out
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
