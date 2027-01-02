package discovery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/codemode"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/providers"
)

const diminishingReturnsTurns = 2

const (
	discoveryLoopMaxTurns  = 4
	discoveryLoopMaxTools  = 32
	discoveryFindingCap    = 8
	discoveryGenericCap    = 3
	discoveryLoopPurpose   = discoverySpecialistPurpose
	discoveryCriticPurpose = "discovery_critic"
	discoveryPathLoop      = "hypothesis_loop"
	discoveryPathToolScan  = "tool_scan"
	discoveryPathRepair    = "repair_retry"
	discoveryPathFallback  = "pack_detector"
	discoveryPathModelPlan = "model_plan"
)

// discoveryKindClaim marks a slice the model named without a query. The engine
// tests the slice itself, on the discovery rows and again on the holdout rows.
const discoveryKindClaim = "slice_claim"

type discoveryLedgerEntry struct {
	Hypothesis string
	Slice      map[string]any
	Mechanism  string
	Status     string
	PValue     float64
	Effect     float64
	Support    int
	Path       string
	Round      int
}

func (l *Loop) runDiscoveryHypothesisLoop(ctx context.Context, d model.Domain, req Request, records []map[string]any, partition string) (DiscoveryQueryPlan, []Pattern, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if l != nil && !l.RetainCatalogs {
		defer l.CloseCatalogs()
	}
	keys := discoverySliceKeys(d, req, records)
	measure := inferMeasure(req, records, d.PatternVocab)
	plan := DiscoveryQueryPlan{SliceKeys: keys, Measure: measure, Kind: "starlark", Path: discoveryPathLoop, TimeFields: d.PatternVocab.TimeFields}
	ledger := []discoveryLedgerEntry{}
	scanFindings, scanNotes := l.scanDiscoveryTools(ctx, d, req, records, keys, measure)
	for _, hit := range scanFindings {
		hit.Path = discoveryPathToolScan
		ledger = append(ledger, ledgerFromPattern(hit, "tested", 0))
	}

	tables := profileDiscoveryTables(records, d.PatternVocab.TimeFields)
	signals := scanDiscoverySignals(tables)

	var lastErr error
	modelFindings := []Pattern{}
	turns := 0
	providerFailed := false
	var traced obs.Series
	defer traced.End()
	staleTurns := 0
	traces := []HypothesisTrace{}
	var callLatency int64
	for turn := 1; turn <= discoveryLoopMaxTurns; turn++ {
		if stopped, reason := req.Budget.Stopped(); stopped {
			plan.StopReason = "budget_exhausted"
			if reason != "" {
				plan.Fallback = reason
			}
			break
		}
		turns = turn
		ctx := traced.Next(ctx, "discovery.turn", obs.WithAttrs("agent_factory.turn", turn))
		beforeCost, beforeTokens := 0.0, 0
		if req.Budget != nil {
			beforeCost, beforeTokens = req.Budget.SpentCost(), req.Budget.SpentTokens()
		}
		started := time.Now()
		resp, callErr := l.promptDiscoveryLoop(ctx, d, req, records, partition, turn, scanNotes, tables, signals, ledger, lastErr)
		callLatency = time.Since(started).Milliseconds()
		callCost, callTokens := 0.0, 0
		if req.Budget != nil {
			callCost = req.Budget.SpentCost() - beforeCost
			callTokens = req.Budget.SpentTokens() - beforeTokens
			if callCost < 0 {
				callCost = 0
			}
			if callTokens < 0 {
				callTokens = 0
			}
		}
		turnTraceStart := len(traces)
		if callErr != nil {
			lastErr = callErr
			if errors.Is(callErr, ErrBudgetExhausted) {
				plan.StopReason = "budget_exhausted"
				plan.Fallback = "budget_exhausted"
				traced.Span().Set("agent_factory.stop_reason", "budget_exhausted")
				break
			}
			providerFailed = true
			traced.Span().FailErr(callErr)
			l.recordDiscoveryRecovery(d.ID, partition, DiscoveryQueryPlan{Recovery: "provider_error", OriginalError: callErr.Error(), Path: discoveryPathLoop, Fallback: "provider_error"})
			if len(modelFindings) > 0 {
				break
			}
			if strings.Contains(strings.ToLower(callErr.Error()), "unavailable") {
				plan.Turns = turn
				plan.Path = discoveryPathLoop
				plan.Fallback = "provider_error"
				plan.OriginalError = callErr.Error()
				return plan, nil, callErr
			}
			continue
		}
		if calls := allowedDiscoveryToolCalls(l.discoveryToolDefs(d), resp.ToolCalls); len(calls) > 0 {
			toolFindings, notes := l.executeDiscoveryToolCalls(ctx, d, req, records, keys, measure, calls)
			scanNotes = append(scanNotes, notes...)
			for _, hit := range toolFindings {
				hit.Path = discoveryPathLoop
				modelFindings = append(modelFindings, hit)
				ledger = append(ledger, ledgerFromPattern(hit, "tested", turn))
			}
		}
		parsed := parseDiscoveryPlan(resp, DiscoveryQueryPlan{SliceKeys: keys, Measure: measure, TimeFields: d.PatternVocab.TimeFields})
		found, tried, turnErr := l.runDiscoveryTurn(ctx, parsed, resp, d, req, records)
		l.recordDiscoveryPlan(d.ID, partition, turn, parsed, found, turnErr)
		traced.Span().Set("agent_factory.findings.count", len(found))
		traced.Span().Set("agent_factory.discovery.tested", tried)
		traced.Span().FailErr(turnErr)
		if !tried {
			if len(allowedDiscoveryToolCalls(l.discoveryToolDefs(d), resp.ToolCalls)) > 0 {
				continue
			}
			if plan.Turns > 0 {
				// The model has nothing to add to what it already found.
				break
			}
			reason := emptyPlanReason(resp)
			lastErr = fmt.Errorf("%s", reason)
			l.recordDiscoveryRecovery(d.ID, partition, DiscoveryQueryPlan{Recovery: reason, OriginalError: reason, Path: discoveryPathLoop, Fallback: reason})
			continue
		}
		path := discoveryPathModelPlan
		switch {
		case strings.TrimSpace(parsed.Starlark) == packDiscoveryStarlark():
			path = discoveryPathFallback
		case plan.Turns > 0:
			path = discoveryPathLoop
		case turn > 1:
			path = discoveryPathRepair
		}
		fresh := 0
		for _, hit := range filterDiscoveryFindings(found, records, parsed) {
			known := false
			for _, old := range modelFindings {
				if fmt.Sprint(old.Slice) != fmt.Sprint(hit.Slice) {
					continue
				}
				// One change in one series gets one name.
				sameChange := old.LevelShift && hit.LevelShift && old.Measure == hit.Measure && changeKind(old.Mechanism) == changeKind(hit.Mechanism)
				known = known || old.Mechanism == hit.Mechanism || sameChange
			}
			if known {
				continue
			}
			if hit.PValue > learning.DefaultAlpha || !DiscoveryEffectPasses(hit, records, first(hit.Measure, parsed.Measure)) {
				ledger = append(ledger, ledgerFromPattern(hit, "rejected", turn))
				traces = append(traces, hypothesisTrace(d.ID, req, partition, hit, parsed, turn, callCost, callTokens, callLatency, "rejected"))
				continue
			}
			hit.Path = path
			modelFindings = append(modelFindings, hit)
			ledger = append(ledger, ledgerFromPattern(hit, "supported", turn))
			traces = append(traces, hypothesisTrace(d.ID, req, partition, hit, parsed, turn, callCost, callTokens, callLatency, "supported"))
			fresh++
		}
		shareTurnSpend(traces[turnTraceStart:], callCost, callTokens)
		if fresh == 0 {
			staleTurns++
			if staleTurns >= diminishingReturnsTurns {
				plan.StopReason = "diminishing_returns"
				plan.Turns = turn
				break
			}
			if plan.Turns > 0 {
				break
			}
			lastErr = turnErr
			if lastErr == nil {
				lastErr = fmt.Errorf("plan confirmed nothing")
				l.recordDiscoveryRecovery(d.ID, partition, DiscoveryQueryPlan{Kind: parsed.Kind, Recovery: "empty_findings", OriginalError: lastErr.Error(), Path: discoveryPathLoop, Fallback: "empty_findings"})
			}
			continue
		}
		staleTurns = 0
		if plan.Turns == 0 {
			plan = parsed
			plan.Kind = discoveryPlanKind(parsed)
			if !PlanHasQuery(parsed) {
				plan.Kind = modelFindings[len(modelFindings)-1].QueryKind
			}
			plan.Path = path
			if turn > 1 {
				plan.Recovered = true
				plan.Recovery = path
				if lastErr != nil {
					plan.OriginalError = lastErr.Error()
				}
			}
		}
		plan.Turns = turn
		lastErr = turnErr
		if turnErr == nil {
			// Every part of the answer ran. Asking again only invites weaker guesses.
			break
		}
	}
	traced.End()
	modelWorked := plan.Turns > 0

	combined := append([]Pattern{}, scanFindings...)
	combined = append(combined, modelFindings...)
	combined = filterDiscoveryFindings(combined, records, plan)
	combined = l.criticDiscoveryFindings(ctx, d, req, combined, scanNotes, signals)
	if modelWorked && plan.Path != discoveryPathFallback || !modelWorked && len(combined) > 0 {
		// The detector is the safety net for what the model or the tools missed, not
		// only for a run that found nothing.
		combined = l.AddPackDetectorFindings(ctx, d, req, records, combined, measure, keys)
	}
	kept, rejected := verifyDiscoveryFindings(combined, records, plan)
	l.recordRejectedFindings(rejected)
	combined = kept
	if len(combined) > 0 {
		if plan.Path == "" {
			plan.Path = discoveryPathLoop
		}
		if len(modelFindings) == 0 && len(scanFindings) > 0 {
			plan.Path = discoveryPathToolScan
			if lastErr != nil {
				plan.Recovered = true
				plan.Recovery = discoveryPathToolScan
				plan.OriginalError = lastErr.Error()
				plan.Fallback = discoveryFallbackReason(lastErr)
				l.recordDiscoveryRecovery(d.ID, partition, plan)
			}
		}
		plan.Turns = turns
		stampFindingPath(combined, plan.Path)
		stampPlanSpend(&plan, req, traces)
		return plan, combined, nil
	}

	if plan.StopReason == "budget_exhausted" && len(modelFindings) > 0 {
		plan.Turns = turns
		stampFindingPath(modelFindings, plan.Path)
		stampPlanSpend(&plan, req, traces)
		return plan, modelFindings, nil
	}

	if providerFailed && lastErr != nil && strings.Contains(strings.ToLower(lastErr.Error()), "unavailable") {
		plan.Turns = turns
		plan.Path = discoveryPathLoop
		plan.Fallback = "provider_error"
		plan.OriginalError = lastErr.Error()
		stampPlanSpend(&plan, req, traces)
		return plan, nil, lastErr
	}

	fallback, found, ferr := l.fallbackPackDetector(ctx, d, req, records, partition, plan, lastErr)
	fallback.Turns = turns
	stampPlanSpend(&fallback, req, traces)
	return fallback, found, ferr
}

func stampPlanSpend(plan *DiscoveryQueryPlan, req Request, traces []HypothesisTrace) {
	if plan == nil {
		return
	}
	plan.Traces = append([]HypothesisTrace{}, traces...)
	if req.Budget != nil {
		plan.CostUSD = req.Budget.SpentCost()
		plan.TokensUsed = req.Budget.SpentTokens()
	}
}

func hypothesisTrace(domainID string, req Request, partition string, hit Pattern, plan DiscoveryQueryPlan, turn int, cost float64, tokens int, latency int64, verdict string) HypothesisTrace {
	queries := []string{}
	if q := strings.TrimSpace(hit.Query); q != "" {
		queries = append(queries, q)
	}
	if q := strings.TrimSpace(plan.SQL); q != "" {
		queries = append(queries, q)
	}
	if q := strings.TrimSpace(plan.Starlark); q != "" {
		queries = append(queries, q)
	}
	return HypothesisTrace{
		ID: ids.New("dtr"), DomainID: domainID, InvestigationID: req.InvestigationID,
		Hypothesis: hit.Mechanism + " " + fmt.Sprint(hit.Slice), Mechanism: hit.Mechanism,
		Measure: first(hit.Measure, plan.Measure), Slice: hit.Slice,
		Turn: turn, Partition: partition, CostUSD: cost, Tokens: tokens, LatencyMS: latency,
		Queries: uniqueNonEmpty(queries), Verdict: verdict,
	}
}

func shareTurnSpend(traces []HypothesisTrace, cost float64, tokens int) {
	if len(traces) == 0 {
		return
	}
	shareCost := cost / float64(len(traces))
	shareTokens := tokens / len(traces)
	for i := range traces {
		traces[i].CostUSD = shareCost
		traces[i].Tokens = shareTokens
	}
}

// runDiscoveryTurn tests everything one answer proposed: slices it named, event
// tests it filled in, and a query it wrote. One part that fails does not discard
// the others.
func (l *Loop) runDiscoveryTurn(ctx context.Context, plan DiscoveryQueryPlan, resp providers.Response, d model.Domain, req Request, records []map[string]any) ([]Pattern, bool, error) {
	found, errs := []Pattern{}, []string{}
	tried := false
	queries := []DiscoveryQueryPlan{}
	if src := discoveryResponseMap(resp); src != nil {
		if tests := parseDiscoveryTests(src["tests"]); len(tests) > 0 {
			script, err := discoveryTestScript(tests)
			if err != nil {
				errs = append(errs, err.Error())
			} else {
				queries = append(queries, DiscoveryQueryPlan{Kind: "starlark", Starlark: script, Measure: plan.Measure, SliceKeys: plan.SliceKeys})
			}
		}
	}
	if PlanHasQuery(plan) {
		queries = append(queries, plan)
	}
	for _, query := range queries {
		tried = true
		hits, err := l.ExecuteDiscoveryPlan(ctx, query, d, req, records)
		if err != nil {
			errs = append(errs, err.Error())
			continue
		}
		found = append(found, hits...)
	}
	if named := findingsFromModelResponse(resp, plan); hasSliceFindings(named) {
		tried = true
		for i := range named {
			named[i].QueryKind, named[i].Query = discoveryKindClaim, ""
		}
		// Queries come first. The same slice found by a query keeps the query, which
		// the holdout can repeat even when the event is over by then.
		found = append(found, scoreDiscoveryFindings(named, records, plan)...)
	}
	if len(errs) > 0 {
		return found, tried, fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return found, tried, nil
}

func discoveryResponseMap(resp providers.Response) map[string]any {
	src := resp.Parsed
	if src == nil {
		src = nestedPlanMap(resp.Text)
	}
	return unwrapDiscoveryPlan(src)
}

func (l *Loop) AddPackDetectorFindings(ctx context.Context, d model.Domain, req Request, records []map[string]any, have []Pattern, measure string, keys []string) []Pattern {
	if len(d.PatternVocab.Detectors) == 0 {
		return have
	}
	plan := DiscoveryQueryPlan{Kind: "starlark", Starlark: packDiscoveryStarlark(), Measure: measure, SliceKeys: keys, TimeFields: d.PatternVocab.TimeFields}
	found, err := l.ExecuteDiscoveryPlan(ctx, plan, d, req, records)
	if err != nil {
		return have
	}
	out := append([]Pattern{}, have...)
	for _, hit := range filterDiscoveryFindings(found, records, plan) {
		if hit.PValue > learning.DefaultAlpha || !DiscoveryEffectPasses(hit, records, first(hit.Measure, measure)) {
			// The final gates would reject it, so it must not replace anything.
			continue
		}
		hit.Path = discoveryPathFallback
		known := false
		for i, old := range out {
			if old.Mechanism != hit.Mechanism || fmt.Sprint(old.Slice) != fmt.Sprint(hit.Slice) {
				continue
			}
			known = true
			if old.QueryKind == discoveryKindClaim && !old.LevelShift && first(old.Measure, measure) == first(hit.Measure, measure) {
				// The model named what this field already has a check for. Use that
				// check as the query, so the holdout can repeat it.
				hit.Path = old.Path
				out[i] = hit
			}
		}
		if known {
			continue
		}
		// Keep the model's source only when it already named the same rows for
		// this measure and the same mechanism, or the same non-empty change
		// kind. A different name with no change kind stays pack_detector.
		if src := overlappingModelPath(out, hit, measure, records); src != "" {
			hit.Path = src
		}
		// This field's own check names what happened in a slice. A model's other
		// name for the same measure there is a guess at the same event, unless
		// the two names are for different changes over time. The detector hit
		// keeps the model source only when sameModelPlanCredit says so.
		kept := out[:0]
		for _, old := range out {
			sameMeasure := first(old.Measure, measure) == first(hit.Measure, measure)
			sameSlice := fmt.Sprint(old.Slice) == fmt.Sprint(hit.Slice) && sameMeasure
			sameModelRows := sameMeasure && DiscoveryFindingSource(old.Path) == discoveryPathModelPlan && sameMeasureRows(old, hit, records, measure)
			is, was := changeKind(hit.Mechanism), changeKind(old.Mechanism)
			if old.LevelShift && old.QueryKind == "tool" && is == "level" && was == "level" {
				// oneNamePerChange settles whether it was a step or a climb.
				kept = append(kept, old)
				continue
			}
			if (sameSlice || sameModelRows) && (is == "" || was == "" || is == was) {
				continue
			}
			kept = append(kept, old)
		}
		out = append(kept, hit)
	}
	return out
}

func (l *Loop) fallbackPackDetector(ctx context.Context, d model.Domain, req Request, records []map[string]any, partition string, plan DiscoveryQueryPlan, cause error) (DiscoveryQueryPlan, []Pattern, error) {
	fallback := plan
	fallback.Kind = "starlark"
	fallback.SQL = ""
	fallback.Starlark = packDiscoveryStarlark()
	if fallback.Measure == "" {
		fallback.Measure = inferMeasure(req, records, d.PatternVocab)
	}
	if len(fallback.SliceKeys) == 0 {
		fallback.SliceKeys = discoverySliceKeys(d, req, records)
	}
	found, execErr := l.ExecuteDiscoveryPlan(ctx, fallback, d, req, records)
	reason := "no_confirmed_findings"
	if cause != nil {
		reason = discoveryFallbackReason(cause)
		fallback.OriginalError = cause.Error()
	}
	if execErr != nil {
		fallback.Recovered = false
		fallback.Recovery = "execution_failed"
		fallback.Path = discoveryPathFallback
		fallback.Fallback = reason
		l.recordDiscoveryRecovery(d.ID, partition, fallback)
		if cause != nil {
			return fallback, nil, fmt.Errorf("discovery execution failed: %v; pack detector: %w", cause, execErr)
		}
		return fallback, nil, fmt.Errorf("discovery execution failed: %w", execErr)
	}
	found = filterDiscoveryFindings(found, records, fallback)
	kept, rejected := verifyDiscoveryFindings(found, records, fallback)
	l.recordRejectedFindings(rejected)
	found = kept
	fallback.Recovered = true
	fallback.Recovery = discoveryPathFallback
	fallback.Path = discoveryPathFallback
	fallback.Fallback = reason
	stampFindingPath(found, discoveryPathFallback)
	l.recordDiscoveryRecovery(d.ID, partition, fallback)
	return fallback, found, nil
}

func discoveryFallbackReason(cause error) string {
	if cause == nil {
		return "no_confirmed_findings"
	}
	msg := strings.ToLower(cause.Error())
	switch {
	case strings.Contains(msg, "truncat"):
		return "truncated"
	case strings.Contains(msg, "empty"):
		return "empty_response"
	case strings.Contains(msg, "unparse"):
		return "unparseable"
	case strings.Contains(msg, "confirmed nothing"):
		return "empty_findings"
	case strings.Contains(msg, "nested"):
		return "nested_plan"
	default:
		return "execution_error"
	}
}

func (l *Loop) promptDiscoveryLoop(ctx context.Context, d model.Domain, req Request, records []map[string]any, partition string, turn int, scanNotes []map[string]any, tables []DiscoveryTable, signals []DiscoverySignal, ledger []discoveryLedgerEntry, lastErr error) (providers.Response, error) {
	keys := discoverySliceKeys(d, req, records)
	measure := inferMeasure(req, records, d.PatternVocab)
	usefulNotes := []map[string]any{}
	for _, note := range scanNotes {
		if ok, _ := note["ok"].(bool); ok {
			usefulNotes = append(usefulNotes, note)
		}
	}
	tools := l.discoveryToolDefs(d)
	snapshot := map[string]any{
		"question":     req.Question,
		"partition":    partition,
		"slice_keys":   keys,
		"group_by":     req.GroupBy,
		"measure":      measure,
		"measures":     req.Measures,
		"mechanisms":   discoveryMechanisms(d),
		"tables":       tableMaps(tables),
		"signals":      signalMaps(signals),
		"time_fields":  d.PatternVocab.TimeFields,
		"detectors":    detectorMaps(d.PatternVocab),
		"record_count": len(records),
		"sql_table":    "records",
		"sql_tables":   sqlTableNames(records),
		"sql_aliases":  discoverySQLAliases(records),
		"turn":         turn,
		"max_turns":    discoveryLoopMaxTurns,
		"scan":         usefulNotes,
		"ledger":       ledgerMaps(ledger),
		"tools":        toolNames(tools),
	}
	if len(req.Memory) > 0 && !req.CleanMemory {
		verified, synthesis := SplitMemory(req.Memory)
		if len(verified) > 0 {
			snapshot["discovery_memory"] = MemoryMaps(verified)
		}
		if len(synthesis) > 0 {
			snapshot["discovery_synthesis"] = MemoryMaps(synthesis)
		}
	}
	if rules := l.ruleStatements(d.ID); len(rules) > 0 {
		snapshot["rules"] = rules
	}
	if lastErr != nil {
		snapshot["previous_error"] = redactDiscoveryError(lastErr)
	}
	var provider providers.Provider
	if l != nil && l.Host != nil {
		provider = l.Host.WorkerProvider()
	}
	instructions := WithGuidance(discoveryLoopPrompt(d, req, keys, measure, turn), d.Skill)
	reqComplete := safeDiscoveryRequest(providers.Request{
		Purpose:             discoveryLoopPurpose,
		Instructions:        instructions,
		Snapshot:            snapshot,
		Tools:               tools,
		JSONSchema:          discoveryPlanSchema(),
		JSONSchemaName:      "discovery_query_plan",
		MaxTokens:           8192,
		Temperature:         req.Temperature,
		TemperatureSet:      req.TemperatureSet || req.Temperature != nil,
		Seed:                req.Seed,
		SkipTruncationRetry: true,
	})
	resp, err := l.completeDiscoveryTurn(ctx, provider, reqComplete, req.Budget)
	if err != nil {
		return resp, err
	}
	return resp, nil
}

func (l *Loop) completeDiscoveryTurn(ctx context.Context, provider providers.Provider, req providers.Request, budget *Budget) (providers.Response, error) {
	if provider == nil {
		return providers.Response{}, fmt.Errorf("discovery provider is unavailable")
	}
	resp, err := budgetedComplete(ctx, provider, req, budget)
	if err != nil {
		return resp, err
	}
	if !truncatedAnswer(resp) {
		return resp, nil
	}
	retry := req
	retry.SkipTruncationRetry = true
	retry.MaxTokens = providers.EscalateMaxTokens(req.MaxTokens, false)
	resp, err = budgetedComplete(ctx, provider, retry, budget)
	if err != nil {
		return resp, err
	}
	if !truncatedAnswer(resp) {
		return resp, nil
	}
	compact := req
	compact.SkipTruncationRetry = true
	compact.ReasoningEffort = "none"
	compact.MaxTokens = 2048
	compact.Instructions = strings.TrimSpace(req.Instructions + "\nReturn one compact JSON object with kind, starlark, sql, measure, mechanism, and slice_keys. Do not add commentary.")
	resp, err = budgetedComplete(ctx, provider, compact, budget)
	if err != nil {
		return resp, err
	}
	if truncatedAnswer(resp) {
		return resp, fmt.Errorf("truncated discovery response")
	}
	return resp, nil
}

func budgetedComplete(ctx context.Context, provider providers.Provider, req providers.Request, budget *Budget) (providers.Response, error) {
	if req.MaxTokens <= 0 {
		req.MaxTokens = providers.DefaultMaxTokens
	}
	req.SkipTruncationRetry = true
	promptTokens := EstimatePromptTokens(req)
	reserveTokens := req.MaxTokens
	// A refused response format can bill a second call inside Complete.
	if req.JSONSchema != nil {
		reserveTokens += req.MaxTokens
		promptTokens *= 2
	}
	hold, err := budget.Reserve(providers.ModelOf(provider), promptTokens, reserveTokens)
	if err != nil {
		return providers.Response{}, err
	}
	resp, callErr := provider.Complete(ctx, req)
	if callErr != nil {
		if ctx != nil && ctx.Err() != nil {
			budget.ChargeUncertain(hold)
		} else if resp.Usage.TotalTokens == 0 && resp.Usage.PromptTokens == 0 && resp.Usage.CompletionTokens == 0 {
			budget.ChargeUncertain(hold)
		} else {
			usage := usageOrEstimate(req, resp)
			budget.Settle(hold, PriceUsage(providers.ModelOf(provider), usage, budgetUnitCosts(budget)), usage.TotalTokens)
		}
		return resp, callErr
	}
	usage := usageOrEstimate(req, resp)
	budget.Settle(hold, PriceUsage(providers.ModelOf(provider), usage, budgetUnitCosts(budget)), usage.TotalTokens)
	return resp, nil
}

func budgetUnitCosts(budget *Budget) map[string]float64 {
	if budget == nil {
		return nil
	}
	return budget.unitCosts
}

func discoveryPlanSchema() map[string]any {
	return map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"properties": map[string]any{
			"kind":       map[string]any{"type": "string"},
			"starlark":   map[string]any{"type": "string"},
			"sql":        map[string]any{"type": "string"},
			"measure":    map[string]any{"type": "string"},
			"mechanism":  map[string]any{"type": "string"},
			"slice_keys": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"answer":     map[string]any{"type": "string"},
			"findings":   map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
			"tests":      map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
		},
	}
}

// discoveryMechanisms is the pack's vocabulary plus the shapes any data can have.
func discoveryMechanisms(d model.Domain) []string {
	names := append([]string{}, d.PatternVocab.Mechanisms...)
	for _, det := range d.PatternVocab.Detectors {
		names = append(names, det.Mechanism)
	}
	if len(uniqueNonEmpty(names)) == 0 {
		names = append(names, sliceMechanisms...)
	}
	return uniqueNonEmpty(append(names, timeMechanisms...))
}

func discoveryGrantedModules(d model.Domain) []string {
	if d.CodeMode.GrantedModules != nil {
		return d.CodeMode.GrantedModules
	}
	if d.PatternVocab.Tools != nil {
		out := []string{}
		for _, name := range d.PatternVocab.Tools {
			if codemode.IsKnownModule(name) {
				out = append(out, strings.TrimSpace(name))
			}
		}
		return out
	}
	return nil
}

func discoveryStarlarkModulesPrompt(d model.Domain) string {
	granted := discoveryGrantedModules(d)
	if granted == nil {
		granted = codemode.KnownModules()
	}
	mods := make([]string, 0, len(granted)+4)
	seen := map[string]bool{}
	for _, name := range granted {
		name = strings.TrimSpace(name)
		if name != "" && !seen[name] {
			seen[name] = true
			mods = append(mods, name)
		}
	}
	mods = append(mods, "math", "time", "json", "re")
	if len(mods) == 1 {
		return mods[0]
	}
	return strings.Join(mods[:len(mods)-1], ", ") + " and " + mods[len(mods)-1]
}

func discoveryLoopPrompt(d model.Domain, req Request, keys []string, measure string, turn int) string {
	modulesLine := discoveryStarlarkModulesPrompt(d)
	return strings.TrimSpace(fmt.Sprintf(`You search a dataset for real patterns (turn %d of %d). The user gives a goal and data. You work out where to look.
Goal: %s

What you have:
- tables: every kind of row, its slice_columns with example values, and its numeric measures. All of these columns are open to you. The pack suggests slice_keys %v and measure %q, but do not stop there.
- signals: slices that stand out, strongest first. "differs_from_rest" compares a slice with other rows. "level_change_over_time" and "run_of_zeros" compare a slice with its own past. "swing_change_over_time" means the ups and downs changed around a similar or new level, as when a repeating cycle breaks. These are leads, not proof. Weak ones are usually noise.
- detectors: checks this field already uses, if any. ledger: what earlier turns supported or rejected.

There can be several separate patterns, in different tables. Propose every one the signals support, in one answer. If the data looks like noise, return empty lists. That is a good answer.

Return JSON with these keys. Leave out what you do not need.
- "findings": lasting differences or changes, as [{"mechanism", "slice", "measure"}]. The engine tests each slice itself. For a table with a single series, this tests for a change over time.
- "tests": events that start and stop, as [{"mechanism", "slice", "measure", "rule", "threshold", "min_run"}]. rule is "zero_run" (at least min_run zeros in a row), "threshold_cross" (at least min_run values at or above threshold), or "mean_shift" (the second half differs from the first by at least threshold).
- "starlark" or "sql": your own query, only when the two lists above cannot express the check.

Rules:
- slice maps column names to exact values, such as {"column": "value"}. Give every column that pins down the affected rows. If a narrow slice explains a broad one, report only the narrow one.
- Take mechanism from the mechanisms list, and pick the most specific name that fits. One series can have more than one mechanism, such as a level shift and a changed cycle.
- The engine computes p-values and repeats each check on data you cannot see. Do not report a p-value.
- Report what looks abnormal. A slice that has always differed is usually how things normally work, so report it only when the goal asks about such differences.
- Name a change over time by its signals. A level change alone is a jump in level. A swing change alone is a changed cycle or spread, not a jump. When both signals are present, report both.
- For an event that ended, such as a run of zeros or a burst, use "tests", not "findings".
- Do not repeat a ledger entry. After a rejection, try something different or stop.

Starlark is not Python: no imports, classes, "is", "**", f-strings, try, or list.sort (use sorted). sum, min, max, len and the %s modules work (math.log/exp/sqrt/pow/floor/ceil/round, time.parse_time/days_between/add_days/day_of_week/week_of_year, json.encode/decode, re.match/search/findall/sub). Set result to a list of {"mechanism", "slice", "measure", "support", "effect"} computed from records. Globals: records, tables, table_schemas, detectors, slice_keys, group_by, measure, time_fields, mechanism. Every row is in records, including a table column that names the source table. tables holds the same rows split by table name, with numbers, booleans, and dates kept as typed values. SQL is one SELECT that may JOIN the named tables, or read the records union. The query is run as written. A column whose name is a reserved word is also available under a safe alias, such as sql_table for table. Use that alias, or quote the original name.`, turn, discoveryLoopMaxTurns, req.Question, keys, measure, modulesLine))
}

const discoveryMaxScript = 32768

func DiscoveryFindingSource(path string) string {
	switch path {
	case discoveryPathFallback:
		return discoveryPathFallback
	case discoveryPathToolScan:
		return discoveryPathToolScan
	case "":
		return discoveryPathModelPlan
	default:
		return discoveryPathModelPlan
	}
}

func sameMeasureRows(a, b Pattern, records []map[string]any, measure string) bool {
	left := measureRowIndexes(a, records, first(a.Measure, measure))
	right := measureRowIndexes(b, records, first(b.Measure, measure))
	if len(left) == 0 || len(left) != len(right) {
		return false
	}
	for i := range left {
		if !right[i] {
			return false
		}
	}
	return true
}

func measureRowIndexes(hit Pattern, records []map[string]any, measure string) map[int]bool {
	out := map[int]bool{}
	for i, rec := range records {
		if !SliceMatches(hit.Slice, rec) {
			continue
		}
		if measure != "" {
			if _, ok := measureValue(rec, measure); !ok {
				continue
			}
		}
		// Record ids can repeat across tables, so row identity is the position.
		out[i] = true
	}
	return out
}

// sameModelPlanCredit reports whether a model finding named the same event as a
// detector hit. Empty change kinds do not make two different names the same event.
func sameModelPlanCredit(old, hit Pattern) bool {
	if old.Mechanism == hit.Mechanism {
		return true
	}
	is, was := changeKind(hit.Mechanism), changeKind(old.Mechanism)
	return is != "" && is == was
}

func overlappingModelPath(have []Pattern, hit Pattern, measure string, records []map[string]any) string {
	for _, old := range have {
		if DiscoveryFindingSource(old.Path) != discoveryPathModelPlan {
			continue
		}
		if first(old.Measure, measure) != first(hit.Measure, measure) {
			continue
		}
		if !sameModelPlanCredit(old, hit) {
			continue
		}
		if sameMeasureRows(old, hit, records, measure) {
			return old.Path
		}
	}
	return ""
}

func (l *Loop) recordDiscoveryPlan(domainID, partition string, turn int, plan DiscoveryQueryPlan, found []Pattern, err error) {
	if l == nil || l.Host == nil {
		return
	}
	payload := map[string]any{
		"domain_id":  domainID,
		"partition":  partition,
		"turn":       turn,
		"kind":       plan.Kind,
		"measure":    plan.Measure,
		"findings":   len(found),
		"starlark":   clipDiscoveryText(plan.Starlark, 4000),
		"sql":        clipDiscoveryText(plan.SQL, 2000),
		"slice_keys": plan.SliceKeys,
	}
	if err != nil {
		payload["error"] = err.Error()
	}
	l.event("discovery_plan_executed", payload)
}

func clipDiscoveryText(text string, limit int) string {
	text = strings.TrimSpace(text)
	if limit <= 0 || len(text) <= limit {
		return text
	}
	return text[:limit]
}

func (l *Loop) discoveryRegistryTools(d model.Domain) []Tool {
	if l == nil || l.Host == nil {
		return nil
	}
	return l.Host.DiscoveryTools(d)
}

func (l *Loop) discoveryToolDefs(d model.Domain) []providers.ToolDef {
	registered := l.discoveryRegistryTools(d)
	out := make([]providers.ToolDef, 0, len(registered))
	for _, tool := range registered {
		out = append(out, providers.ToolDef{Type: "function", Function: providers.ToolFunction{Name: tool.Name, Description: tool.Description, Parameters: tool.InputSchema}})
	}
	return out
}

func (l *Loop) callDiscoveryRegistryTool(ctx context.Context, d model.Domain, name string, args map[string]any) (any, error) {
	if l == nil || l.Host == nil {
		return nil, fmt.Errorf("unknown discovery tool %s", name)
	}
	_, span := obs.Start(ctx, "execute_tool "+name, obs.WithAttrs("gen_ai.operation.name", "execute_tool", "gen_ai.tool.name", name))
	out, err := l.Host.CallDiscoveryTool(d, name, args)
	span.FailErr(err)
	span.End()
	return out, err
}

func (l *Loop) scanDiscoveryTools(ctx context.Context, d model.Domain, req Request, records []map[string]any, keys []string, measure string) ([]Pattern, []map[string]any) {
	notes := []map[string]any{}
	found := []Pattern{}
	called := 0
	for _, tool := range l.discoveryRegistryTools(d) {
		if called >= discoveryLoopMaxTools {
			break
		}
		if tool.Outside || skipDiscoveryForecastScan(tool.Name) {
			continue
		}
		args := defaultDiscoveryToolArgs(tool, records, keys, measure, req)
		if args == nil {
			continue
		}
		called++
		raw, err := l.callDiscoveryRegistryTool(ctx, d, tool.Name, args)
		note := map[string]any{"tool": tool.Name, "ok": err == nil}
		if err != nil {
			note["error"] = redactDiscoveryError(err)
			notes = append(notes, note)
			continue
		}
		note["result"] = safeToolNoteResult(raw)
		notes = append(notes, note)
		found = append(found, findingsFromToolResult(tool.Name, raw, DiscoveryQueryPlan{SliceKeys: keys, Measure: measure, Mechanism: "slice_difference"})...)
		found = append(found, findingsFromForecastResult(tool.Name, raw, records, keys, measure, d.PatternVocab.TimeFields...)...)
	}
	return filterDiscoveryFindings(found, records, DiscoveryQueryPlan{SliceKeys: keys, Measure: measure, TimeFields: d.PatternVocab.TimeFields}), notes
}

func (l *Loop) executeDiscoveryToolCalls(ctx context.Context, d model.Domain, req Request, records []map[string]any, keys []string, measure string, calls []providers.ToolCall) ([]Pattern, []map[string]any) {
	found := []Pattern{}
	notes := []map[string]any{}
	limit := len(calls)
	if limit > discoveryLoopMaxTools {
		limit = discoveryLoopMaxTools
	}
	outside := outsideTools(l.discoveryRegistryTools(d))
	for i := 0; i < limit; i++ {
		call := calls[i]
		args := map[string]any{}
		if strings.TrimSpace(call.Function.Arguments) != "" {
			_ = json.Unmarshal([]byte(call.Function.Arguments), &args)
		}
		if !outside[call.Function.Name] {
			args = mergeDiscoveryToolArgs(args, records, keys, measure, req)
		}
		raw, err := l.callDiscoveryRegistryTool(ctx, d, call.Function.Name, args)
		note := map[string]any{"tool": call.Function.Name, "ok": err == nil}
		if err != nil {
			note["error"] = redactDiscoveryError(err)
			notes = append(notes, note)
			continue
		}
		note["result"] = safeToolNoteResult(raw)
		notes = append(notes, note)
		if outside[call.Function.Name] {
			continue
		}
		found = append(found, findingsFromToolResult(call.Function.Name, raw, DiscoveryQueryPlan{SliceKeys: keys, Measure: measure, Mechanism: "slice_difference"})...)
		found = append(found, findingsFromForecastResult(call.Function.Name, raw, records, keys, measure, d.PatternVocab.TimeFields...)...)
	}
	return found, notes
}

func defaultDiscoveryToolArgs(tool Tool, records []map[string]any, keys []string, measure string, req Request) map[string]any {
	props := schemaProperties(tool.InputSchema)
	if len(props) == 0 {
		return mergeDiscoveryToolArgs(map[string]any{}, records, keys, measure, req)
	}
	args := map[string]any{}
	if _, ok := props["records"]; ok {
		args["records"] = records
	}
	if _, ok := props["group_by"]; ok {
		if len(keys) == 0 {
			return nil
		}
		args["group_by"] = keys
	}
	if _, ok := props["outcome"]; ok {
		args["outcome"] = measure
	}
	if _, ok := props["measure"]; ok {
		args["measure"] = measure
	}
	if _, ok := props["values"]; ok {
		values := seriesFromRecords(records, measure)
		if len(values) == 0 {
			return nil
		}
		args["values"] = values
	}
	if _, ok := props["history"]; ok {
		values := seriesFromRecords(records, measure)
		if len(values) == 0 {
			return nil
		}
		args["history"] = values
	}
	if _, ok := props["sales"]; ok {
		sales := seriesFromRecords(records, firstPresentMeasure(records, "sales_qty", measure))
		inventory := seriesFromRecords(records, firstPresentMeasure(records, "on_hand", "inventory"))
		if len(sales) == 0 || len(inventory) == 0 {
			return nil
		}
		args["sales"] = sales
		args["inventory"] = inventory
	}
	if _, ok := props["rows"]; ok {
		args["rows"] = records
	}
	if _, ok := props["logs"]; ok {
		logs, metrics, traces := splitTelemetry(records)
		if len(logs)+len(metrics)+len(traces) == 0 {
			return nil
		}
		args["logs"] = logs
		args["metrics"] = metrics
		args["traces"] = traces
	}
	for _, key := range stringSlice(tool.InputSchema["required"]) {
		if _, ok := args[key]; !ok {
			return nil
		}
	}
	if len(args) == 0 {
		return nil
	}
	return args
}

func mergeDiscoveryToolArgs(args map[string]any, records []map[string]any, keys []string, measure string, req Request) map[string]any {
	if args == nil {
		args = map[string]any{}
	}
	if _, ok := args["records"]; !ok {
		args["records"] = records
	}
	if _, ok := args["group_by"]; !ok && len(keys) > 0 {
		args["group_by"] = keys
	}
	if _, ok := args["outcome"]; !ok && measure != "" {
		args["outcome"] = measure
	}
	if _, ok := args["measure"]; !ok && measure != "" {
		args["measure"] = measure
	}
	if _, ok := args["values"]; !ok {
		if values := seriesFromRecords(records, measure); len(values) > 0 {
			args["values"] = values
		}
	}
	if _, ok := args["history"]; !ok {
		if values := seriesFromRecords(records, measure); len(values) > 0 {
			args["history"] = values
		}
	}
	_ = req
	return args
}

func schemaProperties(schema map[string]any) map[string]any {
	if schema == nil {
		return nil
	}
	props, _ := schema["properties"].(map[string]any)
	return props
}

func skipDiscoveryForecastScan(name string) bool {
	switch name {
	case "detect_regime_shifts", "residual_regime_critic":
		return false
	case "forecast_series", "backtest_forecast", "select_forecast_model", "forecast_tsfm",
		"classify_demand_pattern", "forecast_intermittent", "impute_stockouts", "reconcile_hierarchy",
		"calibrate_intervals", "forecast_global_panel":
		return true
	default:
		return false
	}
}

func firstPresentMeasure(records []map[string]any, names ...string) string {
	for _, name := range names {
		if name == "" {
			continue
		}
		for _, rec := range records {
			if _, ok := measureValue(rec, name); ok {
				return name
			}
		}
	}
	return ""
}

func findingsFromForecastResult(tool string, raw any, records []map[string]any, keys []string, measure string, timeFields ...string) []Pattern {
	if poolsSeries(records, keys, measure, timeFields...) {
		// The tool read several series as one. Look inside each series instead.
		if tool == "detect_regime_shifts" {
			return seriesChanges(records, keys, measure, timeFields...)
		}
		return nil
	}
	payload, _ := raw.(map[string]any)
	if payload == nil {
		encoded, err := json.Marshal(raw)
		if err != nil {
			return nil
		}
		_ = json.Unmarshal(encoded, &payload)
	}
	if payload == nil {
		return nil
	}
	slice := forecastSeriesSlice(records, keys, measure)
	if !sliceHasValues(slice) {
		return nil
	}
	var indexes []int
	switch tool {
	case "residual_regime_critic":
		if confirmed, _ := payload["confirmed"].(bool); confirmed {
			indexes = append(indexes, int(asFloatVal(payload["index"])))
		}
	case "detect_regime_shifts":
		for _, row := range findingsFromAny(payload["regimes"]) {
			indexes = append(indexes, int(asFloatVal(row["index"])))
		}
	}
	values := seriesFromRecords(records, measure)
	best := Pattern{PValue: 1}
	for _, idx := range indexes {
		p, effect := levelShiftTest(values, idx)
		if p >= best.PValue {
			continue
		}
		best = Pattern{
			Mechanism: "regime_shift", Slice: slice, Support: len(values), PValue: p, Effect: effect,
			Onset: seriesStampAt(records, measure, idx), Measure: measure,
			SliceKeys: append([]string{}, keys...), QueryKind: "tool", Query: tool, Path: discoveryPathToolScan, LevelShift: true,
		}
	}
	if best.PValue > learning.DefaultAlpha {
		return nil
	}
	return []Pattern{best}
}

// levelShiftTest compares one series before and after a change point. A regime
// claim is about time, so a slice-versus-rest test does not apply to it. Block
// means absorb lag-1 autocorrelation, and the p-value is multiplied by the
// number of positions the change-point search could have picked.
func levelShiftTest(values []float64, index int) (float64, float64) {
	if index < 2 || index > len(values)-2 {
		return 1, 0
	}
	before, after := values[:index], values[index:]
	left, right := meanOf(before), meanOf(after)
	effect := right - left
	if !learning.PassesEffectSize(before, after, learning.DefaultEffectD, learning.DefaultCliff) {
		return 1, effect
	}
	cross, total := 0.0, 0.0
	for _, segment := range []struct {
		values []float64
		mean   float64
	}{{before, left}, {after, right}} {
		for i, v := range segment.values {
			total += (v - segment.mean) * (v - segment.mean)
			if i > 0 {
				cross += (v - segment.mean) * (segment.values[i-1] - segment.mean)
			}
		}
	}
	block := 1
	if total > 0 {
		r := math.Min(math.Max(cross/total, 0), 0.95)
		block = int(math.Ceil((1+r)/(1-r) - 1e-9))
	}
	p := learning.WelchTTest(blockMeans(before, block), blockMeans(after, block))
	// Zero means "not computed" to the callers, so an exact separation keeps a
	// tiny positive value.
	return math.Min(1, math.Max(p*float64(len(values)-1), 1e-300)), effect
}

func meanOf(values []float64) float64 {
	sum := 0.0
	for _, v := range values {
		sum += v
	}
	return sum / float64(len(values))
}

func blockMeans(values []float64, size int) []float64 {
	out := make([]float64, 0, len(values)/size)
	for i := 0; i+size <= len(values); i += size {
		out = append(out, meanOf(values[i:i+size]))
	}
	return out
}

func seriesStampAt(records []map[string]any, measure string, index int) string {
	for _, rec := range records {
		if _, ok := measureValue(rec, measure); !ok {
			continue
		}
		if index == 0 {
			return stampOf(rec, []string{"ts", "timestamp"})
		}
		index--
	}
	return ""
}

// forecastSeriesSlice names the one series that carries the measure. Rows from
// other tables do not contribute values, so they cannot name the series.
func forecastSeriesSlice(records []map[string]any, keys []string, measure string) map[string]any {
	candidates := append([]string{"series_id"}, keys...)
	for _, key := range candidates {
		seen := map[string]bool{}
		var only string
		for _, rec := range records {
			if _, ok := measureValue(rec, measure); !ok {
				continue
			}
			val := strings.TrimSpace(asString(rec[key]))
			if val == "" {
				continue
			}
			if !seen[val] {
				seen[val] = true
				only = val
			}
			if len(seen) > 1 {
				break
			}
		}
		if len(seen) == 1 {
			return map[string]any{key: only}
		}
	}
	return nil
}

func seriesFromRecords(records []map[string]any, measure string) []float64 {
	out := make([]float64, 0, len(records))
	for _, rec := range records {
		if v, ok := measureValue(rec, measure); ok {
			out = append(out, v)
		}
	}
	return out
}

// measureValue returns the measure a row carries. A null, missing, or
// non-numeric cell is not an observation, and it is never a zero.
func measureValue(rec map[string]any, measure string) (float64, bool) {
	raw, ok := recordField(rec, measure)
	if measure == "" || !ok || raw == nil {
		return 0, false
	}
	v, err := strconv.ParseFloat(asString(raw), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return v, true
}

func splitTelemetry(records []map[string]any) (logs, metrics, traces []map[string]any) {
	for _, rec := range records {
		switch strings.ToLower(asString(rec["table"])) {
		case "logs", "log":
			logs = append(logs, rec)
		case "metrics", "metric", "series":
			metrics = append(metrics, rec)
		case "traces", "trace":
			traces = append(traces, rec)
		}
	}
	return logs, metrics, traces
}

func findingsFromToolResult(tool string, raw any, plan DiscoveryQueryPlan) []Pattern {
	payload := raw
	if typed, ok := raw.(discoveryResult); ok {
		payload = typed
	}
	encoded, err := json.Marshal(raw)
	if err == nil {
		var decoded any
		if json.Unmarshal(encoded, &decoded) == nil {
			payload = decoded
		}
	}
	rows := extractToolRows(payload)
	out := make([]Pattern, 0, len(rows))
	for _, row := range rows {
		slice := sliceFromToolRow(row, plan.SliceKeys)
		if !sliceHasValues(slice) {
			continue
		}
		effect := asFloatVal(row["effect"])
		if effect == 0 {
			effect = asFloatVal(row["effect_size"])
		}
		p := asFloatVal(row["p_value"])
		if p == 0 {
			p = asFloatVal(row["p_adjusted"])
		}
		support := int(asFloatVal(row["support"]))
		if support == 0 {
			support = int(asFloatVal(row["n"]))
		}
		mech := asString(row["mechanism"])
		if mech == "" || strings.HasPrefix(mech, sliceSentence) {
			// A comparison describes its slice in a sentence. That is a plain
			// difference, and it must pass the checks for one.
			mech = first(plan.Mechanism, "slice_difference")
		}
		if sig, ok := row["significant"].(bool); ok && !sig && p > learning.DefaultAlpha {
			continue
		}
		if p > 0 && p > learning.DefaultAlpha && abs(effect) == 0 {
			continue
		}
		out = append(out, Pattern{
			Mechanism: mech, Slice: slice, Support: support, PValue: p, Effect: effect,
			QueryKind: "tool", Query: tool, Measure: plan.Measure, SliceKeys: append([]string{}, plan.SliceKeys...),
			Path: discoveryPathToolScan,
		})
	}
	_ = tool
	return out
}

type discoveryResult interface{}

func extractToolRows(raw any) []map[string]any {
	switch typed := raw.(type) {
	case []map[string]any:
		return typed
	case []any:
		out := []map[string]any{}
		for _, item := range typed {
			if row, ok := item.(map[string]any); ok {
				out = append(out, row)
			}
		}
		return out
	case map[string]any:
		for _, key := range []string{"slices", "candidates", "findings", "result"} {
			if nested, ok := typed[key]; ok {
				if rows := extractToolRows(nested); len(rows) > 0 {
					return rows
				}
			}
		}
		if _, ok := typed["slice"]; ok {
			return []map[string]any{typed}
		}
	}
	return nil
}

func sliceFromToolRow(row map[string]any, keys []string) map[string]any {
	slice := map[string]any{}
	switch typed := row["slice"].(type) {
	case map[string]any:
		if dims, ok := typed["dimensions"].(map[string]any); ok {
			for k, v := range dims {
				slice[k] = v
			}
		} else {
			for k, v := range typed {
				if k == "label" || k == "dimensions" {
					continue
				}
				slice[k] = v
			}
		}
	}
	if len(slice) == 0 {
		for _, key := range keys {
			if v, ok := row[key]; ok {
				slice[key] = v
			}
		}
	}
	return slice
}

func filterDiscoveryFindings(found []Pattern, records []map[string]any, plan DiscoveryQueryPlan) []Pattern {
	scored := scoreDiscoveryFindings(found, records, plan)
	kept := make([]Pattern, 0, len(scored))
	seen := map[string]bool{}
	for _, hit := range scored {
		if !sliceHasValues(hit.Slice) {
			continue
		}
		key := hit.Mechanism + "|" + fmt.Sprint(hit.Slice)
		if seen[key] {
			continue
		}
		seen[key] = true
		kept = append(kept, hit)
	}
	return capDiscoveryFindings(kept)
}

func capDiscoveryFindings(found []Pattern) []Pattern {
	sort.SliceStable(found, func(i, j int) bool {
		si, sj := len(found[i].Slice), len(found[j].Slice)
		if si != sj {
			return si > sj
		}
		if abs(found[i].Effect) == abs(found[j].Effect) {
			return found[i].Mechanism < found[j].Mechanism
		}
		return abs(found[i].Effect) > abs(found[j].Effect)
	})
	// A bare one-column slice is often a generic one, so those have a lower cap
	// of their own and do not compete with narrower slices.
	perMech := map[string]int{}
	out := make([]Pattern, 0, len(found))
	for _, hit := range found {
		key, limit := hit.Mechanism, discoveryFindingCap
		if len(hit.Slice) <= 1 {
			key, limit = hit.Mechanism+"|generic", discoveryGenericCap
		}
		if perMech[key] >= limit {
			continue
		}
		perMech[key]++
		out = append(out, hit)
	}
	return out
}

// VerifyDiscoveryFindings keeps a finding only when Benjamini-Yekutieli and
// e-BH both reject it and the slice clears the effect-size floor. An empty
// result is a valid answer: nothing survived.
func VerifyDiscoveryFindings(found []Pattern, records []map[string]any, plan DiscoveryQueryPlan) []Pattern {
	kept, _ := verifyDiscoveryFindings(found, records, plan)
	return kept
}

// RejectedFinding is a candidate the verification gates dropped, with the reason.
type RejectedFinding struct {
	Hit     Pattern
	Reasons []string
}

func verifyDiscoveryFindings(found []Pattern, records []map[string]any, plan DiscoveryQueryPlan) ([]Pattern, []RejectedFinding) {
	if len(found) == 0 {
		return found, nil
	}
	found = scoreDiscoveryFindings(found, records, plan)
	raw := make([]float64, len(found))
	for i, hit := range found {
		raw[i] = learning.ClampPValue(hit.PValue)
	}
	adjusted := learning.AdjustPValues(raw, "benjamini_yekutieli")
	ebh := learning.EBHFromP(raw, learning.DefaultAlpha)
	out := make([]Pattern, 0, len(found))
	var rejected []RejectedFinding
	drop := func(hit Pattern, reason string) {
		rejected = append(rejected, RejectedFinding{Hit: hit, Reasons: []string{reason}})
	}
	for i, hit := range found {
		if adjusted[i] > learning.DefaultAlpha || !ebh[i] {
			drop(hit, "the finding did not pass the false-discovery gates")
			continue
		}
		if !DiscoveryEffectPasses(hit, records, first(hit.Measure, plan.Measure)) {
			drop(hit, "the finding did not clear the effect-size floor")
			continue
		}
		hit.EventOver = endedEvent(hit, records, first(hit.Measure, plan.Measure), plan.TimeFields...)
		if hit.EventOver && changeKind(hit.Mechanism) == "level" {
			// The slice went back to normal, so its level did not shift.
			drop(hit, "the slice went back to normal, so its level did not shift")
			continue
		}
		if verdict := VerifyFinding(hit, records, plan); !verdict.Passed {
			rejected = append(rejected, RejectedFinding{Hit: hit, Reasons: verdict.Reasons})
			continue
		}
		out = append(out, hit)
	}
	// Pieces of one pattern go first, so they cannot use up the cap.
	out = oneNamePerChange(out, records, plan.Measure)
	out = dropRedundantSlices(out, records, plan.Measure, plan.TimeFields...)
	return capDiscoveryFindings(dropShadows(out, records, plan.Measure, plan.SliceKeys, plan.TimeFields...)), rejected
}

func (l *Loop) recordRejectedFindings(rejected []RejectedFinding) {
	if l == nil || l.Host == nil {
		return
	}
	for _, item := range rejected {
		l.Host.RecordEvent("discovery_verification_blocked", map[string]any{
			"mechanism": item.Hit.Mechanism, "slice": item.Hit.Slice, "reasons": item.Reasons,
		})
	}
}

// DiscoveryEffectPasses applies the effect-size floor. A level shift is checked
// on the series before and after the change, and a slice with fewer than two
// comparison rows is underpowered rather than passed.
func DiscoveryEffectPasses(hit Pattern, records []map[string]any, measure string) bool {
	if testedSeriesChange(hit) && hit.Mechanism != "regime_shift" {
		// A climb or a change in swings is not a step, so the test for a step
		// would reject it.
		return true
	}
	if hit.LevelShift {
		return levelShiftEffectPasses(hit, records, measure)
	}
	in, rest := splitMeasure(hit, records, measure)
	if len(in) < 2 {
		return false
	}
	if len(rest) < 2 {
		// No comparison rows: the slice is a series, so require a change over time.
		return levelShiftEffectPasses(hit, records, measure)
	}
	return learning.PassesEffectSize(in, rest, learning.DefaultEffectD, learning.DefaultCliff)
}

// testedSeriesChange reports whether seriesChanges found this change. It has then
// already been tested for its own shape on these rows.
func testedSeriesChange(hit Pattern) bool {
	return hit.LevelShift && hit.QueryKind == "tool" && changeKind(hit.Mechanism) != ""
}

func levelShiftEffectPasses(hit Pattern, records []map[string]any, measure string) bool {
	values := sliceSeriesValues(hit, records, measure)
	if len(values) < 4 {
		return false
	}
	index := levelShiftIndex(hit, records, measure, values)
	minSide := 2
	if len(values) >= 20 {
		minSide = len(values) / 10
		if minSide < 2 {
			minSide = 2
		}
	}
	if index < minSide || index > len(values)-minSide {
		return false
	}
	before, after := values[:index], values[index:]
	if !learning.PassesEffectSize(before, after, learning.DefaultEffectD, learning.DefaultCliff) {
		return false
	}
	// The split search tries every position. The p-value already pays for that
	// search, so a best gap on noise does not pass.
	if p, _ := levelShiftTest(values, index); p > learning.DefaultAlpha {
		return false
	}
	effect := math.Abs(meanOf(after) - meanOf(before))
	spread := seriesSpread(append(append([]float64{}, before...), after...))
	if spread < 1e-9 {
		scale := math.Abs(meanOf(values))
		if scale < 1 {
			scale = 1
		}
		return effect+1e-12 >= 0.1*scale
	}
	// Cliff's delta can pass a tiny shift on a short noisy series. Require the
	// mean change to clear the same practical floor as Cohen's d.
	return effect+1e-12 >= learning.DefaultEffectD*spread
}

func seriesSpread(values []float64) float64 {
	if len(values) < 2 {
		return 0
	}
	mean := meanOf(values)
	total := 0.0
	for _, v := range values {
		total += (v - mean) * (v - mean)
	}
	return math.Sqrt(total / float64(len(values)-1))
}

func sliceSeriesValues(hit Pattern, records []map[string]any, measure string) []float64 {
	var values []float64
	for _, rec := range records {
		if len(hit.Slice) > 0 && !SliceMatches(hit.Slice, rec) {
			continue
		}
		if v, ok := measureValue(rec, measure); ok {
			values = append(values, v)
		}
	}
	if len(values) == 0 {
		return seriesFromRecords(records, measure)
	}
	return values
}

func levelShiftIndex(hit Pattern, records []map[string]any, measure string, values []float64) int {
	if hit.Onset != "" {
		seen := 0
		var matches []int
		for _, rec := range records {
			if len(hit.Slice) > 0 && !SliceMatches(hit.Slice, rec) {
				continue
			}
			if _, ok := measureValue(rec, measure); !ok {
				continue
			}
			stamp := asString(rec["ts"])
			if stamp == "" {
				stamp = asString(rec["timestamp"])
			}
			if stamp == hit.Onset {
				matches = append(matches, seen)
			}
			seen++
		}
		if len(matches) == 1 {
			return matches[0]
		}
		if len(matches) > 1 {
			best, bestGap := matches[0], -1.0
			for _, idx := range matches {
				if idx < 2 || idx > len(values)-2 {
					continue
				}
				gap := math.Abs(meanOf(values[idx:]) - meanOf(values[:idx]))
				if gap > bestGap {
					best, bestGap = idx, gap
				}
			}
			return best
		}
	}
	minSide := 2
	if len(values) >= 20 {
		minSide = len(values) / 10
		if minSide < 2 {
			minSide = 2
		}
	}
	bestIdx, bestGap := 0, -1.0
	for i := minSide; i <= len(values)-minSide; i++ {
		gap := math.Abs(meanOf(values[i:]) - meanOf(values[:i]))
		if gap > bestGap {
			bestGap, bestIdx = gap, i
		}
	}
	return bestIdx
}

func splitMeasure(hit Pattern, records []map[string]any, measure string) ([]float64, []float64) {
	in, rest := []float64{}, []float64{}
	for _, rec := range records {
		val, ok := measureValue(rec, measure)
		if !ok {
			continue
		}
		if SliceMatches(hit.Slice, rec) {
			in = append(in, val)
		} else {
			rest = append(rest, val)
		}
	}
	return in, rest
}

func (l *Loop) criticDiscoveryFindings(ctx context.Context, d model.Domain, req Request, found []Pattern, scanNotes []map[string]any, signals []DiscoverySignal) []Pattern {
	kept := make([]Pattern, 0, len(found))
	for _, hit := range found {
		if !sliceHasValues(hit.Slice) {
			continue
		}
		kept = append(kept, hit)
	}
	if len(kept) == 0 {
		return kept
	}
	// A model that grades its own answer blocks correct names about as often as
	// wrong ones, so the second opinion needs a steward that is a different model.
	var provider, worker providers.Provider
	if l != nil && l.Host != nil {
		provider = l.Host.StewardProvider()
		worker = l.Host.WorkerProvider()
	}
	if provider == nil || provider.Name() == "offline" || providers.ModelOf(provider) == providers.ModelOf(worker) {
		return kept
	}
	resp, err := budgetedComplete(ctx, provider, safeDiscoveryRequest(providers.Request{
		Purpose:             discoveryCriticPurpose,
		Instructions:        `Check the mechanism named for each finding. The engine already measured the slice, effect, and p-value, so do not judge those. A mechanism that is missing from the pack list is not a reason to drop it. Block a finding only when the signals or the detectors contradict its mechanism, such as a rise named as a drop, and give the evidence. When unsure, keep it. Return JSON {"blocked": [{"id": "F1", "reason": "..."}]}, with an empty list when every name fits.`,
		Snapshot:            map[string]any{"question": req.Question, "findings": patternsToCritic(kept), "scan": scanNotes, "signals": signalMaps(signals), "detectors": detectorMaps(d.PatternVocab), "mechanisms": discoveryMechanisms(d)},
		MaxTokens:           2048,
		SkipTruncationRetry: true,
		Temperature:         req.Temperature,
		TemperatureSet:      req.TemperatureSet || req.Temperature != nil,
		Seed:                req.Seed,
	}), req.Budget)
	if err != nil || resp.Parsed == nil {
		return kept
	}
	blocked := criticBlockedReasons(resp.Parsed["blocked"])
	if len(blocked) == 0 {
		return kept
	}
	out := make([]Pattern, 0, len(kept))
	for i, hit := range kept {
		key := hit.Mechanism + "|" + fmt.Sprint(hit.Slice)
		reason := first(blocked[criticID(i)], first(blocked[key], blocked[hit.Mechanism]))
		if reason == "" {
			out = append(out, hit)
			continue
		}
		if l != nil && l.Host != nil {
			l.Host.RecordEvent("discovery_critic_blocked", map[string]any{
				"mechanism": hit.Mechanism, "slice": hit.Slice, "reason": reason,
			})
		}
	}
	return out
}

func criticBlockedReasons(raw any) map[string]string {
	out := map[string]string{}
	switch items := raw.(type) {
	case []any:
		for _, item := range items {
			switch typed := item.(type) {
			case string:
				// An id with no reason is not evidence. Keep the finding.
				continue
			case map[string]any:
				id := strings.TrimSpace(asString(typed["id"]))
				reason := strings.TrimSpace(asString(typed["reason"]))
				if id == "" || reason == "" {
					continue
				}
				out[id] = reason
			}
		}
	case []string:
		// A bare id is not a reason. The critic may reject only with evidence.
		_ = items
	}
	return out
}

func criticID(i int) string { return fmt.Sprintf("F%d", i+1) }

func patternsToCritic(found []Pattern) []map[string]any {
	out := make([]map[string]any, 0, len(found))
	for i, hit := range found {
		out = append(out, map[string]any{"id": criticID(i), "measure": hit.Measure, "mechanism": hit.Mechanism, "slice": hit.Slice, "p_value": hit.PValue, "effect": hit.Effect, "support": hit.Support, "path": hit.Path})
	}
	return out
}

func sliceHasValues(slice map[string]any) bool {
	if len(slice) == 0 {
		return false
	}
	for _, v := range slice {
		if strings.TrimSpace(asString(v)) == "" {
			return false
		}
	}
	return true
}

func hasSliceFindings(found []Pattern) bool {
	for _, hit := range found {
		if sliceHasValues(hit.Slice) {
			return true
		}
	}
	return false
}

func PlanHasQuery(plan DiscoveryQueryPlan) bool {
	return strings.TrimSpace(plan.Starlark) != "" || strings.TrimSpace(plan.SQL) != ""
}

func findingsFromModelResponse(resp providers.Response, plan DiscoveryQueryPlan) []Pattern {
	src := discoveryResponseMap(resp)
	if src == nil {
		return nil
	}
	if nested, ok := src["findings"]; ok {
		return parseDiscoveryFindings(nested, plan)
	}
	return nil
}

func emptyPlanReason(resp providers.Response) string {
	if truncatedAnswer(resp) {
		return "truncated"
	}
	if strings.TrimSpace(resp.Text) == "" && resp.Parsed == nil {
		return "empty_response"
	}
	if resp.Parsed == nil {
		return "unparseable"
	}
	if _, ok := resp.Parsed["answer"]; ok && !PlanHasQuery(parseDiscoveryPlan(resp, DiscoveryQueryPlan{})) {
		return "nested_plan"
	}
	return "no_plan_fields"
}

func ledgerFromPattern(hit Pattern, status string, round int) discoveryLedgerEntry {
	return discoveryLedgerEntry{Hypothesis: hit.Mechanism + " " + fmt.Sprint(hit.Slice), Slice: hit.Slice, Mechanism: hit.Mechanism, Status: status, PValue: hit.PValue, Effect: hit.Effect, Support: hit.Support, Path: hit.Path, Round: round}
}

func ledgerMaps(ledger []discoveryLedgerEntry) []map[string]any {
	out := make([]map[string]any, 0, len(ledger))
	for _, row := range ledger {
		out = append(out, map[string]any{"hypothesis": row.Hypothesis, "slice": row.Slice, "mechanism": row.Mechanism, "status": row.Status, "p_value": row.PValue, "effect": row.Effect, "support": row.Support, "path": row.Path, "round": row.Round})
	}
	return out
}

func stampFindingPath(found []Pattern, path string) {
	for i := range found {
		if found[i].Path == "" {
			found[i].Path = path
		}
	}
}

func toolNames(tools []providers.ToolDef) []string {
	out := make([]string, 0, len(tools))
	for _, tool := range tools {
		out = append(out, tool.Function.Name)
	}
	return out
}

func summarizeToolResult(raw any) any {
	encoded, err := json.Marshal(raw)
	if err != nil {
		return fmt.Sprint(raw)
	}
	if len(encoded) > 4000 {
		return string(encoded[:4000])
	}
	var decoded any
	if json.Unmarshal(encoded, &decoded) == nil {
		return decoded
	}
	return string(encoded)
}
