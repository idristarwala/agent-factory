package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/discovery"
	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/source"
	"github.com/idristarwala/agent-factory/internal/store"
)

const toolCompareRecords = "compare_records"

// InvestigationRequest starts a dataset-level discovery run.
type InvestigationRequest struct {
	DomainID   string           `json:"domain_id"`
	Question   string           `json:"question"`
	Records    []map[string]any `json:"records,omitempty"`
	Sources    []string         `json:"sources,omitempty"`
	Filters    map[string]any   `json:"filters,omitempty"`
	TimeRange  map[string]any   `json:"time_range,omitempty"`
	Measures   []string         `json:"measures,omitempty"`
	GroupBy    []string         `json:"group_by,omitempty"`
	MaxRows    int              `json:"max_rows,omitempty"`
	MaxTokens  int              `json:"max_tokens,omitempty"`
	MaxCostUSD float64          `json:"max_cost_usd,omitempty"`
	MaxWallMS  int              `json:"max_wall_ms,omitempty"`
	Wait       bool             `json:"wait,omitempty"`
}

func (f *Factory) compareRecordsTool() registeredTool {
	return builtinTool(toolCompareRecords, "Compare numeric, categorical, and time fields across records and return ranked slices with counts, effect sizes, and supporting evidence.", map[string]any{
		"type": "object",
		"properties": map[string]any{
			"records":  map[string]any{"type": "array"},
			"group_by": map[string]any{"type": "array"},
			"measure":  map[string]any{"type": "string"},
			"outcome":  map[string]any{"type": "string"},
		},
	})
}

func (f *Factory) handleCompareRecordsTool(name string, args map[string]any) (any, bool, error) {
	if name != toolCompareRecords {
		return nil, false, nil
	}
	records := recordsFromAny(args["records"])
	opt := discovery.Options{
		Measure: strings.TrimSpace(fmt.Sprint(args["measure"])),
		Outcome: strings.TrimSpace(fmt.Sprint(args["outcome"])),
	}
	if opt.Measure == "<nil>" {
		opt.Measure = ""
	}
	if opt.Outcome == "<nil>" {
		opt.Outcome = ""
	}
	opt.GroupBy = stringSlice(args["group_by"])
	got, err := discovery.Compare(records, opt)
	return got, true, err
}

// StartInvestigation opens a durable dataset investigation. Single-case Propose is unchanged.
func (f *Factory) StartInvestigation(req InvestigationRequest) (model.InvestigationRun, error) {
	if strings.TrimSpace(req.DomainID) == "" {
		return model.InvestigationRun{}, f.refuse("Investigate", "domain_id is required")
	}
	if strings.TrimSpace(req.Question) == "" {
		return model.InvestigationRun{}, f.refuse("Investigate", "question is required")
	}
	if _, err := f.getDomain(req.DomainID); err != nil {
		return model.InvestigationRun{}, err
	}
	now := f.Clock.NowISO()
	run := model.InvestigationRun{
		ID: ids.New("inv"), DomainID: req.DomainID, TenantID: f.Store.CurrentTenant(),
		Question: req.Question, Status: model.InvestigationQueued, State: model.InvestigationQueued,
		Sources: append([]string{}, req.Sources...), Filters: req.Filters, TimeRange: req.TimeRange,
		Measures: append([]string{}, req.Measures...), GroupBy: append([]string{}, req.GroupBy...),
		Budget: map[string]any{
			"max_rows": req.MaxRows, "max_tokens": req.MaxTokens, "max_cost_usd": req.MaxCostUSD, "max_wall_ms": req.MaxWallMS,
		},
		CreatedAt: now, UpdatedAt: now,
	}
	if err := f.save("investigation_run", run.ID, run); err != nil {
		return run, err
	}
	if req.Wait {
		return f.runInvestigation(context.Background(), run.ID, req)
	}
	go func() {
		_, _ = f.runInvestigation(context.Background(), run.ID, req)
	}()
	return run, nil
}

func (f *Factory) runInvestigation(ctx context.Context, id string, req InvestigationRequest) (model.InvestigationRun, error) {
	run, err := f.getInvestigation(id)
	if err != nil {
		return run, err
	}
	if run.TenantID != "" {
		ctx = store.WithTenant(ctx, run.TenantID)
		unbind := store.BindRequestTenant(ctx)
		defer unbind()
	}
	if req.MaxWallMS <= 0 {
		req.MaxWallMS = 30000
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(req.MaxWallMS)*time.Millisecond)
	defer cancel()
	f.investMu.Lock()
	if f.investCancel == nil {
		f.investCancel = map[string]context.CancelFunc{}
	}
	f.investCancel[id] = cancel
	f.investMu.Unlock()
	defer func() {
		f.investMu.Lock()
		delete(f.investCancel, id)
		f.investMu.Unlock()
	}()

	run.Status, run.State = model.InvestigationRunning, model.InvestigationRunning
	run.UpdatedAt = f.Clock.NowISO()
	_ = f.save("investigation_run", run.ID, run)

	records, snap, err := f.materializeInvestigationDataset(req)
	if err != nil {
		return f.failInvestigation(run, err)
	}
	if err := f.save("dataset_snapshot", snap.ID, snap); err != nil {
		return f.failInvestigation(run, err)
	}
	run.SnapshotID = snap.ID
	run.SnapshotVersion = snap.Version
	run.Truncated = snap.Truncated
	run.Warning = snap.Warning
	if snap.Truncated {
		run.Warning = strings.TrimSpace(snap.Warning + " pattern validation cannot treat truncated data as complete")
	}

	discoveryRecs, holdoutRecs, discoveryIDs, holdoutIDs := splitHoldout(records)
	run.DiscoveryIDs = discoveryIDs
	run.HoldoutIDs = holdoutIDs

	if cancelled, current := f.investigationCancelled(id); cancelled {
		return current, nil
	}
	if ctx.Err() != nil {
		run.Status, run.State = model.InvestigationBudget, model.InvestigationBudget
		run.Error = "investigation exceeded time budget"
		run.FinishedAt = f.Clock.NowISO()
		run.UpdatedAt = run.FinishedAt
		_ = f.save("investigation_run", run.ID, run)
		return run, nil
	}

	measure := ""
	if len(req.Measures) > 0 {
		measure = req.Measures[0]
	}
	outcome := ""
	if len(req.Measures) > 1 {
		outcome = req.Measures[1]
	}
	compared, err := discovery.Compare(discoveryRecs, discovery.Options{
		GroupBy: req.GroupBy, Measure: measure, Outcome: outcome, TimeField: timeField(req), MinSupport: 2,
	})
	if err != nil {
		return f.failInvestigation(run, err)
	}
	patterns := rankPatterns(req.Question, compared, holdoutRecs, snap)
	run.Patterns = patterns
	run.NoPattern = len(patterns) == 0
	run.Status, run.State = model.InvestigationCompleted, model.InvestigationCompleted
	run.UpdatedAt = f.Clock.NowISO()
	run.FinishedAt = run.UpdatedAt
	if err := f.save("investigation_run", run.ID, run); err != nil {
		return run, err
	}
	f.event("investigation_completed", map[string]any{"id": run.ID, "domain_id": run.DomainID, "patterns": len(patterns), "no_pattern": run.NoPattern})
	return run, nil
}

func (f *Factory) materializeInvestigationDataset(req InvestigationRequest) ([]discovery.Record, model.DatasetSnapshot, error) {
	snap := model.DatasetSnapshot{
		ID: ids.New("dsnap"), DomainID: req.DomainID, Version: 1, Complete: true, CreatedAt: f.Clock.NowISO(),
	}
	var raw []map[string]any
	if len(req.Records) > 0 {
		raw = append(raw, req.Records...)
	}
	if len(req.Sources) > 0 {
		d, err := f.getDomain(req.DomainID)
		if err != nil {
			return nil, snap, err
		}
		src := f.sourceFor(req.DomainID)
		decl := f.Declaratives[req.DomainID]
		for _, name := range req.Sources {
			lookup := sourceLookup(src, source.Request{Fact: name, Input: req.Filters})
			if lookup.Status != model.EvidencePresent {
				return nil, snap, errs.Refuse("investigation source " + name + " is " + string(lookup.Status))
			}
			if lookup.Truncated {
				snap.Truncated = true
				snap.Complete = false
				snap.Warning = lookup.Warning
			}
			raw = append(raw, rowsFromValue(lookup.Value)...)
			_ = d
			_ = decl
		}
	}
	if req.MaxRows > 0 && len(raw) > req.MaxRows {
		raw = raw[:req.MaxRows]
		snap.Truncated = true
		snap.Complete = false
		snap.Warning = fmt.Sprintf("investigation truncated at max_rows=%d", req.MaxRows)
	}
	raw = applyFilters(raw, req.Filters, req.TimeRange)
	records := make([]discovery.Record, 0, len(raw))
	for i, row := range raw {
		id := strings.TrimSpace(fmt.Sprint(row["id"]))
		if id == "" || id == "<nil>" {
			id = fmt.Sprintf("row-%d", i+1)
			row["id"] = id
		}
		fields := map[string]any{}
		for k, v := range row {
			fields[k] = v
		}
		records = append(records, discovery.Record{ID: id, Fields: fields})
		snap.Records = append(snap.Records, row)
	}
	snap.RowCount = len(snap.Records)
	if snap.RowCount == 0 {
		snap.Complete = !snap.Truncated
	}
	return records, snap, nil
}

func (f *Factory) GetInvestigation(id string) (model.InvestigationRun, error) {
	return f.getInvestigation(id)
}

func (f *Factory) ListInvestigations(domainID string) ([]model.InvestigationRun, error) {
	rows, err := f.Store.All("investigation_run")
	if err != nil {
		return nil, err
	}
	out := make([]model.InvestigationRun, 0, len(rows))
	for _, raw := range rows {
		run, err := decode[model.InvestigationRun](raw)
		if err != nil {
			continue
		}
		if domainID != "" && run.DomainID != domainID {
			continue
		}
		out = append(out, run)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt < out[j].CreatedAt })
	return out, nil
}

func (f *Factory) InvestigationResults(id string) (map[string]any, error) {
	run, err := f.getInvestigation(id)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"id": run.ID, "status": run.Status, "question": run.Question, "patterns": run.Patterns,
		"no_pattern": run.NoPattern, "truncated": run.Truncated, "warning": run.Warning,
		"snapshot_id": run.SnapshotID, "discovery_ids": run.DiscoveryIDs, "holdout_ids": run.HoldoutIDs,
	}, nil
}

func (f *Factory) CancelInvestigation(id string) (model.InvestigationRun, error) {
	run, err := f.getInvestigation(id)
	if err != nil {
		return run, err
	}
	run.CancelRequested = true
	if run.Status == model.InvestigationQueued || run.Status == model.InvestigationRunning {
		run.Status, run.State = model.InvestigationCancelled, model.InvestigationCancelled
		run.FinishedAt = f.Clock.NowISO()
	}
	run.UpdatedAt = f.Clock.NowISO()
	f.investMu.Lock()
	if cancel := f.investCancel[id]; cancel != nil {
		cancel()
	}
	f.investMu.Unlock()
	if err := f.save("investigation_run", run.ID, run); err != nil {
		return run, err
	}
	return run, nil
}

func (f *Factory) rehydrateInvestigations() error {
	rows, err := f.Store.All("investigation_run")
	if err != nil {
		return err
	}
	for _, raw := range rows {
		run, err := decode[model.InvestigationRun](raw)
		if err != nil {
			continue
		}
		if run.Status != model.InvestigationQueued && run.Status != model.InvestigationRunning {
			continue
		}
		req := InvestigationRequest{
			DomainID: run.DomainID, Question: run.Question, Sources: run.Sources, Filters: run.Filters,
			TimeRange: run.TimeRange, Measures: run.Measures, GroupBy: run.GroupBy, Wait: false,
		}
		if run.SnapshotID != "" {
			if snapRaw, err := f.Store.Get("dataset_snapshot", run.SnapshotID); err == nil && snapRaw != nil {
				snap, _ := decode[model.DatasetSnapshot](snapRaw)
				req.Records = snap.Records
			}
		}
		go func(id string, req InvestigationRequest) {
			_, _ = f.runInvestigation(context.Background(), id, req)
		}(run.ID, req)
	}
	return nil
}

func (f *Factory) getInvestigation(id string) (model.InvestigationRun, error) {
	run, err := store.GetTyped[model.InvestigationRun](f.Store, "investigation_run", id)
	if err != nil || run.ID == "" {
		return model.InvestigationRun{}, errs.Refuse("unknown investigation " + id)
	}
	return run, nil
}

func (f *Factory) failInvestigation(run model.InvestigationRun, err error) (model.InvestigationRun, error) {
	run.Status, run.State = model.InvestigationFailed, model.InvestigationFailed
	run.Error = err.Error()
	run.UpdatedAt = f.Clock.NowISO()
	run.FinishedAt = run.UpdatedAt
	_ = f.save("investigation_run", run.ID, run)
	return run, err
}

func (f *Factory) investigationCancelled(id string) (bool, model.InvestigationRun) {
	run, err := f.getInvestigation(id)
	if err != nil {
		return false, run
	}
	return run.CancelRequested || run.Status == model.InvestigationCancelled, run
}

func splitHoldout(records []discovery.Record) (discoveryRecs, holdout []discovery.Record, discoveryIDs, holdoutIDs []string) {
	for i, rec := range records {
		if i%10 >= 7 {
			holdout = append(holdout, rec)
			holdoutIDs = append(holdoutIDs, rec.ID)
			continue
		}
		discoveryRecs = append(discoveryRecs, rec)
		discoveryIDs = append(discoveryIDs, rec.ID)
	}
	if len(discoveryRecs) == 0 {
		return records, nil, idsOf(records), nil
	}
	return discoveryRecs, holdout, discoveryIDs, holdoutIDs
}

func rankPatterns(question string, compared discovery.Result, holdout []discovery.Record, snap model.DatasetSnapshot) []map[string]any {
	var out []map[string]any
	for i, cand := range compared.Candidates {
		status := "candidate"
		if snap.Truncated {
			status = "incomplete_truncated_data"
		} else if holdoutConsistent(cand, holdout) {
			status = "holdout_consistent"
		} else if len(holdout) > 0 {
			status = "holdout_inconsistent"
		}
		item := map[string]any{
			"rank": i + 1, "slice": cand.Slice, "scope": cand.Scope, "mechanism": cand.Mechanism,
			"question": question, "support": cand.Support, "effect_size": cand.EffectSize, "p_value": cand.PValue,
			"supporting_ids": cand.SupportingIDs, "contradicting_ids": cand.ContradictingIDs,
			"missing": cand.Missing, "type_mismatch": cand.TypeMismatch, "validation_status": status,
			"measure_mean": cand.MeasureMean, "rest_mean": cand.RestMean,
		}
		out = append(out, item)
	}
	return out
}

func holdoutConsistent(cand discovery.Candidate, holdout []discovery.Record) bool {
	if len(holdout) == 0 {
		return false
	}
	matched := 0
	for _, rec := range holdout {
		if discovery.ScopeApplies(cand.Scope, rec) {
			matched++
		}
	}
	return matched > 0
}

func recordsFromAny(v any) []discovery.Record {
	rows := rowsFromValue(v)
	out := make([]discovery.Record, 0, len(rows))
	for i, row := range rows {
		id := strings.TrimSpace(fmt.Sprint(row["id"]))
		if id == "" || id == "<nil>" {
			id = fmt.Sprintf("row-%d", i+1)
		}
		out = append(out, discovery.Record{ID: id, Fields: row})
	}
	return out
}

func rowsFromValue(v any) []map[string]any {
	switch t := v.(type) {
	case []map[string]any:
		return t
	case []any:
		var out []map[string]any
		for _, item := range t {
			if m, ok := item.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	case map[string]any:
		if rows, ok := t["rows"]; ok {
			return rowsFromValue(rows)
		}
		return []map[string]any{t}
	default:
		raw, err := json.Marshal(v)
		if err != nil {
			return nil
		}
		var rows []map[string]any
		if json.Unmarshal(raw, &rows) == nil {
			return rows
		}
		return nil
	}
}

func applyFilters(rows []map[string]any, filters, timeRange map[string]any) []map[string]any {
	if len(filters) == 0 && len(timeRange) == 0 {
		return rows
	}
	var out []map[string]any
	for _, row := range rows {
		keep := true
		for k, want := range filters {
			if fmt.Sprint(row[k]) != fmt.Sprint(want) {
				keep = false
				break
			}
		}
		if keep {
			out = append(out, row)
		}
	}
	return out
}

func timeField(req InvestigationRequest) string {
	if req.TimeRange != nil {
		if field, _ := req.TimeRange["field"].(string); field != "" {
			return field
		}
	}
	return ""
}

func idsOf(records []discovery.Record) []string {
	out := make([]string, 0, len(records))
	for _, rec := range records {
		out = append(out, rec.ID)
	}
	return out
}
