package engine

import (
	"context"
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/investigate"
	"github.com/idristarwala/agent-factory/internal/model"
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

func (f *Factory) handleInvestigationTool(d model.Domain, name string, args map[string]any) (any, bool, error) {
	if !investigate.IsTool(name) {
		return nil, false, nil
	}
	session, err := f.investigationSession(d.ID)
	if err != nil {
		return nil, true, err
	}
	got, err := session.Call(name, args)
	return got, true, err
}

func (f *Factory) investigationSession(domainID string) (*investigate.Session, error) {
	raw, err := f.Store.Get("investigation_dataset", domainID)
	if err != nil || raw == nil {
		return nil, fmt.Errorf("investigation dataset is not loaded for domain %s", domainID)
	}
	tables := map[string][]map[string]any{}
	if stored, ok := raw["tables"].(map[string]any); ok {
		for name, rows := range stored {
			tables[name] = rowsFromValue(rows)
		}
	}
	data, err := investigate.OpenRecords(tables)
	if err != nil {
		return nil, err
	}
	f.investMu.Lock()
	if f.investBudget == nil {
		f.investBudget = map[string]*investigate.Budget{}
	}
	budget := f.investBudget[domainID]
	if budget == nil {
		budget = &investigate.Budget{MaxCalls: 32}
		f.investBudget[domainID] = budget
	}
	f.investMu.Unlock()
	return &investigate.Session{Data: data, Budget: budget, Limits: investigate.Limits{}}, nil
}

func (f *Factory) saveInvestigationDataset(domainID string, datasets map[string][]map[string]any) error {
	tables := map[string]any{}
	for name, rows := range datasets {
		copied := make([]map[string]any, len(rows))
		copy(copied, rows)
		tables[name] = copied
	}
	return f.save("investigation_dataset", domainID, map[string]any{"id": domainID, "domain_id": domainID, "tables": tables})
}

// StartDatasetInvestigation starts an open investigation for a domain.
func (f *Factory) StartDatasetInvestigation(ctx context.Context, domainID, question string, datasets map[string][]map[string]any) (model.InvestigationRun, error) {
	if err := f.saveInvestigationDataset(domainID, datasets); err != nil {
		return model.InvestigationRun{}, err
	}
	f.investMu.Lock()
	if f.investBudget == nil {
		f.investBudget = map[string]*investigate.Budget{}
	}
	f.investBudget[domainID] = &investigate.Budget{MaxCalls: 32}
	f.investMu.Unlock()
	req := InvestigationRequest{DomainID: domainID, Question: question, Datasets: datasets, Wait: true, OpenEnded: true}
	if len(datasets) == 1 {
		for _, rows := range datasets {
			req.Records = rows
		}
	}
	return f.StartInvestigation(req)
}

// StartRuntimeInvestigation is the runtime entry point for an investigation.
func (f *Factory) StartRuntimeInvestigation(domainID, question string) (model.InvestigationRun, error) {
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
	return f.StartDatasetInvestigation(context.Background(), domainID, question, tables)
}

func (f *Factory) runOpenInvestigation(ctx context.Context, run model.InvestigationRun, req InvestigationRequest) (model.InvestigationRun, error) {
	datasets := req.Datasets
	if len(datasets) == 0 && len(req.Records) > 0 {
		datasets = map[string][]map[string]any{investigate.DefaultTable: req.Records}
	}
	if len(datasets) == 0 {
		return f.failInvestigation(run, fmt.Errorf("open investigation needs dataset tables"))
	}
	if err := f.saveInvestigationDataset(run.DomainID, datasets); err != nil {
		return f.failInvestigation(run, err)
	}
	data, err := investigate.OpenRecords(datasets)
	if err != nil {
		return f.failInvestigation(run, err)
	}
	session := &investigate.Session{Data: data, Budget: &investigate.Budget{MaxCalls: 32, MaxTokens: req.MaxTokens}, Limits: investigate.Limits{}}
	d, err := f.getDomain(run.DomainID)
	if err != nil {
		return f.failInvestigation(run, err)
	}
	granted := d.PatternVocab.Tools
	if len(granted) == 0 {
		granted = investigate.ToolNames()
	}
	provider := f.workerProvider()
	if provider == nil {
		provider = f.Provider
	}
	got, err := session.Run(ctx, provider, first(req.Question, run.Question), granted)
	run.Transcript = transcriptMaps(got.Transcript)
	run.TokensUsed = got.Tokens
	if err != nil {
		if strings.Contains(err.Error(), "budget") {
			run.Status, run.State = model.InvestigationBudget, model.InvestigationBudget
			run.Error = err.Error()
			run.FinishedAt = f.Clock.NowISO()
			run.UpdatedAt = run.FinishedAt
			_ = f.save("investigation_run", run.ID, run)
			return run, nil
		}
		return f.failInvestigation(run, err)
	}
	run.Patterns = got.Findings
	run.NoPattern = len(got.Findings) == 0
	run.Status, run.State = model.InvestigationCompleted, model.InvestigationCompleted
	run.UpdatedAt = f.Clock.NowISO()
	run.FinishedAt = run.UpdatedAt
	if err := f.save("investigation_run", run.ID, run); err != nil {
		return run, err
	}
	f.event("investigation_completed", map[string]any{"id": run.ID, "domain_id": run.DomainID, "open_ended": true, "calls": got.Calls, "audit": got.Audit})
	return run, nil
}

func transcriptMaps(calls []investigate.Call) []map[string]any {
	out := make([]map[string]any, 0, len(calls))
	for _, call := range calls {
		out = append(out, map[string]any{"tool": call.Tool, "args": call.Args, "result": call.Result, "error": call.Error})
	}
	return out
}
