package engine

import (
	"context"

	"github.com/idristarwala/agent-factory/internal/codemode"
	"github.com/idristarwala/agent-factory/internal/discovery"
	"github.com/idristarwala/agent-factory/internal/forecast"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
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

type factoryDiscoveryHost struct {
	f *Factory
	// outside is nil for a run that may not use MCP tools.
	outside *outsideTools
}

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
		out = append(out, discovery.Tool{Name: tool.Name, Description: tool.Description, InputSchema: tool.InputSchema, Remote: tool.Name == forecast.ToolForecastTSFM})
	}
	if h.outside != nil {
		for _, tool := range h.outside.Tools() {
			out = append(out, discovery.Tool{Name: tool.Name, Description: tool.Description, InputSchema: tool.InputSchema, Outside: true})
		}
	}
	return out
}

func (h factoryDiscoveryHost) CallDiscoveryTool(d model.Domain, name string, args map[string]any) (any, error) {
	if h.outside != nil && h.outside.offers(name) {
		return h.outside.forLoop(name, args)
	}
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

func (h factoryDiscoveryHost) TextEmbedder() codemode.TextEmbedder {
	if h.f == nil {
		return nil
	}
	return h.f.codeModeEmbedder()
}

func (f *Factory) codeModeEmbedder() codemode.TextEmbedder {
	if f == nil || f.Embedder == nil {
		return nil
	}
	emb := f.Embedder
	return func(ctx context.Context, texts []string) ([][]float64, error) {
		out := make([][]float64, len(texts))
		for i, text := range texts {
			if ctx != nil && ctx.Err() != nil {
				return nil, ctx.Err()
			}
			vec, err := emb.Embed(text)
			if err != nil {
				return nil, err
			}
			out[i] = vec
		}
		return out, nil
	}
}

type discoveryLoopKey struct{}

func (f *Factory) discoveryLoopFrom(ctx context.Context) (*discovery.Loop, func()) {
	if ctx != nil {
		if loop, ok := ctx.Value(discoveryLoopKey{}).(*discovery.Loop); ok && loop != nil {
			return loop, func() {}
		}
	}
	loop := &discovery.Loop{Host: factoryDiscoveryHost{f: f}}
	return loop, loop.CloseCatalogs
}

func (f *Factory) retainDiscoveryCatalogs(ctx context.Context) (context.Context, func()) {
	if ctx == nil {
		ctx = context.Background()
	}
	if loop, ok := ctx.Value(discoveryLoopKey{}).(*discovery.Loop); ok && loop != nil {
		return ctx, func() {}
	}
	loop := &discovery.Loop{Host: factoryDiscoveryHost{f: f}, RetainCatalogs: true}
	return context.WithValue(ctx, discoveryLoopKey{}, loop), loop.CloseCatalogs
}

func (f *Factory) investigationLoop(id string) *discovery.Loop {
	if f == nil || id == "" {
		return nil
	}
	f.investMu.Lock()
	defer f.investMu.Unlock()
	if f.investLoops == nil {
		return nil
	}
	return f.investLoops[id]
}

func (f *Factory) dropInvestigationLoop(id string) {
	if f == nil {
		return
	}
	f.investMu.Lock()
	defer f.investMu.Unlock()
	delete(f.investLoops, id)
}

func discoveryRequest(req InvestigationRequest) discovery.Request {
	return discovery.Request{
		Question:        req.Question,
		GroupBy:         append([]string{}, req.GroupBy...),
		Measures:        append([]string{}, req.Measures...),
		PartitionBy:     append([]string{}, req.PartitionBy...),
		MaxCostUSD:      req.MaxCostUSD,
		MaxTokens:       req.MaxTokens,
		InvestigationID: req.InvestigationID,
		MemoryScope:     req.MemoryScope,
		CleanMemory:     req.CleanMemory,
		Budget:          req.Budget,
		Temperature:     req.Temperature,
		TemperatureSet:  req.Temperature != nil,
		Seed:            req.ModelSeed,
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
	dreq := discoveryRequest(req)
	dreq.UnitCosts = d.UnitCosts
	dreq.Memory = f.loadDiscoveryMemory(d.ID, req)
	dreq.Budget = f.bindDiscoveryBudget(d, req)
	loop, done := f.discoveryLoopFrom(ctx)
	defer done()
	plan, found, err := loop.RunDiscoverySpecialist(ctx, d, dreq, records, partition)
	f.persistDiscoveryOutcome(d, req, plan, found)
	return plan, found, err
}

func (f *Factory) executeDiscoveryPlan(ctx context.Context, plan DiscoveryQueryPlan, d model.Domain, req InvestigationRequest, records []map[string]any) ([]detectedPattern, error) {
	loop, done := f.discoveryLoopFrom(ctx)
	defer done()
	return loop.ExecuteDiscoveryPlan(ctx, plan, d, discoveryRequest(req), records)
}

func (f *Factory) replicateDiscoveryHoldout(ctx context.Context, plan DiscoveryQueryPlan, cand detectedPattern, holdout []map[string]any, d model.Domain, req InvestigationRequest) (bool, detectedPattern, error) {
	loop, done := f.discoveryLoopFrom(ctx)
	defer done()
	return loop.ReplicateDiscoveryHoldout(obs.WithoutContent(ctx), plan, cand, holdout, d, discoveryRequest(req))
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
func discoveryFindingSource(path string) string { return discovery.DiscoveryFindingSource(path) }
func verifyDiscoveryFindings(found []detectedPattern, records []map[string]any, plan DiscoveryQueryPlan) []detectedPattern {
	return discovery.VerifyDiscoveryFindings(found, records, plan)
}
func discoveryEffectPasses(hit detectedPattern, records []map[string]any, measure string) bool {
	return discovery.DiscoveryEffectPasses(hit, records, measure)
}
func planHasQuery(plan DiscoveryQueryPlan) bool { return discovery.PlanHasQuery(plan) }
func discoveryPlanQuery(plan DiscoveryQueryPlan) string {
	return discovery.DiscoveryPlanQuery(plan)
}
func candidateQueryPlan(cand detectedPattern, keys []string) DiscoveryQueryPlan {
	return discovery.CandidateQueryPlan(cand, keys)
}
func sliceMatches(slice map[string]any, rec map[string]any) bool {
	return discovery.SliceMatches(slice, rec)
}
func holdoutSupportsSlice(cand detectedPattern, holdout []map[string]any) bool {
	return discovery.HoldoutSupportsSlice(cand, holdout)
}
func meanDifferenceEffect(cand detectedPattern, records []map[string]any) float64 {
	return discovery.MeanDifferenceEffect(cand, records)
}
func fillShiftLevels(cand *detectedPattern, records []map[string]any, measure string) {
	discovery.FillShiftLevels(cand, records, measure)
}
func holdoutSupportsQuery(cand detectedPattern, found []detectedPattern, holdout []map[string]any) bool {
	return discovery.HoldoutSupportsQuery(cand, found, holdout)
}
func discoverySQLSchemaFrom(records []map[string]any) (discoverySQLSchema, error) {
	return discovery.SQLSchemaFrom(records)
}
func casesToDiscoveryRecords(cases []model.Case) []map[string]any {
	return discovery.CasesToDiscoveryRecords(cases)
}
