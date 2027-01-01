package engine

import (
	"context"

	"github.com/idristarwala/agent-factory/internal/discovery"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

type detectedPattern = discovery.Pattern
type DiscoveryQueryPlan = discovery.DiscoveryQueryPlan
type discoverySQLSchema = discovery.SQLSchema

const (
	discoveryKindClaim     = "slice_claim"
	discoveryPathLoop      = "hypothesis_loop"
	discoveryPathToolScan  = "tool_scan"
	discoveryPathRepair    = "repair_retry"
	discoveryPathFallback  = "pack_detector"
	discoveryPathModelPlan = "model_plan"
	eventOverReason        = discovery.EventOverReason
)

type factoryDiscoveryHost struct{ f *Factory }

func (h factoryDiscoveryHost) WorkerProvider() providers.Provider {
	if h.f == nil {
		return nil
	}
	if h.f.Provider != nil {
		return h.f.Provider
	}
	return h.f.workerProvider()
}

func (h factoryDiscoveryHost) StewardProvider() providers.Provider {
	if h.f == nil {
		return nil
	}
	return h.f.ProviderFor(providers.RoleSteward)
}

func (h factoryDiscoveryHost) DiscoveryTools(d model.Domain) []discovery.Tool {
	if h.f == nil {
		return nil
	}
	registered := h.f.discoveryRegistryTools(d)
	out := make([]discovery.Tool, 0, len(registered))
	for _, tool := range registered {
		out = append(out, discovery.Tool{Name: tool.Name, Description: tool.Description, InputSchema: tool.InputSchema})
	}
	return out
}

func (h factoryDiscoveryHost) CallDiscoveryTool(d model.Domain, name string, args map[string]any) (any, error) {
	return h.f.callDiscoveryRegistryTool(d, name, args)
}

func (h factoryDiscoveryHost) ActiveRuleStatements(domainID string) []string {
	if h.f == nil {
		return nil
	}
	return h.f.activeRuleStatements(domainID)
}

func (h factoryDiscoveryHost) RecordEvent(kind string, payload map[string]any) {
	if h.f == nil {
		return
	}
	h.f.event(kind, payload)
}

func (f *Factory) discoveryLoop() *discovery.Loop {
	return &discovery.Loop{Host: factoryDiscoveryHost{f: f}}
}

func discoveryRequest(req InvestigationRequest) discovery.Request {
	return discovery.Request{
		Question:    req.Question,
		GroupBy:     append([]string{}, req.GroupBy...),
		Measures:    append([]string{}, req.Measures...),
		PartitionBy: append([]string{}, req.PartitionBy...),
	}
}

func (f *Factory) discoveryRegistryTools(d model.Domain) []registeredTool {
	tools := append([]registeredTool{}, f.patternBuiltinTools()...)
	tools = append(tools, f.compareRecordsTool())
	if forecastToolsEnabled(d) {
		tools = append(tools, f.domainForecastTools(d)...)
	}
	return tools
}

func (f *Factory) discoveryToolDefs(d model.Domain) []providers.ToolDef {
	registered := f.discoveryRegistryTools(d)
	out := make([]providers.ToolDef, 0, len(registered))
	for _, tool := range registered {
		out = append(out, providers.ToolDef{Type: "function", Function: providers.ToolFunction{Name: tool.Name, Description: tool.Description, Parameters: tool.InputSchema}})
	}
	return out
}

func (f *Factory) callDiscoveryRegistryTool(d model.Domain, name string, args map[string]any) (any, error) {
	if got, handled, err := f.handlePatternTool(name, args); handled {
		return got, err
	}
	if got, handled, err := f.handleCompareRecordsTool(name, args); handled {
		return got, err
	}
	if _, offered := findTool(f.domainForecastTools(d), name); offered {
		args = f.applyOutcomeForecastPolicy(d, args)
		got, _, err := f.handleForecastTool(name, args)
		return got, err
	}
	return nil, errUnknownDiscoveryTool(name)
}

func errUnknownDiscoveryTool(name string) error {
	return &discoveryToolError{name: name}
}

type discoveryToolError struct{ name string }

func (e *discoveryToolError) Error() string { return "unknown discovery tool " + e.name }

// RunDiscoverySpecialist runs a bounded tool-using hypothesis loop, verifies
// slice-level findings, and falls back to the pack detector only as a recorded
// safety net. Invalid, empty, truncated, or nested plans stay inside the loop.
func (f *Factory) RunDiscoverySpecialist(ctx context.Context, d model.Domain, req InvestigationRequest, records []map[string]any, partition string) (DiscoveryQueryPlan, []detectedPattern, error) {
	return f.discoveryLoop().RunDiscoverySpecialist(ctx, d, discoveryRequest(req), records, partition)
}

func (f *Factory) executeDiscoveryPlan(ctx context.Context, plan DiscoveryQueryPlan, d model.Domain, req InvestigationRequest, records []map[string]any) ([]detectedPattern, error) {
	return f.discoveryLoop().ExecuteDiscoveryPlan(ctx, plan, d, discoveryRequest(req), records)
}

func (f *Factory) replicateDiscoveryHoldout(plan DiscoveryQueryPlan, cand detectedPattern, holdout []map[string]any, d model.Domain, req InvestigationRequest) (bool, detectedPattern, error) {
	return f.discoveryLoop().ReplicateDiscoveryHoldout(plan, cand, holdout, d, discoveryRequest(req))
}

func (f *Factory) addPackDetectorFindings(ctx context.Context, d model.Domain, req InvestigationRequest, records []map[string]any, have []detectedPattern, measure string, keys []string) []detectedPattern {
	return f.discoveryLoop().AddPackDetectorFindings(ctx, d, discoveryRequest(req), records, have, measure, keys)
}

func detectRecords(records []map[string]any, vocab model.PatternVocab) []detectedPattern {
	return discovery.DetectRecords(records, vocab)
}
func detectCompared(records []map[string]any) []detectedPattern {
	return discovery.DetectCompared(records)
}
func detectDeclared(records []map[string]any, vocab model.PatternVocab) []detectedPattern {
	return discovery.DetectDeclared(records, vocab)
}
func holdoutEffectAgrees(p detectedPattern, holdout []map[string]any) bool {
	return discovery.HoldoutEffectAgrees(p, holdout)
}
func inferCategoricalKeys(records []map[string]any) []string {
	return discovery.InferCategoricalKeys(records)
}
func endedEvent(hit detectedPattern, records []map[string]any, measure string, timeFields ...string) bool {
	return discovery.EndedEvent(hit, records, measure, timeFields...)
}
func discoveryFindingSource(path string) string { return discovery.DiscoveryFindingSource(path) }
func sameMeasureRows(a, b detectedPattern, records []map[string]any, measure string) bool {
	return discovery.SameMeasureRows(a, b, records, measure)
}
func firstPresentMeasure(records []map[string]any, names ...string) string {
	return discovery.FirstPresentMeasure(records, names...)
}
func seriesStampAt(records []map[string]any, measure string, index int) string {
	return discovery.SeriesStampAt(records, measure, index)
}
func seriesFromRecords(records []map[string]any, measure string) []float64 {
	return discovery.SeriesFromRecords(records, measure)
}
func verifyDiscoveryFindings(found []detectedPattern, records []map[string]any, plan DiscoveryQueryPlan) []detectedPattern {
	return discovery.VerifyDiscoveryFindings(found, records, plan)
}
func discoveryEffectPasses(hit detectedPattern, records []map[string]any, measure string) bool {
	return discovery.DiscoveryEffectPasses(hit, records, measure)
}
func splitMeasure(hit detectedPattern, records []map[string]any, measure string) ([]float64, []float64) {
	return discovery.SplitMeasure(hit, records, measure)
}
func planHasQuery(plan DiscoveryQueryPlan) bool { return discovery.PlanHasQuery(plan) }
func parseDiscoveryPlan(resp providers.Response, fallback DiscoveryQueryPlan) DiscoveryQueryPlan {
	return discovery.ParseDiscoveryPlan(resp, fallback)
}
func planHasFields(src map[string]any) bool             { return discovery.PlanHasFields(src) }
func discoveryPlanKind(plan DiscoveryQueryPlan) string  { return discovery.DiscoveryPlanKind(plan) }
func discoveryPlanQuery(plan DiscoveryQueryPlan) string { return discovery.DiscoveryPlanQuery(plan) }
func candidateQueryPlan(cand detectedPattern, keys []string) DiscoveryQueryPlan {
	return discovery.CandidateQueryPlan(cand, keys)
}
func parseDiscoveryFindings(raw any, plan DiscoveryQueryPlan) []detectedPattern {
	return discovery.ParseDiscoveryFindings(raw, plan)
}
func scoreDiscoveryFindings(found []detectedPattern, records []map[string]any, plan DiscoveryQueryPlan) []detectedPattern {
	return discovery.ScoreDiscoveryFindings(found, records, plan)
}
func discoverySlicePValue(hit detectedPattern, records []map[string]any, measure string, timeFields ...string) float64 {
	return discovery.DiscoverySlicePValue(hit, records, measure, timeFields...)
}
func extremeSharePValue(in, rest []float64) float64 { return discovery.ExtremeSharePValue(in, rest) }
func sliceMatches(slice map[string]any, rec map[string]any) bool {
	return discovery.SliceMatches(slice, rec)
}
func executeDiscoverySQL(query string, records []map[string]any, maxRows int) ([]map[string]any, error) {
	return discovery.ExecuteDiscoverySQL(query, records, maxRows)
}
func executeDiscoverySQLSchema(query string, records []map[string]any, maxRows int, schema discoverySQLSchema) ([]map[string]any, error) {
	return discovery.ExecuteDiscoverySQLSchema(query, records, maxRows, schema)
}
func holdoutSupportsSlice(cand detectedPattern, holdout []map[string]any) bool {
	return discovery.HoldoutSupportsSlice(cand, holdout)
}
func holdoutSupportsQuery(cand detectedPattern, found []detectedPattern, holdout []map[string]any) bool {
	return discovery.HoldoutSupportsQuery(cand, found, holdout)
}
func discoverySQLAliases(records []map[string]any) map[string]string {
	return discovery.DiscoverySQLAliases(records)
}
func discoverySQLSchemaFrom(records []map[string]any) (discoverySQLSchema, error) {
	return discovery.SQLSchemaFrom(records)
}
func casesToDiscoveryRecords(cases []model.Case) []map[string]any {
	return discovery.CasesToDiscoveryRecords(cases)
}
func profileDiscoveryTables(records []map[string]any, timeFields []string) []discoveryTable {
	return discovery.ProfileDiscoveryTables(records, timeFields)
}
func scanDiscoverySignals(tables []discoveryTable) []discoverySignal {
	return discovery.ScanDiscoverySignals(tables)
}
func seriesChangeTest(hit detectedPattern, records []map[string]any, measure string, timeFields ...string) (float64, float64) {
	return discovery.SeriesChangeTest(hit, records, measure, timeFields...)
}
func dropRedundantSlices(found []detectedPattern, records []map[string]any, fallbackMeasure string, timeFields ...string) []detectedPattern {
	return discovery.DropRedundantSlices(found, records, fallbackMeasure, timeFields...)
}

type discoveryTable = discovery.DiscoveryTable
type discoverySignal = discovery.DiscoverySignal
