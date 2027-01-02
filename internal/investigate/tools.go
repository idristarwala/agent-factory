package investigate

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/idristarwala/agent-factory/internal/causal"
	"github.com/idristarwala/agent-factory/internal/discovery"
	"github.com/idristarwala/agent-factory/internal/economics"
	"github.com/idristarwala/agent-factory/internal/rca"
	"github.com/idristarwala/agent-factory/internal/timeseries"
	"github.com/idristarwala/agent-factory/internal/worklimit"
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
	ToolEstimateImpact     = "estimate_impact"
	ToolListTables         = "list_tables"
)

// ToolNames are the investigation tools a steward may grant.
func ToolNames() []string {
	names := []string{
		ToolQuerySQL, ToolRunScript, ToolCompareRecords, ToolScoreAnomalies,
		ToolDetectChangepoints, ToolDiscoverCausal, ToolEstimateCausal, ToolLocalizeRCA, ToolEstimateImpact,
	}
	return append(append(names, analysisToolNames...), catalogToolNames...)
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
	tools := []Tool{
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
		{ToolEstimateImpact, "Estimate what a finding is worth in money, with a 95% interval, from the prices, costs, and margins in the tables. A loss is negative. When an input is missing the answer says which one, and the impact is unknown, not zero. Give rates only for values someone told you.", map[string]any{
			"type": "object", "properties": map[string]any{
				"table": text, "measure": text, "slice": map[string]any{"type": "object"},
				"compare_with": map[string]any{"type": "string", "enum": []any{"others", "past"}}, "onset": text,
				"columns": map[string]any{"type": "object"}, "rates": map[string]any{"type": "object"}, "currency": text,
			}, "required": []any{"measure", "slice"},
		}},
	}
	return append(append(tools, analysisTools()...), catalogTools()...)
}

// Session binds one dataset, budget, and limits for tool calls.
type Session struct {
	Data     Dataset
	Budget   *Budget
	Limits   Limits
	Granted  []string
	Canaries []string
	Spend    Spend
	// Catalog knows the sources beyond Data. Without one only the tables are listed.
	Catalog Catalog
	// Temperature and Seed fix the sampling, for runs that must be repeatable.
	Temperature *float64
	Seed        int64
	// Guidance is the SKILL.md of the domain pack.
	Guidance string
	// Outside holds the MCP tools this agent may use. It is nil when there are none.
	Outside OutsideTools
	// Own holds this agent's own limits, inside those of Budget and Spend. A zero
	// sets no limit of its own.
	Own AgentLimits
}

// AgentLimits end one agent's work while the run goes on with the next agent.
type AgentLimits struct {
	Turns   int
	Reached func(tokens int, costUSD, seconds float64) string
}

// Spend reserves cost before a model call and records the actual cost after.
// AfterCall returns the cost that should be recorded on the run.
type Spend interface {
	BeforeCall(estimateTokens int) error
	AfterCall(tokens int, cost float64) (float64, error)
}

// Call runs one investigation tool. Every call is charged to the budget first.
func (s *Session) Call(ctx context.Context, name string, args map[string]any) (any, error) {
	if s == nil || s.Data == nil {
		return nil, fmt.Errorf("investigation dataset is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	outside := s.Outside != nil && !IsTool(name)
	if !outside {
		if err := s.allow(name); err != nil {
			return nil, err
		}
	}
	if err := s.Budget.Charge(); err != nil {
		return nil, err
	}
	if args == nil {
		args = map[string]any{}
	}
	if outside {
		got, err := s.callOutside(ctx, name, args)
		if err != nil {
			return nil, err
		}
		return got, nil
	}
	lim := s.Limits.withDefaults()
	var (
		got any
		err error
	)
	switch name {
	case ToolListTables:
		got = schemaOf(s.Data)
	case ToolQuerySQL:
		query := strings.TrimSpace(fmt.Sprint(firstArg(args, "query", "sql")))
		if query == "" || query == "<nil>" {
			return nil, fmt.Errorf("query is required")
		}
		got, err = s.Data.Query(ctx, query, lim)
	case ToolRunScript:
		got, err = s.runScript(ctx, fmt.Sprint(args["script"]), lim)
	case ToolCompareRecords:
		got, err = s.compare(args)
	case ToolScoreAnomalies:
		values, err := s.series(args)
		if err != nil {
			return nil, err
		}
		if err := checkSeriesWork(name, len(values)); err != nil {
			return nil, err
		}
		got = timeseries.ScoreAnomalies(values, nil, 3.5).ScoreMap()
	case ToolDetectChangepoints:
		values, err := s.series(args)
		if err != nil {
			return nil, err
		}
		method := strings.TrimSpace(fmt.Sprint(args["method"]))
		if method == "" || method == "<nil>" {
			method = "both"
		}
		if err := checkSeriesWork(name, len(values)); err != nil {
			return nil, err
		}
		cps := timeseries.DetectChangepoints(values, method, 0)
		rows := make([]map[string]any, 0, len(cps))
		for _, cp := range cps {
			rows = append(rows, map[string]any{"index": cp.Index, "score": cp.Score, "kind": cp.Kind, "method": cp.Method})
		}
		got = map[string]any{"change_points": rows, "method": method, "n": len(values)}
	case ToolDiscoverCausal:
		series, err := s.namedSeries(args)
		if err != nil {
			return nil, err
		}
		graph, err := causal.DiscoverGraph(series, 3, 0.05)
		if err != nil {
			return nil, err
		}
		got = graph
	case ToolEstimateCausal:
		series, err := s.namedSeries(args)
		if err != nil {
			return nil, err
		}
		got, err = causal.EstimateEffect(series, strings.TrimSpace(fmt.Sprint(args["treatment"])), strings.TrimSpace(fmt.Sprint(args["outcome"])), nil)
	case ToolLocalizeRCA:
		got, err = s.localize(args)
	case ToolEstimateImpact:
		got, err = s.impact(args)
	case ToolListSources:
		got, err = s.sources()
	case ToolSchemaCatalog:
		got, err = s.schemaCatalog(args)
	case ToolRequestData:
		got, err = s.requestData(args)
	case ToolProposeChange:
		got, err = s.proposeChange(ctx, args, lim)
	default:
		var handled bool
		if got, handled, err = s.analyze(ctx, name, args, lim); !handled {
			return nil, fmt.Errorf("unknown investigation tool %s", name)
		}
	}
	if err != nil {
		return nil, err
	}
	return got, nil
}

func checkSeriesWork(tool string, points int) error {
	lim, err := worklimit.Load()
	if err != nil {
		return err
	}
	return lim.CheckOperations(tool, worklimit.ChangepointOps(points))
}

func (s *Session) allow(name string) error {
	if name == ToolListTables {
		return nil
	}
	if len(s.Granted) == 0 {
		if IsTool(name) {
			return nil
		}
		return fmt.Errorf("unknown investigation tool %s", name)
	}
	for _, granted := range s.Granted {
		if granted == name {
			return nil
		}
	}
	return fmt.Errorf("tool %q was not granted to this investigation", name)
}

func (s *Session) allowedTools() []string {
	if len(s.Granted) == 0 {
		return append(ToolNames(), ToolListTables)
	}
	out := []string{ToolListTables}
	for _, name := range s.Granted {
		if name != ToolListTables && IsTool(name) {
			out = append(out, name)
		}
	}
	return out
}

func schemaOf(data Dataset) []map[string]any {
	if data == nil {
		return nil
	}
	if records, ok := data.(*CurrentRecords); ok {
		return records.Schema()
	}
	var out []map[string]any
	hidden := data.HiddenColumns()
	for _, table := range data.Tables() {
		row := map[string]any{"name": table.Name, "columns": table.Columns, "rows": len(table.Rows)}
		if len(hidden) > 0 {
			row["hidden_columns"] = hidden
		}
		out = append(out, row)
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
		Valuer: economics.NewTableValuer(s.tablesByName(), economics.Economics{}),
	})
}

func (s *Session) tablesByName() map[string][]map[string]any {
	out := map[string][]map[string]any{}
	for _, table := range s.Data.Tables() {
		out[table.Name] = table.Rows
	}
	return out
}

// impact values the difference between one slice and the other rows, or its own
// past. It reads only the tables this run may read.
func (s *Session) impact(args map[string]any) (any, error) {
	rows, err := s.tableRows(args)
	if err != nil {
		return nil, err
	}
	measure := cleanText(args["measure"])
	slice, _ := args["slice"].(map[string]any)
	if measure == "" || len(slice) == 0 {
		return nil, fmt.Errorf("measure and slice are required")
	}
	econ := economics.Economics{Currency: cleanText(args["currency"]), Columns: map[string]string{}, Rates: map[string]float64{}}
	if columns, ok := args["columns"].(map[string]any); ok {
		for role, column := range columns {
			econ.Columns[role] = cleanText(column)
		}
	}
	if rates, ok := args["rates"].(map[string]any); ok {
		for role, raw := range rates {
			rate, ok := discovery.Number(raw)
			if !ok {
				return nil, fmt.Errorf("the rate for %s is not a number", role)
			}
			econ.Rates[role] = rate
		}
	}
	if err := econ.Validate(); err != nil {
		return nil, err
	}
	hit := discovery.Pattern{Slice: slice, Measure: measure, Onset: cleanText(args["onset"]), LevelShift: strings.EqualFold(cleanText(args["compare_with"]), "past")}
	return discovery.FindingImpact(hit, rows, economics.NewTableValuer(s.tablesByName(), econ), measure, nil), nil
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
	return numericColumn(rows, column)
}

func numericColumn(rows []map[string]any, column string) ([]float64, error) {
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
