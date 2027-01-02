package engine

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/idristarwala/agent-factory/internal/discovery"
	"github.com/idristarwala/agent-factory/internal/investigate"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func investigationDomain(d model.Domain) bool {
	return investigate.IsInvestigationTask(d.PatternVocab.Tasks)
}

func (f *Factory) investigationBuiltinTools(d model.Domain) []registeredTool {
	if !investigationDomain(d) && !hasInvestigationTool(d.PatternVocab.Tools) {
		return nil
	}
	var out []registeredTool
	for _, tool := range investigate.Tools() {
		if len(d.PatternVocab.Tools) > 0 && !contains(d.PatternVocab.Tools, tool.Name) && tool.Name != investigate.ToolListTables {
			continue
		}
		item := builtinTool(tool.Name, tool.Description, tool.InputSchema)
		item.ReadOnly = true
		out = append(out, item)
	}
	return out
}

func hasInvestigationTool(names []string) bool {
	for _, name := range names {
		if investigate.IsTool(name) {
			return true
		}
	}
	return false
}

func (f *Factory) namedInvestigationTools(d model.Domain, names []string) []registeredTool {
	var out []registeredTool
	for _, tool := range f.investigationBuiltinTools(d) {
		if contains(names, tool.Name) {
			out = append(out, tool)
		}
	}
	return out
}

func (f *Factory) handleInvestigationTool(ctx context.Context, c model.Case, d model.Domain, name string, args map[string]any) (any, bool, error) {
	// Other domains offer some of the same names as pattern tools.
	if !investigate.IsTool(name) || len(f.investigationBuiltinTools(d)) == 0 {
		return nil, false, nil
	}
	session, err := f.investigationSession(d, c.ID)
	if err != nil {
		return nil, true, err
	}
	got, err := session.Call(ctx, name, args)
	if err != nil {
		return nil, true, err
	}
	return investigate.PromptResult(got), true, nil
}

// openInvestigationWallMS is the longest an open investigation runs by default.
const openInvestigationWallMS = 30 * 60 * 1000

func (f *Factory) investigationSession(d model.Domain, caseID string) (*investigate.Session, error) {
	raw, err := f.Store.Get("investigation_dataset", d.ID)
	if err != nil || raw == nil {
		return nil, fmt.Errorf("investigation dataset is not loaded for domain %s", d.ID)
	}
	tables := map[string][]map[string]any{}
	if stored, ok := raw["tables"].(map[string]any); ok {
		for name, rows := range stored {
			tables[name] = rowsFromValue(rows)
		}
	}
	hidden := stringSlice(raw["hidden_columns"])
	data, err := investigate.OpenRecordsHidden(tables, hidden)
	if err != nil {
		return nil, err
	}
	key := f.Store.CurrentTenant() + "/" + d.ID + "/" + caseID
	if caseID == "" {
		key = f.Store.CurrentTenant() + "/" + d.ID + "/loop"
	}
	f.investMu.Lock()
	if f.investBudget == nil {
		f.investBudget = map[string]*investigate.Budget{}
	}
	budget := f.investBudget[key]
	if budget == nil {
		budget = &investigate.Budget{MaxCalls: 32}
		f.investBudget[key] = budget
	}
	f.investMu.Unlock()
	granted := d.PatternVocab.Tools
	return &investigate.Session{Data: data, Budget: budget, Limits: investigate.Limits{}, Granted: granted, Catalog: domainCatalog{f: f, domain: d, investigationID: caseID}}, nil
}

func (f *Factory) saveInvestigationDataset(domainID string, datasets map[string][]map[string]any, hidden []string) error {
	tables := map[string]any{}
	for name, rows := range datasets {
		copied := make([]map[string]any, len(rows))
		copy(copied, rows)
		tables[name] = copied
	}
	return f.save("investigation_dataset", domainID, map[string]any{"id": domainID, "domain_id": domainID, "tables": tables, "hidden_columns": hidden})
}

// StartDatasetInvestigation starts an open investigation for a domain.
func (f *Factory) StartDatasetInvestigation(ctx context.Context, domainID, question string, datasets map[string][]map[string]any) (model.InvestigationRun, error) {
	hidden := f.storedHiddenColumns(domainID)
	if err := f.saveInvestigationDataset(domainID, datasets, hidden); err != nil {
		return model.InvestigationRun{}, err
	}
	req := InvestigationRequest{DomainID: domainID, Question: question, Datasets: datasets, Wait: true, OpenEnded: true, HiddenColumns: hidden}
	if len(datasets) == 1 {
		for _, rows := range datasets {
			req.Records = rows
		}
	}
	run, err := f.StartInvestigationContext(ctx, req)
	if ctx != nil && ctx.Err() != nil && run.ID != "" && !investigationEnded(run) {
		// The caller was stopped, and nobody else waits for the answer.
		run, _ = f.CancelInvestigation(run.ID)
		return run, ctx.Err()
	}
	return run, err
}

// StartRuntimeInvestigation is the runtime entry point for an investigation.
func (f *Factory) StartRuntimeInvestigation(ctx context.Context, domainID, question string) (model.InvestigationRun, error) {
	raw, err := f.Store.Get("investigation_dataset", domainID)
	if err != nil || raw == nil {
		return model.InvestigationRun{}, f.refuse("Investigate", "investigation dataset is not loaded for domain "+domainID)
	}
	tables := map[string][]map[string]any{}
	if stored, ok := raw["tables"].(map[string]any); ok {
		for name, rows := range stored {
			tables[name] = rowsFromValue(rows)
		}
	}
	return f.StartDatasetInvestigation(ctx, domainID, question, tables)
}

func (f *Factory) storedHiddenColumns(domainID string) []string {
	raw, err := f.Store.Get("investigation_dataset", domainID)
	if err != nil || raw == nil {
		return nil
	}
	return stringSlice(raw["hidden_columns"])
}

func (f *Factory) runOpenInvestigation(ctx context.Context, run model.InvestigationRun, req InvestigationRequest) (model.InvestigationRun, error) {
	if req.Swarm || len(req.HoldoutRecords) > 0 || len(req.PartitionBy) > 0 || req.MaxRounds > 1 {
		return f.failInvestigation(run, fmt.Errorf("open-ended investigation cannot honor swarm, holdout, or partition options"))
	}
	datasets := req.Datasets
	if len(datasets) == 0 && len(req.Records) > 0 {
		datasets = map[string][]map[string]any{investigate.DefaultTable: req.Records}
	}
	if len(datasets) == 0 {
		return f.failInvestigation(run, fmt.Errorf("open investigation needs dataset tables"))
	}
	if err := f.saveInvestigationDataset(run.DomainID, datasets, req.HiddenColumns); err != nil {
		return f.failInvestigation(run, err)
	}
	data, err := investigate.OpenRecordsHidden(datasets, req.HiddenColumns)
	if err != nil {
		return f.failInvestigation(run, err)
	}
	d, err := f.getDomain(run.DomainID)
	if err != nil {
		return f.failInvestigation(run, err)
	}
	if len(req.Canaries) > 0 {
		// A sealed run also checks the pack, whose text the agents read.
		if err := investigate.AuditTranscript([]investigate.Call{{Tool: "SKILL.md", Result: d.Skill}}, req.Canaries); err != nil {
			return f.failInvestigation(run, err)
		}
	}
	policy := normalizeSwarmDiscovery(d.SwarmPolicy)
	limit := discoveryLimitUSD(d, policy, req.MaxCostUSD)
	guard := NewBudgetGuard(limit)
	maxTokens := req.MaxTokens
	if maxTokens <= 0 {
		maxTokens = d.SpecialistPolicy.MaxTotalTokens
	}
	if maxTokens <= 0 {
		maxTokens = discovery.DefaultRunTokens
	}
	if seed := proveItSeed(); req.ModelSeed == 0 {
		req.ModelSeed = seed
	}
	if temperature, ok := proveItTemperature(); ok && req.Temperature == nil {
		req.Temperature = &temperature
	}
	spend := &investigationSpend{factory: f, domain: d, guard: guard, reserved: 0}
	// An interrupted run starts over, and what it used before still counts.
	tokens, cost := run.TokensUsed, run.CostUSD
	guard.Commit(0, cost)
	runBudget := &investigate.Budget{MaxCalls: 32 * max(1, len(d.Specialists)), MaxTokens: maxTokens, UsedTokens: tokens}
	agents := d.Specialists
	if len(agents) == 0 {
		granted := d.PatternVocab.Tools
		if len(granted) == 0 {
			granted = investigate.ToolNames()
		}
		agents = []model.SpecialistTemplate{{ID: "investigator", Role: "investigator", Prompt: "Investigate the dataset.", Tools: granted, ModelTier: "worker"}}
	}
	var transcript []map[string]any
	var findings []map[string]any
	incomplete := false
	warning := ""
	for _, agent := range agents {
		if err := ctx.Err(); err != nil {
			run.TokensUsed, run.CostUSD = tokens, cost
			return f.failInvestigation(run, err)
		}
		granted := agent.Tools
		if len(granted) == 0 {
			granted = d.PatternVocab.Tools
		}
		refused := func(tool string) bool { return !agent.MayUse(tool) }
		granted = slices.DeleteFunc(slices.Clone(granted), refused)
		outside := f.agentOutsideTools(ctx, d, run.ID, slices.DeleteFunc(slices.Clone(agent.Tools), refused), len(d.Specialists) == 0)
		session := &investigate.Session{
			Data: data, Budget: runBudget,
			Limits: investigate.Limits{}, Granted: granted, Canaries: req.Canaries, Spend: spend, Guidance: d.Skill,
			Catalog:     domainCatalog{f: f, domain: d, investigationID: run.ID},
			Temperature: req.Temperature, Seed: req.ModelSeed,
			Own: investigate.AgentLimits{Turns: agent.Limits.Turns(0), Reached: agent.Limits.Reached},
		}
		if outside != nil {
			session.Outside = outside
			if err := outside.problem(); err != nil {
				warning = strings.TrimSpace(warning + " MCP tools were unavailable to " + agent.ID + ": " + err.Error())
			}
		}
		provider := f.ProviderFor(first(agent.ModelTier, "worker"))
		if provider == nil {
			provider = f.workerProvider()
		}
		spend.provider = provider
		if (req.Temperature != nil || req.ModelSeed != 0) && !providers.SamplingSupported(providers.ModelOf(provider), req.Temperature != nil, req.ModelSeed != 0) {
			warning = strings.TrimSpace(warning + " sampling was not fixed for this model")
		}
		question := strings.TrimSpace(agent.Prompt + "\n" + first(req.Question, run.Question))
		agentCtx, span := obs.Start(ctx, "invoke_agent "+agent.ID, obs.WithAttrs(
			"gen_ai.operation.name", "invoke_agent", "gen_ai.agent.name", agent.ID))
		got, runErr := session.Run(agentCtx, provider, question, granted)
		span.Set("agent_factory.findings.count", len(got.Findings))
		endStep(span, runErr)
		transcript = append(transcript, transcriptMaps(got.Transcript)...)
		tokens += got.Tokens
		run.Turns += got.Turns
		cost += got.CostUSD
		for _, finding := range got.Findings {
			finding["verified"] = false
			finding["status"] = "unverified"
			finding["agent_id"] = agent.ID
			findings = append(findings, finding)
		}
		if got.Incomplete {
			incomplete = true
			warning = first(warning, got.Warning)
		}
		if got.Warning != "" {
			warning = strings.TrimSpace(warning + " " + got.Warning)
		}
		if runErr != nil {
			run.Transcript = transcript
			run.TokensUsed = tokens
			run.CostUSD = cost
			if strings.Contains(runErr.Error(), "budget") {
				run.Status, run.State = model.InvestigationBudget, model.InvestigationBudget
				run.Error = runErr.Error()
				run.FinishedAt = f.Clock.NowISO()
				run.UpdatedAt = run.FinishedAt
				_ = f.save("investigation_run", run.ID, run)
				return run, nil
			}
			return f.failInvestigation(run, runErr)
		}
	}
	run.Transcript = transcript
	run.TokensUsed = tokens
	run.CostUSD = cost
	run.Patterns = findings
	run.NoPattern = !incomplete && len(findings) == 0
	run.Warning = strings.TrimSpace(warning)
	if incomplete {
		run.Status, run.State = model.InvestigationIncomplete, model.InvestigationIncomplete
		run.Warning = first(run.Warning, "the investigation ended without a final answer")
	} else {
		run.Status, run.State = model.InvestigationCompleted, model.InvestigationCompleted
	}
	run.UpdatedAt = f.Clock.NowISO()
	run.FinishedAt = run.UpdatedAt
	if err := f.save("investigation_run", run.ID, run); err != nil {
		return run, err
	}
	f.event("investigation_completed", map[string]any{"id": run.ID, "domain_id": run.DomainID, "open_ended": true, "unverified": true, "cost_usd": cost})
	return run, nil
}

type investigationSpend struct {
	factory  *Factory
	domain   model.Domain
	guard    *BudgetGuard
	reserved float64
	provider providers.Provider
}

func (s *investigationSpend) BeforeCall(estimateTokens int) error {
	if s == nil || s.guard == nil {
		return nil
	}
	provider := s.provider
	if provider == nil {
		provider = s.factory.workerProvider()
	}
	estimate := s.factory.usageCostFor(s.domain, providers.Usage{TotalTokens: estimateTokens, PromptTokens: estimateTokens}, 0.002, provider)
	if estimate <= 0 {
		estimate = 0.002
	}
	if !s.guard.Reserve(estimate) {
		return fmt.Errorf("investigation cost budget exhausted")
	}
	s.reserved = estimate
	return nil
}

func (s *investigationSpend) AfterCall(tokens int, cost float64) (float64, error) {
	if s == nil || s.guard == nil {
		return cost, nil
	}
	if cost <= 0 {
		provider := s.provider
		if provider == nil {
			provider = s.factory.workerProvider()
		}
		cost = s.factory.usageCostFor(s.domain, providers.Usage{TotalTokens: tokens}, 0.002, provider)
	}
	s.guard.Commit(s.reserved, cost)
	s.reserved = 0
	if stopped, reason := s.guard.Stopped(); stopped {
		return cost, fmt.Errorf("investigation cost budget exhausted: %s", reason)
	}
	return cost, nil
}

func transcriptMaps(calls []investigate.Call) []map[string]any {
	out := make([]map[string]any, 0, len(calls))
	for _, call := range calls {
		out = append(out, map[string]any{"tool": call.Tool, "args": call.Args, "result": call.Result, "error": call.Error})
		if call.Untrusted {
			out[len(out)-1]["untrusted"] = true
		}
	}
	return out
}
