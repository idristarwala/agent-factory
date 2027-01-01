package investigate

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/idristarwala/agent-factory/internal/causal"
	"github.com/idristarwala/agent-factory/internal/discovery"
	"github.com/idristarwala/agent-factory/internal/rca"
	"github.com/idristarwala/agent-factory/internal/timeseries"
)

const (
	ToolQuerySQL           = "query_sql"
	ToolRunScript          = "run_script"
	ToolCompareRecords     = "compare_records"
	ToolScoreAnomalies     = "score_anomalies"
	ToolDetectChangepoints = "detect_changepoints"
	ToolDiscoverCausal     = "discover_causal_graph"
	ToolEstimateCausal     = "estimate_causal_effect"
	ToolLocalizeRCA        = "localize_multidim_rca"
	ToolListTables         = "list_tables"
)

// ToolNames are the investigation tools a steward may grant.
func ToolNames() []string {
	return []string{
		ToolQuerySQL, ToolRunScript, ToolCompareRecords, ToolScoreAnomalies,
		ToolDetectChangepoints, ToolDiscoverCausal, ToolEstimateCausal, ToolLocalizeRCA,
	}
}

// IsTool reports whether name is an investigation tool.
func IsTool(name string) bool {
	for _, tool := range ToolNames() {
		if tool == name {
			return true
		}
	}
	return name == ToolListTables
}

// Tool is one advertised investigation tool.
type Tool struct {
	Name        string
	Description string
	InputSchema map[string]any
}

// Tools returns the investigation tool catalog.
func Tools() []Tool {
	text := map[string]any{"type": "string"}
	numberSeries := map[string]any{"type": "array", "items": map[string]any{"type": "number"}}
	return []Tool{
		{ToolListTables, "List the dataset tables and columns this run may read.", map[string]any{"type": "object", "properties": map[string]any{}}},
		{ToolQuerySQL, "Run one read-only SQL SELECT or WITH against the named dataset tables. Joins are allowed. Writes, DDL, and ATTACH are refused.", map[string]any{
			"type": "object", "properties": map[string]any{"query": text, "sql": text},
		}},
		{ToolRunScript, "Run a sandboxed Starlark script against the dataset tables. The sandbox has no network or filesystem access and is capped by step, memory, and script-size budgets.", map[string]any{
			"type": "object", "properties": map[string]any{"script": text}, "required": []any{"script"},
		}},
		{ToolCompareRecords, "Compare numeric, categorical, and time fields across records and return ranked slices.", map[string]any{
			"type": "object", "properties": map[string]any{
				"table": text, "group_by": map[string]any{"type": "array"}, "measure": text, "outcome": text,
			},
		}},
		{ToolScoreAnomalies, "Score a numeric series for anomalies on MSTL residuals.", map[string]any{
			"type": "object", "properties": map[string]any{"values": numberSeries, "table": text, "column": text, "period": map[string]any{"type": "integer"}},
		}},
		{ToolDetectChangepoints, "Detect change points in a numeric series with PELT or BOCPD.", map[string]any{
			"type": "object", "properties": map[string]any{"values": numberSeries, "table": text, "column": text, "method": text},
		}},
		{ToolDiscoverCausal, "Discover a lagged causal graph from named numeric series.", map[string]any{
			"type": "object", "properties": map[string]any{"series": map[string]any{"type": "object"}, "table": text, "columns": map[string]any{"type": "array"}},
		}},
		{ToolEstimateCausal, "Estimate a lagged causal effect between two named series.", map[string]any{
			"type": "object", "properties": map[string]any{"series": map[string]any{"type": "object"}, "treatment": text, "outcome": text},
		}},
		{ToolLocalizeRCA, "Localize a KPI change across dimensions.", map[string]any{
			"type": "object", "properties": map[string]any{"table": text, "dimensions": map[string]any{"type": "array"}, "kpi": text},
		}},
	}
}

// Session binds one dataset, budget, and limits for tool calls.
type Session struct {
	Data   Dataset
	Budget *Budget
	Limits Limits
}

// Call runs one investigation tool. Every call is charged to the budget first.
func (s *Session) Call(name string, args map[string]any) (any, error) {
	if s == nil || s.Data == nil {
		return nil, fmt.Errorf("investigation dataset is required")
	}
	if err := s.Budget.Charge(); err != nil {
		return nil, err
	}
	if args == nil {
		args = map[string]any{}
	}
	lim := s.Limits.withDefaults()
	switch name {
	case ToolListTables:
		return schemaOf(s.Data), nil
	case ToolQuerySQL:
		query := strings.TrimSpace(fmt.Sprint(firstArg(args, "query", "sql")))
		if query == "" || query == "<nil>" {
			return nil, fmt.Errorf("query is required")
		}
		return s.Data.Query(query, lim)
	case ToolRunScript:
		return s.runScript(fmt.Sprint(args["script"]), lim)
	case ToolCompareRecords:
		return s.compare(args)
	case ToolScoreAnomalies:
		values, err := s.series(args)
		if err != nil {
			return nil, err
		}
		return timeseries.ScoreAnomalies(values, nil, 3.5).ScoreMap(), nil
	case ToolDetectChangepoints:
		values, err := s.series(args)
		if err != nil {
			return nil, err
		}
		method := strings.TrimSpace(fmt.Sprint(args["method"]))
		if method == "" || method == "<nil>" {
			method = "both"
		}
		cps := timeseries.DetectChangepoints(values, method, 0)
		rows := make([]map[string]any, 0, len(cps))
		for _, cp := range cps {
			rows = append(rows, map[string]any{"index": cp.Index, "score": cp.Score, "kind": cp.Kind, "method": cp.Method})
		}
		return map[string]any{"change_points": rows, "method": method, "n": len(values)}, nil
	case ToolDiscoverCausal:
		series, err := s.namedSeries(args)
		if err != nil {
			return nil, err
		}
		graph, err := causal.DiscoverGraph(series, 3, 0.05)
		if err != nil {
			return nil, err
		}
		return graph, nil
	case ToolEstimateCausal:
		series, err := s.namedSeries(args)
		if err != nil {
			return nil, err
		}
		return causal.EstimateEffect(series, strings.TrimSpace(fmt.Sprint(args["treatment"])), strings.TrimSpace(fmt.Sprint(args["outcome"])), nil)
	case ToolLocalizeRCA:
		return s.localize(args)
	default:
		return nil, fmt.Errorf("unknown investigation tool %s", name)
	}
}

func schemaOf(data Dataset) []map[string]any {
	var out []map[string]any
	for _, table := range data.Tables() {
		out = append(out, map[string]any{"name": table.Name, "columns": table.Columns, "rows": len(table.Rows)})
	}
	return out
}

func (s *Session) compare(args map[string]any) (any, error) {
	rows, err := s.tableRows(args)
	if err != nil {
		return nil, err
	}
	records := make([]discovery.Record, 0, len(rows))
	for i, row := range rows {
		id := strings.TrimSpace(fmt.Sprint(row["id"]))
		if id == "" || id == "<nil>" {
			id = fmt.Sprintf("row-%d", i+1)
		}
		records = append(records, discovery.Record{ID: id, Fields: row})
	}
	measure := strings.TrimSpace(fmt.Sprint(args["measure"]))
	if measure == "<nil>" {
		measure = ""
	}
	outcome := strings.TrimSpace(fmt.Sprint(args["outcome"]))
	if outcome == "<nil>" {
		outcome = ""
	}
	return discovery.Compare(records, discovery.Options{
		Measure: measure, Outcome: outcome, GroupBy: stringSlice(args["group_by"]), MinSupport: 2,
	})
}

func (s *Session) localize(args map[string]any) (any, error) {
	rows, err := s.tableRows(args)
	if err != nil {
		return nil, err
	}
	records := make([]rca.Record, 0, len(rows))
	for i, row := range rows {
		id := strings.TrimSpace(fmt.Sprint(row["id"]))
		if id == "" || id == "<nil>" {
			id = fmt.Sprintf("row-%d", i+1)
		}
		records = append(records, rca.Record{ID: id, Fields: row})
	}
	return rca.Localize(records, rca.Options{
		Dimensions: stringSlice(args["dimensions"]), KPI: cleanText(args["kpi"]),
		PeriodField: cleanText(args["period_field"]),
		Baseline:    cleanText(args["baseline"]),
		Actual:      cleanText(args["actual"]),
	})
}

func (s *Session) tableRows(args map[string]any) ([]map[string]any, error) {
	name := strings.TrimSpace(fmt.Sprint(args["table"]))
	if name == "" || name == "<nil>" {
		tables := s.Data.Tables()
		if len(tables) == 1 {
			return tables[0].Rows, nil
		}
		if len(tables) == 0 {
			return nil, fmt.Errorf("dataset has no tables")
		}
		return nil, fmt.Errorf("table is required when the dataset has more than one table")
	}
	table, err := s.Data.Table(name)
	if err != nil {
		return nil, err
	}
	return table.Rows, nil
}

func (s *Session) series(args map[string]any) ([]float64, error) {
	if raw, ok := args["values"]; ok && raw != nil {
		return floatSeries(raw)
	}
	rows, err := s.tableRows(args)
	if err != nil {
		return nil, err
	}
	column := strings.TrimSpace(fmt.Sprint(args["column"]))
	if column == "" || column == "<nil>" {
		return nil, fmt.Errorf("values or column is required")
	}
	var values []float64
	for _, row := range rows {
		value, ok := lookup(row, column)
		if !ok || value == nil {
			continue
		}
		n, err := strconv.ParseFloat(fmt.Sprint(value), 64)
		if err != nil {
			return nil, fmt.Errorf("column %s is not numeric", column)
		}
		values = append(values, n)
	}
	return values, nil
}

func (s *Session) namedSeries(args map[string]any) (map[string][]float64, error) {
	if raw, ok := args["series"].(map[string]any); ok && len(raw) > 0 {
		out := map[string][]float64{}
		for name, values := range raw {
			series, err := floatSeries(values)
			if err != nil {
				return nil, err
			}
			out[name] = series
		}
		return out, nil
	}
	if _, err := s.tableRows(args); err != nil {
		return nil, err
	}
	columns := stringSlice(args["columns"])
	if len(columns) == 0 {
		return nil, fmt.Errorf("series or columns is required")
	}
	out := map[string][]float64{}
	for _, column := range columns {
		values, err := s.series(map[string]any{"table": args["table"], "column": column})
		if err != nil {
			return nil, err
		}
		out[column] = values
	}
	return out, nil
}

func cleanText(value any) string {
	text := strings.TrimSpace(fmt.Sprint(value))
	if text == "<nil>" {
		return ""
	}
	return text
}

func firstArg(args map[string]any, names ...string) any {
	for _, name := range names {
		if value, ok := args[name]; ok && value != nil && fmt.Sprint(value) != "" {
			return value
		}
	}
	return ""
}

func stringSlice(value any) []string {
	switch v := value.(type) {
	case []string:
		return append([]string{}, v...)
	case []any:
		var out []string
		for _, item := range v {
			text := strings.TrimSpace(fmt.Sprint(item))
			if text != "" && text != "<nil>" {
				out = append(out, text)
			}
		}
		return out
	default:
		return nil
	}
}

func floatSeries(value any) ([]float64, error) {
	switch v := value.(type) {
	case []float64:
		return append([]float64{}, v...), nil
	case []any:
		out := make([]float64, 0, len(v))
		for i, item := range v {
			n, err := strconv.ParseFloat(fmt.Sprint(item), 64)
			if err != nil {
				return nil, fmt.Errorf("item %d is not a number", i+1)
			}
			out = append(out, n)
		}
		return out, nil
	default:
		return nil, fmt.Errorf("values must be a list of numbers")
	}
}
