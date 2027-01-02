package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"sort"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/confine"
	"github.com/idristarwala/agent-factory/internal/discovery"
	"github.com/idristarwala/agent-factory/internal/done"
	"github.com/idristarwala/agent-factory/internal/economics"
	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/redact"
	"github.com/idristarwala/agent-factory/internal/source"
	"github.com/idristarwala/agent-factory/internal/store"
)

const toolCompareRecords = "compare_records"

// InvestigationRequest starts a dataset-level discovery run.
type InvestigationRequest struct {
	DomainID        string                      `json:"domain_id"`
	Question        string                      `json:"question"`
	Records         []map[string]any            `json:"records,omitempty"`
	Sources         []string                    `json:"sources,omitempty"`
	Filters         map[string]any              `json:"filters,omitempty"`
	TimeRange       map[string]any              `json:"time_range,omitempty"`
	Measures        []string                    `json:"measures,omitempty"`
	GroupBy         []string                    `json:"group_by,omitempty"`
	MaxRows         int                         `json:"max_rows,omitempty"`
	MaxTokens       int                         `json:"max_tokens,omitempty"`
	MaxPromptTokens int                         `json:"max_prompt_tokens,omitempty"`
	MaxCostUSD      float64                     `json:"max_cost_usd,omitempty"`
	MaxWallMS       int                         `json:"max_wall_ms,omitempty"`
	Wait            bool                        `json:"wait,omitempty"`
	Swarm           bool                        `json:"swarm,omitempty"`
	Seed            int64                       `json:"seed,omitempty"`
	PartitionBy     []string                    `json:"partition_by,omitempty"`
	PartitionKind   string                      `json:"partition_kind,omitempty"`
	MaxRounds       int                         `json:"max_rounds,omitempty"`
	HoldoutRecords  []map[string]any            `json:"holdout_records,omitempty"`
	Scripts         []string                    `json:"scripts,omitempty"`
	DoneCriteria    *model.DoneCriteria         `json:"done_criteria,omitempty"`
	Intake          *bool                       `json:"intake,omitempty"`
	Unattended      bool                        `json:"-"`
	InvestigationID string                      `json:"-"`
	MemoryScope     string                      `json:"memory_scope,omitempty"`
	CleanMemory     bool                        `json:"clean_memory,omitempty"`
	Budget          *discovery.Budget           `json:"-"`
	Temperature     *float64                    `json:"temperature,omitempty"`
	ModelSeed       int64                       `json:"model_seed,omitempty"`
	Tables          map[string][]map[string]any `json:"tables,omitempty"`
	Paths           []string                    `json:"paths,omitempty"`
	Datasets        map[string][]map[string]any `json:"datasets,omitempty"`
	OpenEnded       bool                        `json:"open_ended,omitempty"`
	HiddenColumns   []string                    `json:"hidden_columns,omitempty"`
	Canaries        []string                    `json:"canaries,omitempty"`
	// Economics names price and cost columns or gives rates, so that findings can be
	// ranked by money. What the columns already say does not need repeating.
	Economics *economics.Economics `json:"economics,omitempty"`
	// IdempotencyKey makes a repeated start return the first run.
	IdempotencyKey string `json:"idempotency_key,omitempty"`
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
	return f.StartInvestigationContext(f.baseContext(), req)
}

// StartInvestigationContext opens a durable dataset investigation with the caller's context.
func (f *Factory) StartInvestigationContext(ctx context.Context, req InvestigationRequest) (model.InvestigationRun, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(req.DomainID) == "" {
		return model.InvestigationRun{}, f.refuse("Investigate", "domain_id is required")
	}
	if strings.TrimSpace(req.Question) == "" {
		return model.InvestigationRun{}, f.refuse("Investigate", "question is required")
	}
	if _, err := f.getDomain(req.DomainID); err != nil {
		return model.InvestigationRun{}, err
	}
	if err := investigationEconomics(req).Validate(); err != nil {
		return model.InvestigationRun{}, f.refuse("Investigate", err.Error())
	}
	req.IdempotencyKey = strings.TrimSpace(req.IdempotencyKey)
	hash, err := investigationRequestHash(req)
	if err != nil {
		return model.InvestigationRun{}, err
	}
	if req.IdempotencyKey != "" {
		stored, err := f.Store.Recall(investigationKey(req.DomainID, req.IdempotencyKey))
		if err != nil {
			return model.InvestigationRun{}, err
		}
		if stored != nil {
			return f.repeatInvestigation(ctx, stored, hash, req.Wait)
		}
	}
	now := f.Clock.NowISO()
	run := model.InvestigationRun{
		ID: ids.New("inv"), DomainID: req.DomainID, TenantID: f.Store.CurrentTenant(),
		Question: req.Question, Status: model.InvestigationQueued, State: model.InvestigationQueued,
		Sources: append([]string{}, req.Sources...), Filters: req.Filters, TimeRange: req.TimeRange,
		Measures: append([]string{}, req.Measures...), GroupBy: append([]string{}, req.GroupBy...),
		Budget: map[string]any{
			"max_rows": req.MaxRows, "max_tokens": req.MaxTokens, "max_prompt_tokens": req.MaxPromptTokens, "max_cost_usd": req.MaxCostUSD, "max_wall_ms": req.MaxWallMS,
			"memory_scope": req.MemoryScope, "clean_memory": req.CleanMemory,
			"temperature": req.Temperature, "economics": req.Economics,
		},
		Swarm: req.Swarm || len(req.PartitionBy) > 0 || req.MaxRounds > 1, Seed: req.Seed,
		PartitionBy: append([]string{}, req.PartitionBy...), PartitionKind: req.PartitionKind, MaxRounds: req.MaxRounds,
		HoldoutRecords: append([]map[string]any{}, req.HoldoutRecords...), Scripts: append([]string{}, req.Scripts...),
		CreatedAt: now, UpdatedAt: now,
	}
	if req.DoneCriteria != nil {
		normalized, normErr := done.Normalize(*req.DoneCriteria)
		if normErr != nil {
			return model.InvestigationRun{}, f.refuse("Investigate", normErr.Error())
		}
		run.DoneCriteria = &normalized
	} else if d, dErr := f.getDomain(req.DomainID); dErr == nil && d.DoneCriteria != nil {
		run.DoneCriteria = d.DoneCriteria
	} else {
		run.DoneUnchecked = true
	}
	paused := false
	if d, dErr := f.getDomain(req.DomainID); dErr == nil {
		var intakeErr error
		if paused, intakeErr = f.startInvestigationIntake(&run, d, req.Intake, req.Unattended); intakeErr != nil {
			return run, intakeErr
		}
		if paused {
			run.IntakeRecords = append([]map[string]any{}, req.Records...)
		}
	}
	stored, err := f.admitInvestigation(run, req, hash, !paused, first(obs.Traceparent(ctx), obs.Traceparent(f.baseContext())))
	if err != nil {
		return run, err
	}
	if stored != nil {
		return f.repeatInvestigation(ctx, stored, hash, req.Wait)
	}
	if paused {
		return run, nil
	}
	if req.Wait {
		return f.waitForInvestigation(ctx, run.ID)
	}
	f.kickInvestigations()
	return run, nil
}

func (f *Factory) runInvestigation(ctx context.Context, id string, req InvestigationRequest) (run model.InvestigationRun, err error) {
	ctx, span := obs.Start(obs.WithDomain(ctx, req.DomainID), "investigation.run", obs.WithAttrs("agent_factory.investigation.id", id))
	finished := obs.InvestigationStarted()
	defer func() {
		status := run.Status
		if interrupted(ctx) && status != model.InvestigationCompleted {
			status = "interrupted"
		} else if err != nil {
			status = model.InvestigationFailed
		}
		finished(status, first(run.StopReason, "max_wall_time"))
		traceInvestigation(span, run)
		endStep(span, err)
	}()
	return f.investigate(ctx, id, req)
}

// interrupted reports that the work was stopped from outside, by a shutdown, a
// lost lease or a cancel request, and did not run out of time.
func interrupted(ctx context.Context) bool { return errors.Is(ctx.Err(), context.Canceled) }

func (f *Factory) investigate(ctx context.Context, id string, req InvestigationRequest) (model.InvestigationRun, error) {
	run, err := f.getInvestigation(id)
	if err != nil {
		return run, err
	}
	run.TraceID = obs.SpanFrom(ctx).Trace()
	if run.TenantID != "" {
		ctx = store.WithTenant(ctx, run.TenantID)
		f = f.WithTenant(ctx)
	}
	if req.MaxWallMS <= 0 {
		req.MaxWallMS = 30000
		if req.OpenEnded {
			// Every step of an open investigation waits for a model.
			req.MaxWallMS = openInvestigationWallMS
		}
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(req.MaxWallMS)*time.Millisecond)
	defer cancel()
	outside := f.loopOutsideTools(ctx, id, req)
	loop := &discovery.Loop{Host: factoryDiscoveryHost{f: f, outside: outside}, RetainCatalogs: true}
	ctx = context.WithValue(ctx, discoveryLoopKey{}, loop)
	f.investMu.Lock()
	if f.investLoops == nil {
		f.investLoops = map[string]*discovery.Loop{}
	}
	f.investLoops[id] = loop
	f.investMu.Unlock()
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
		if loop := f.investigationLoop(id); loop != nil {
			loop.CloseCatalogs()
			f.dropInvestigationLoop(id)
		}
	}()

	if cancelled, current := f.investigationCancelled(id); cancelled {
		return current, nil
	}
	run.Status, run.State = model.InvestigationRunning, model.InvestigationRunning
	run.UpdatedAt = f.Clock.NowISO()
	if saved, err := f.saveRun(run); err == nil && runCancelled(saved) {
		return saved, nil
	}
	req.InvestigationID = run.ID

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

	if outside != nil && !req.OpenEnded && (wantsSwarm(req) || run.Swarm) {
		if err := outside.problem(); err != nil {
			run.Warning = strings.TrimSpace(run.Warning + " MCP tools were unavailable: " + err.Error())
		}
	}

	var timeFields []string
	if d, err := f.getDomain(req.DomainID); err == nil {
		timeFields = d.PatternVocab.TimeFields
	}
	discoveryRecs, holdoutRecs, discoveryIDs, holdoutIDs := splitHoldoutFor(records, timeFields)
	if len(req.HoldoutRecords) > 0 {
		discoveryRecs = records
		holdoutRecs = recordsFromAny(req.HoldoutRecords)
		discoveryIDs = idsOf(records)
		holdoutIDs = idsOf(holdoutRecs)
	}
	run.DiscoveryIDs = discoveryIDs
	run.HoldoutIDs = holdoutIDs

	if cancelled, current := f.investigationCancelled(id); cancelled {
		return current, nil
	}
	if interrupted(ctx) {
		return run, ctx.Err()
	}
	if ctx.Err() != nil {
		run.Status, run.State = model.InvestigationBudget, model.InvestigationBudget
		run.Error = "investigation exceeded time budget"
		run.FinishedAt = f.Clock.NowISO()
		run.UpdatedAt = run.FinishedAt
		return f.endRun(run)
	}

	measure := ""
	if len(req.Measures) > 0 {
		measure = req.Measures[0]
	}
	outcome := ""
	if len(req.Measures) > 1 {
		outcome = req.Measures[1]
	}
	if req.OpenEnded {
		return f.runOpenInvestigation(ctx, run, req)
	}

	if wantsSwarm(req) || run.Swarm {
		if len(req.HoldoutRecords) == 0 && len(run.HoldoutRecords) > 0 {
			req.HoldoutRecords = run.HoldoutRecords
		}
		return f.runSwarmInvestigation(ctx, run, req, records, snap, discoveryRecs, holdoutRecs)
	}

	if measure == "" && len(discoveryRecs) > 0 {
		picked, options := discovery.PickMeasure(req.Question, discoveryRecs, append(append([]string{}, req.GroupBy...), timeField(req)))
		switch {
		case picked != "":
			measure = picked
			run.Measures = []string{picked}
			run.Warning = strings.TrimSpace(run.Warning + " no measure was named, so " + picked + " was used")
		case len(options) > 0:
			return f.failInvestigation(run, fmt.Errorf("could not tell which column the question is about; name one as the measure: %s", strings.Join(options, ", ")))
		default:
			run.Warning = strings.TrimSpace(run.Warning + " the records have no numeric column, so nothing was compared")
		}
	}

	compared, err := discovery.Compare(discoveryRecs, discovery.Options{
		GroupBy: req.GroupBy, Measure: measure, Outcome: outcome, TimeField: timeField(req), MinSupport: 2,
		Valuer: economics.NewValuer(recordsToMaps(discoveryRecs), investigationEconomics(req)),
	})
	if err != nil {
		return f.failInvestigation(run, err)
	}
	patterns := rankPatterns(req.Question, measure, compared, discoveryRecs, holdoutRecs, snap)
	run.Patterns = patterns
	run.NoPattern = len(patterns) == 0
	run.Status, run.State = model.InvestigationCompleted, model.InvestigationCompleted
	run.UpdatedAt = f.Clock.NowISO()
	run.FinishedAt = run.UpdatedAt
	gated, gateErr := f.finishInvestigationDone(run)
	if gateErr != nil {
		return run, gateErr
	}
	run = gated
	if run, err = f.saveRun(run); err != nil || runCancelled(run) {
		return run, err
	}
	f.event("investigation_completed", map[string]any{"id": run.ID, "domain_id": run.DomainID, "patterns": len(patterns), "no_pattern": run.NoPattern, "status": run.Status})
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
	if len(req.Tables) > 0 {
		names := make([]string, 0, len(req.Tables))
		for name := range req.Tables {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			for _, row := range req.Tables[name] {
				copied := map[string]any{}
				for k, v := range row {
					copied[k] = v
				}
				if strings.TrimSpace(fmt.Sprint(copied["table"])) == "" || fmt.Sprint(copied["table"]) == "<nil>" {
					copied["table"] = name
				}
				raw = append(raw, copied)
			}
		}
	}
	if len(req.Paths) > 0 {
		for _, candidate := range req.Paths {
			path, err := confine.Path(confine.RootFromEnv(), candidate)
			if err != nil {
				return nil, snap, err
			}
			_, rows, err := source.LoadTableFile(path)
			if err != nil {
				return nil, snap, err
			}
			name := source.TableNameFromPath(path)
			for _, row := range rows {
				copied := map[string]any{}
				for k, v := range row {
					copied[k] = v
				}
				if strings.TrimSpace(fmt.Sprint(copied["table"])) == "" || fmt.Sprint(copied["table"]) == "<nil>" {
					copied["table"] = name
				}
				raw = append(raw, copied)
			}
		}
	}
	if len(req.Sources) > 0 {
		d, err := f.getDomain(req.DomainID)
		if err != nil {
			return nil, snap, err
		}
		src := f.sourceFor(req.DomainID)
		decl := f.Declaratives[f.mapKey(req.DomainID)]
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
			for _, row := range rowsFromValue(lookup.Value) {
				copied := map[string]any{}
				for k, v := range row {
					copied[k] = v
				}
				if strings.TrimSpace(fmt.Sprint(copied["table"])) == "" || fmt.Sprint(copied["table"]) == "<nil>" {
					copied["table"] = name
				}
				raw = append(raw, copied)
			}
			_ = d
			_ = decl
		}
	}
	// The row limit counts rows the question is about, so it comes last.
	raw, undated, err := applyFilters(raw, req.Filters, req.TimeRange, f.domainTimeFields(req.DomainID))
	if err != nil {
		return nil, snap, errs.Refuse(err.Error())
	}
	if undated > 0 {
		snap.Warning = strings.TrimSpace(snap.Warning + fmt.Sprintf(" %d records without a readable time were left out of the time range", undated))
	}
	if req.MaxRows > 0 && len(raw) > req.MaxRows {
		raw = raw[:req.MaxRows]
		snap.Truncated = true
		snap.Complete = false
		snap.Warning = strings.TrimSpace(snap.Warning+" ") + fmt.Sprintf("investigation truncated at max_rows=%d", req.MaxRows)
	}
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
	if catalog, err := source.InferCatalog(snap.Records, nil); err == nil {
		snap.Tables = catalog
	}
	return records, snap, nil
}

func (f *Factory) GetInvestigation(id string) (model.InvestigationRun, error) {
	return f.getInvestigation(id)
}

func (f *Factory) ListInvestigations(domainID string) ([]model.InvestigationRun, error) {
	rows, err := f.findDomain("investigation_run", domainID)
	if err != nil {
		return nil, err
	}
	out := make([]model.InvestigationRun, 0, len(rows))
	for _, raw := range rows {
		run, err := decode[model.InvestigationRun](raw)
		if err != nil {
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
		"confirmed_patterns": run.ConfirmedPatterns, "stop_reason": run.StopReason, "hypothesis_count": run.HypothesisCount,
		"cost_usd": run.CostUSD, "tokens_used": run.TokensUsed, "cost_per_confirmed_finding": run.CostPerFinding,
		"failed_partitions": run.FailedPartitions, "skipped_partitions": run.SkippedPartitions,
		"critic_wakes": run.CriticWakes, "objective_flags": run.ObjectiveFlags, "swarm": run.Swarm,
		"error": run.Error,
	}, nil
}

func (f *Factory) CancelInvestigation(id string) (model.InvestigationRun, error) {
	if run, err := f.getInvestigation(id); err != nil {
		return run, err
	}
	// Save first, so the run finds the request when its context ends.
	run, err := f.changeRun(id, func(run *model.InvestigationRun) bool {
		run.CancelRequested = true
		if !investigationEnded(*run) {
			run.Status, run.State = model.InvestigationCancelled, model.InvestigationCancelled
			run.FinishedAt = f.Clock.NowISO()
		}
		run.UpdatedAt = f.Clock.NowISO()
		return true
	})
	if err != nil {
		return run, err
	}
	f.investMu.Lock()
	if cancel := f.investCancel[id]; cancel != nil {
		cancel()
	}
	f.investMu.Unlock()
	return run, nil
}

// requestFromRun rebuilds the request a stored run was started with, without its records.
func requestFromRun(run model.InvestigationRun) InvestigationRequest {
	req := InvestigationRequest{
		DomainID: run.DomainID, Question: run.Question, Sources: run.Sources, Filters: run.Filters,
		TimeRange: run.TimeRange, Measures: run.Measures, GroupBy: run.GroupBy,
		Swarm: run.Swarm, Seed: run.Seed, PartitionBy: run.PartitionBy, PartitionKind: run.PartitionKind,
		MaxRounds: run.MaxRounds, HoldoutRecords: run.HoldoutRecords, Scripts: run.Scripts,
	}
	if run.Budget != nil {
		req.MaxCostUSD = asFloat(run.Budget["max_cost_usd"])
		req.MaxWallMS = int(asFloat(run.Budget["max_wall_ms"]))
		req.MaxRows = int(asFloat(run.Budget["max_rows"]))
		req.MaxTokens = int(asFloat(run.Budget["max_tokens"]))
		req.MaxPromptTokens = int(asFloat(run.Budget["max_prompt_tokens"]))
		req.MemoryScope = strings.TrimSpace(fmt.Sprint(run.Budget["memory_scope"]))
		if req.MemoryScope == "<nil>" {
			req.MemoryScope = ""
		}
		if v, ok := run.Budget["clean_memory"].(bool); ok {
			req.CleanMemory = v
		}
		if econ, err := decode[economics.Economics](asMap(run.Budget["economics"])); err == nil && run.Budget["economics"] != nil {
			req.Economics = &econ
		}
		if raw, ok := run.Budget["temperature"]; ok && raw != nil {
			temp := asFloat(raw)
			req.Temperature = &temp
		}
	}
	return req
}

// rehydrateInvestigations queues runs that a version without the queue left
// unfinished. Queued runs already have their place.
func (f *Factory) rehydrateInvestigations() error {
	rows, err := f.listKind("investigation_run")
	if err != nil {
		return err
	}
	for _, raw := range rows {
		run, err := decode[model.InvestigationRun](raw)
		if err != nil || investigationEnded(run) {
			continue
		}
		scoped := f
		if run.TenantID != "" {
			scoped = f.WithTenant(store.WithTenant(f.baseContext(), run.TenantID))
		}
		req := scoped.investigationRequest(run)
		if err := scoped.Store.Tx(func(tx *sql.Tx) error { return scoped.enqueueInvestigation(tx, run, req, "") }); err != nil {
			slog.Error("queue unfinished investigation failed", "investigation_id", run.ID, "err", err)
		}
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
	if cancelled, current := f.investigationCancelled(run.ID); cancelled {
		return current, err
	}
	run.Status, run.State = model.InvestigationFailed, model.InvestigationFailed
	run.Error = err.Error()
	run.UpdatedAt = f.Clock.NowISO()
	run.FinishedAt = run.UpdatedAt
	if saved, saveErr := f.saveRun(run); saveErr == nil {
		run = saved
	}
	return run, err
}

func runCancelled(run model.InvestigationRun) bool {
	return run.CancelRequested || run.Status == model.InvestigationCancelled
}

// changeRun changes the stored run while nobody else can. When change returns
// false, the run stays as it is. It returns the run that is stored.
func (f *Factory) changeRun(id string, change func(*model.InvestigationRun) bool) (model.InvestigationRun, error) {
	if f.SaveHook != nil {
		if err := f.SaveHook("investigation_run", id); err != nil {
			return model.InvestigationRun{}, err
		}
	}
	return f.changeStoredRun(id, change)
}

func (f *Factory) changeStoredRun(id string, change func(*model.InvestigationRun) bool) (out model.InvestigationRun, err error) {
	err = f.Store.Tx(func(tx *sql.Tx) error {
		out = model.InvestigationRun{}
		raw, err := f.Store.GetTxForUpdate(tx, "investigation_run", id)
		if err != nil {
			return err
		}
		if raw != nil {
			if out, err = decode[model.InvestigationRun](raw); err != nil {
				return err
			}
		}
		if !change(&out) {
			return nil
		}
		return f.Store.PutTx(tx, "investigation_run", id, redact.PersonalValue(out))
	})
	return out, err
}

// saveRun saves a run and returns what is stored. A run that was cancelled in the
// meantime stays cancelled: a worker that checks first and saves afterwards would
// undo a cancel that arrives in between, and the run would go on.
func (f *Factory) saveRun(run model.InvestigationRun) (model.InvestigationRun, error) {
	if f.SaveHook != nil {
		if err := f.SaveHook("investigation_run", run.ID); err != nil {
			return run, err
		}
	}
	return f.putRun(run)
}

func (f *Factory) putRun(run model.InvestigationRun) (model.InvestigationRun, error) {
	saved, err := f.changeStoredRun(run.ID, func(stored *model.InvestigationRun) bool {
		if runCancelled(*stored) && !runCancelled(run) {
			return false
		}
		*stored = run
		return true
	})
	if err != nil {
		return run, err
	}
	return saved, nil
}

// endRun saves a run that has ended.
func (f *Factory) endRun(run model.InvestigationRun) (model.InvestigationRun, error) {
	if saved, err := f.saveRun(run); err == nil {
		run = saved
	}
	return run, nil
}

func (f *Factory) investigationCancelled(id string) (bool, model.InvestigationRun) {
	run, err := f.getInvestigation(id)
	if err != nil {
		return false, run
	}
	return runCancelled(run), run
}

func splitHoldout(records []discovery.Record) (discoveryRecs, holdout []discovery.Record, discoveryIDs, holdoutIDs []string) {
	return splitHoldoutFor(records, nil)
}

func splitHoldoutFor(records []discovery.Record, timeFields []string) (discoveryRecs, holdout []discovery.Record, discoveryIDs, holdoutIDs []string) {
	split := discovery.SplitInvestigationHoldoutFor(records, timeFields)
	if len(split.Discovery) == 0 {
		return records, nil, idsOf(records), nil
	}
	return split.Discovery, split.Holdout, split.DiscoveryIDs, split.HoldoutIDs
}

func rankPatterns(question, measure string, compared discovery.Result, discoveryRecs, holdout []discovery.Record, snap model.DatasetSnapshot) []map[string]any {
	var out []map[string]any
	checked := discovery.RecordsToHoldout(append(append([]discovery.Record{}, discoveryRecs...), holdout...))
	for i, cand := range compared.Candidates {
		status := "candidate"
		reason := ""
		if snap.Truncated {
			status = "incomplete_truncated_data"
		} else if holdoutConsistent(cand, measure, holdout) {
			status = "holdout_consistent"
			hit := discovery.Pattern{Mechanism: cand.Mechanism, Slice: cand.Scope, Measure: measure, Effect: cand.EffectSize, Support: cand.Support, QueryKind: discoveryKindClaim}
			if verdict := discovery.VerifyFinding(hit, checked, discovery.DiscoveryQueryPlan{Measure: measure}); !verdict.Passed {
				status = "verification_failed"
				reason = strings.Join(verdict.Reasons, "; ")
			}
		} else if len(holdout) > 0 {
			status = "holdout_inconsistent"
		}
		item := map[string]any{
			"rank": i + 1, "slice": cand.Slice, "scope": cand.Scope, "mechanism": cand.Mechanism,
			"question": question, "support": cand.Support, "effect_size": cand.EffectSize, "p_value": cand.PValue,
			"supporting_ids": cand.SupportingIDs, "contradicting_ids": cand.ContradictingIDs,
			"missing": cand.Missing, "type_mismatch": cand.TypeMismatch, "validation_status": status,
			"measure_mean": cand.MeasureMean, "rest_mean": cand.RestMean, "impact": cand.Impact,
		}
		if reason != "" {
			item["reason"] = reason
		}
		out = append(out, item)
	}
	return out
}

func holdoutConsistent(cand discovery.Candidate, measure string, holdout []discovery.Record) bool {
	if len(holdout) == 0 || measure == "" || cand.MeasureMean == nil {
		return false
	}
	inSum, inN, outSum, outN := 0.0, 0, 0.0, 0
	for _, rec := range holdout {
		value, ok := discovery.Number(rec.Fields[measure])
		if !ok {
			continue
		}
		if discovery.ScopeApplies(cand.Scope, rec) {
			inSum += value
			inN++
		} else {
			outSum += value
			outN++
		}
	}
	if inN < 2 || outN < 1 {
		return false
	}
	effect := inSum/float64(inN) - outSum/float64(outN)
	if cand.EffectSize == 0 {
		return false
	}
	return (effect > 0) == (cand.EffectSize > 0) && abs(effect) > 0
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

// applyFilters keeps the rows that match every filter and lie inside the time
// range. undated counts rows left out because their time is unknown.
func applyFilters(rows []map[string]any, filters, timeRange map[string]any, timeFields []string) (kept []map[string]any, undated int, err error) {
	window, err := discovery.ParseTimeWindow(timeRange)
	if err != nil {
		return nil, 0, err
	}
	kept = rows
	if len(filters) > 0 {
		kept = nil
		for _, row := range rows {
			keep := true
			for k, want := range filters {
				if fmt.Sprint(row[k]) != fmt.Sprint(want) {
					keep = false
					break
				}
			}
			if keep {
				kept = append(kept, row)
			}
		}
	}
	return window.Apply(kept, timeFields)
}

func (f *Factory) domainTimeFields(domainID string) []string {
	d, err := f.getDomain(domainID)
	if err != nil {
		return nil
	}
	return d.PatternVocab.TimeFields
}

func investigationEconomics(req InvestigationRequest) economics.Economics {
	if req.Economics == nil {
		return economics.Economics{}
	}
	return *req.Economics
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

// DiscoveryRun is one investigation family for multiple-comparison control.
type DiscoveryRun struct {
	ID           string                `json:"id"`
	DomainID     string                `json:"domain_id"`
	Method       string                `json:"method"`
	Alpha        float64               `json:"alpha"`
	Hypotheses   []DiscoveryHypothesis `json:"hypotheses"`
	FamilySize   int                   `json:"family_size"`
	HoldoutSplit string                `json:"holdout_split_id,omitempty"`
	Closed       bool                  `json:"closed"`
	CreatedAt    string                `json:"created_at"`
	UpdatedAt    string                `json:"updated_at"`
}

// DiscoveryHypothesis is one tested, abandoned, or failed candidate.
type DiscoveryHypothesis struct {
	ID        string  `json:"id"`
	Statement string  `json:"statement"`
	RawP      float64 `json:"raw_p"`
	AdjustedP float64 `json:"adjusted_p"`
	Status    string  `json:"status"`
	Slice     string  `json:"slice,omitempty"`
	LessonID  string  `json:"lesson_id,omitempty"`
}

// PatternValidation is the confirmed or rejected result of holdout, harm,
// multiplicity, and matched-control checks.
type PatternValidation struct {
	ID              string                 `json:"id"`
	DomainID        string                 `json:"domain_id"`
	Statement       string                 `json:"statement"`
	Mechanism       string                 `json:"mechanism,omitempty"`
	Slice           string                 `json:"slice,omitempty"`
	Verdict         string                 `json:"verdict"`
	Reason          string                 `json:"reason,omitempty"`
	Holdout         map[string]any         `json:"holdout"`
	Match           learning.MatchResult   `json:"match"`
	Harm            learning.HarmDecision  `json:"harm"`
	RawP            float64                `json:"raw_p"`
	AdjustedP       float64                `json:"adjusted_p"`
	Correction      string                 `json:"correction"`
	HypothesisCount int                    `json:"hypothesis_count"`
	DiscoveryRunID  string                 `json:"discovery_run_id,omitempty"`
	CreatedAt       string                 `json:"created_at"`
	Replication     *model.ReplicationGate `json:"replication,omitempty"`
	// EventOver marks an event that ended before the holdout. Reason says how it
	// was confirmed.
	EventOver bool `json:"event_over,omitempty"`
	// Impact is what the pattern is worth, or why nobody can say.
	Impact *economics.Impact `json:"impact,omitempty"`
}

func (f *Factory) discoveryPolicy(d model.Domain) model.DiscoveryPolicy {
	policy := d.Discovery
	if policy.Correction == "" {
		policy.Correction = learning.DefaultCorrection
	}
	if policy.Alpha <= 0 {
		policy.Alpha = learning.DefaultAlpha
	}
	if policy.MinControls <= 0 {
		policy.MinControls = 3
	}
	if policy.MinHoldoutCases <= 0 {
		policy.MinHoldoutCases = 1
	}
	if policy.SliceKey == "" {
		policy.SliceKey = "slice"
	}
	return policy
}

func (f *Factory) harmPolicy(d model.Domain, kind model.LessonKind) learning.HarmPolicy {
	policy := learning.DefaultHarmPolicy(string(kind), d.Risk, d.HMax, d.HarmPolicy.Strict)
	if d.HarmPolicy.MaxHarmRate > 0 {
		policy.MaxHarmRate = d.HarmPolicy.MaxHarmRate
	}
	if d.HarmPolicy.MaxCaseHarm > 0 {
		policy.MaxCaseHarm = d.HarmPolicy.MaxCaseHarm
	}
	if d.HarmPolicy.Alpha > 0 {
		policy.Alpha = d.HarmPolicy.Alpha
	}
	return policy
}

// EnsureHoldoutSplit writes an immutable discovery/validation/test split.
func (f *Factory) EnsureHoldoutSplit(domainID string) (learning.HoldoutSplit, error) {
	d, err := f.getDomain(domainID)
	if err != nil {
		return learning.HoldoutSplit{}, err
	}
	records, err := f.holdoutRecords(domainID)
	if err != nil {
		return learning.HoldoutSplit{}, err
	}
	if raw, _ := f.Store.Get("holdout_split", domainID); raw != nil {
		split, decErr := decode[learning.HoldoutSplit](raw)
		if decErr == nil && split.ID != "" {
			fresh := learning.SplitHoldout(domainID, domainID, records, d.Discovery.Chronological)
			if split.SnapshotHash == fresh.SnapshotHash {
				return split, nil
			}
			merged := appendHoldoutAssignments(split, fresh)
			merged.CreatedAt = split.CreatedAt
			if err := f.save("holdout_split", domainID, merged); err != nil {
				return learning.HoldoutSplit{}, err
			}
			f.event("holdout_split", map[string]any{"domain_id": domainID, "split_id": merged.ID, "snapshot_hash": merged.SnapshotHash, "append_only": true})
			return merged, nil
		}
	}
	split := learning.SplitHoldout(domainID, domainID, records, d.Discovery.Chronological)
	split.CreatedAt = f.Clock.NowISO()
	if err := f.save("holdout_split", domainID, split); err != nil {
		return learning.HoldoutSplit{}, err
	}
	f.event("holdout_split", map[string]any{"domain_id": domainID, "split_id": split.ID, "snapshot_hash": split.SnapshotHash})
	return split, nil
}

func appendHoldoutAssignments(existing, fresh learning.HoldoutSplit) learning.HoldoutSplit {
	out := fresh
	out.Assignments = map[string]string{}
	out.Discovery, out.Validation, out.Test = nil, nil, nil
	for id, part := range existing.Assignments {
		if _, stillPresent := fresh.Assignments[id]; stillPresent {
			out.Assignments[id] = part
		}
	}
	for id, part := range fresh.Assignments {
		if _, kept := out.Assignments[id]; !kept {
			out.Assignments[id] = part
		}
	}
	for id, part := range out.Assignments {
		switch part {
		case learning.PartitionValidation:
			out.Validation = append(out.Validation, id)
		case learning.PartitionTest:
			out.Test = append(out.Test, id)
		default:
			out.Discovery = append(out.Discovery, id)
		}
	}
	sort.Strings(out.Discovery)
	sort.Strings(out.Validation)
	sort.Strings(out.Test)
	out.DiscoverySize = len(out.Discovery)
	out.ValidationSize = len(out.Validation)
	out.TestSize = len(out.Test)
	out.ID = existing.ID
	return out
}

// familiesNow is a copy, so a reader never sees a family change halfway.
func (f *Factory) familiesNow() map[string]string {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return maps.Clone(f.Families)
}

func (f *Factory) holdoutRecords(domainID string) ([]learning.HoldoutRecord, error) {
	rows, err := f.findDomain("case", domainID)
	if err != nil {
		return nil, err
	}
	families := f.familiesNow()
	tenant := f.Store.CurrentTenant()
	var out []learning.HoldoutRecord
	for _, raw := range rows {
		c, err := decode[model.Case](raw)
		if err != nil {
			continue
		}
		dup := ""
		if c.Metadata != nil {
			dup = strings.TrimSpace(fmt.Sprint(c.Metadata["duplicate_of"]))
			if dup == "<nil>" {
				dup = ""
			}
		}
		family := families[c.ID]
		if family == "" && c.Kind != "" && len(c.Members) > 0 {
			family = c.Kind + ":" + strings.Join(c.Members, ",")
		}
		out = append(out, learning.HoldoutRecord{
			ID: c.ID, Family: family, Duplicate: dup, CreatedAt: c.CreatedAt, TenantID: tenant,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// ListDiscoveryCases returns only the discovery partition so agents cannot read
// validation or final test records.
func (f *Factory) ListDiscoveryCases(domainID string) ([]model.Case, error) {
	split, err := f.EnsureHoldoutSplit(domainID)
	if err != nil {
		return nil, err
	}
	rows, err := f.findDomain("case", domainID)
	if err != nil {
		return nil, err
	}
	var out []model.Case
	for _, raw := range rows {
		c, err := decode[model.Case](raw)
		if err != nil {
			continue
		}
		if split.PartitionOf(c.ID) == learning.PartitionDiscovery || (split.PartitionOf(c.ID) == "" && len(split.Discovery) == 0) {
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// GetDiscoveryCase refuses validation and final-test records.
func (f *Factory) GetDiscoveryCase(domainID, caseID string) (model.Case, error) {
	c, err := f.getCase(caseID)
	if err != nil {
		return model.Case{}, err
	}
	if domainID != "" && c.DomainID != domainID {
		return model.Case{}, f.refuse("Discover", "case is not in this domain")
	}
	split, err := f.EnsureHoldoutSplit(c.DomainID)
	if err != nil {
		return model.Case{}, err
	}
	part := split.PartitionOf(c.ID)
	if part == learning.PartitionValidation || part == learning.PartitionTest {
		return model.Case{}, f.refuse("Discover", "discovery agents cannot read the validation or final test partition")
	}
	return c, nil
}

// StartDiscoveryRun opens a hypothesis family for one investigation.
func (f *Factory) StartDiscoveryRun(domainID string) (DiscoveryRun, error) {
	d, err := f.getDomain(domainID)
	if err != nil {
		return DiscoveryRun{}, err
	}
	split, err := f.EnsureHoldoutSplit(domainID)
	if err != nil {
		return DiscoveryRun{}, err
	}
	policy := f.discoveryPolicy(d)
	run := DiscoveryRun{
		ID: ids.New("drv"), DomainID: domainID, Method: policy.Correction, Alpha: policy.Alpha,
		Hypotheses: []DiscoveryHypothesis{}, HoldoutSplit: split.ID,
		CreatedAt: f.Clock.NowISO(), UpdatedAt: f.Clock.NowISO(),
	}
	if err := f.save("discovery_run", run.ID, run); err != nil {
		return DiscoveryRun{}, err
	}
	return run, nil
}

// RecordHypothesis adds a tested, abandoned, or failed candidate to the family.
func (f *Factory) RecordHypothesis(runID, statement, status string, rawP float64, slice, lessonID string) (DiscoveryRun, error) {
	run, err := f.getDiscoveryRun(runID)
	if err != nil {
		return DiscoveryRun{}, err
	}
	if run.Closed {
		return DiscoveryRun{}, f.refuse("Discover", "discovery run is closed")
	}
	if status == "" {
		status = "tested"
	}
	run.Hypotheses = append(run.Hypotheses, DiscoveryHypothesis{
		ID: ids.New("hyp"), Statement: statement, RawP: learning.ClampPValue(rawP),
		Status: status, Slice: slice, LessonID: lessonID,
	})
	f.recomputeFamily(&run)
	run.UpdatedAt = f.Clock.NowISO()
	if err := f.save("discovery_run", run.ID, run); err != nil {
		return DiscoveryRun{}, err
	}
	return run, nil
}

// CloseDiscoveryRun freezes the family and writes adjusted p-values.
func (f *Factory) CloseDiscoveryRun(runID string) (DiscoveryRun, error) {
	run, err := f.getDiscoveryRun(runID)
	if err != nil {
		return DiscoveryRun{}, err
	}
	f.recomputeFamily(&run)
	run.Closed = true
	run.UpdatedAt = f.Clock.NowISO()
	if err := f.save("discovery_run", run.ID, run); err != nil {
		return DiscoveryRun{}, err
	}
	return run, nil
}

func (f *Factory) getDiscoveryRun(id string) (DiscoveryRun, error) {
	raw, err := f.Store.Get("discovery_run", id)
	if err != nil {
		return DiscoveryRun{}, err
	}
	if raw == nil {
		return DiscoveryRun{}, f.refuse("Discover", "unknown discovery run")
	}
	return decode[DiscoveryRun](raw)
}

func (f *Factory) recomputeFamily(run *DiscoveryRun) {
	raw := make([]float64, len(run.Hypotheses))
	for i, hyp := range run.Hypotheses {
		raw[i] = hyp.RawP
	}
	adjusted := learning.AdjustPValues(raw, run.Method)
	for i := range run.Hypotheses {
		run.Hypotheses[i].AdjustedP = adjusted[i]
	}
	run.FamilySize = len(run.Hypotheses)
}

func (f *Factory) applyFamilyCorrection(result map[string]any, runID string, extra int) {
	raw := asFloat(result["p_value"])
	method := learning.DefaultCorrection
	alpha := learning.DefaultAlpha
	family := extra
	if family < 1 {
		family = 1
	}
	if runID != "" {
		if run, err := f.getDiscoveryRun(runID); err == nil {
			method = run.Method
			alpha = run.Alpha
			if run.FamilySize > family {
				family = run.FamilySize
			}
			if run.FamilySize == 0 {
				family = 1
			}
			// Include this assessment in the family even before it is recorded.
			found := false
			raws := make([]float64, 0, len(run.Hypotheses)+1)
			for _, hyp := range run.Hypotheses {
				raws = append(raws, hyp.RawP)
				if hyp.LessonID != "" && hyp.LessonID == fmt.Sprint(result["lesson_id"]) {
					found = true
				}
			}
			if !found {
				raws = append(raws, raw)
			}
			adjusted := learning.AdjustPValues(raws, method)
			family = len(raws)
			if !found {
				result["adjusted_p_value"] = adjusted[len(adjusted)-1]
			} else {
				for i, hyp := range run.Hypotheses {
					if hyp.LessonID == fmt.Sprint(result["lesson_id"]) {
						result["adjusted_p_value"] = adjusted[i]
					}
				}
			}
			result["correction_method"] = method
			result["hypothesis_count"] = family
			result["alpha"] = alpha
			return
		}
	}
	adjusted := raw
	if family > 1 {
		adjusted = learning.ClampPValue(raw * float64(family))
		method = "bonferroni"
	} else {
		method = "none"
	}
	result["adjusted_p_value"] = adjusted
	result["correction_method"] = method
	result["hypothesis_count"] = family
	result["alpha"] = alpha
}

// ValidatePattern scores a candidate on holdout data with multiplicity, harm,
// and matched-control checks.
func (f *Factory) ValidatePattern(domainID, statement, slice, runID string, discoveryIDs []string, baseline, candidate map[string][]float64) (PatternValidation, error) {
	d, err := f.getDomain(domainID)
	if err != nil {
		return PatternValidation{}, err
	}
	split, err := f.EnsureHoldoutSplit(domainID)
	if err != nil {
		return PatternValidation{}, err
	}
	consumed := f.holdoutConsumed(split.ID, statement)
	part, confirmIDs, ok := learning.NextHoldoutPartition(split, consumed)
	validation := PatternValidation{
		ID: ids.New("pat"), DomainID: domainID, Statement: statement, Slice: slice,
		DiscoveryRunID: runID, CreatedAt: f.Clock.NowISO(),
		Holdout: map[string]any{
			"split_id": split.ID, "snapshot_hash": split.SnapshotHash,
			"discovery_size": split.DiscoverySize, "validation_size": split.ValidationSize, "test_size": split.TestSize,
			"partition": part,
		},
	}
	if !ok || len(confirmIDs) < f.discoveryPolicy(d).MinHoldoutCases {
		validation.Verdict = "inconclusive"
		validation.Reason = "insufficient holdout data"
		_ = f.save("pattern", validation.ID, validation)
		return validation, nil
	}
	if leak := learning.DiscoveryLeak(append(append([]string{}, discoveryIDs...), split.Discovery...), confirmIDs, f.familiesNow(), f.duplicateIndex(domainID)); len(leak) > 0 {
		validation.Verdict = "failed"
		validation.Reason = "confirmation reused discovery records"
		_ = f.save("pattern", validation.ID, validation)
		return validation, nil
	}
	filteredBase, filteredCand := filterScores(baseline, confirmIDs), filterScores(candidate, confirmIDs)
	if len(filteredBase) == 0 || len(filteredCand) == 0 {
		// Scores of other cases, such as the ones the pattern was found on, prove
		// nothing. The confirmation cases are scored here instead.
		filteredBase, filteredCand = f.replayPatternScores(d, confirmIDs, statement)
	}
	pairs, err := learning.AssessPairs(filteredBase, filteredCand, learning.AssessRepeats)
	if err != nil {
		return PatternValidation{}, err
	}
	rawP := asFloat(pairs["p_value"])
	validation.RawP = rawP
	family := 1
	method := f.discoveryPolicy(d).Correction
	if runID != "" {
		run, runErr := f.getDiscoveryRun(runID)
		if runErr == nil && !run.Closed {
			run, runErr = f.RecordHypothesis(runID, statement, "tested", rawP, slice, "")
		}
		if runErr == nil {
			if run.Closed {
				raws := make([]float64, 0, len(run.Hypotheses)+1)
				for _, hyp := range run.Hypotheses {
					raws = append(raws, hyp.RawP)
				}
				raws = append(raws, rawP)
				adjusted := learning.AdjustPValues(raws, run.Method)
				validation.AdjustedP = adjusted[len(adjusted)-1]
				family = len(raws)
			} else {
				family = run.FamilySize
				for _, hyp := range run.Hypotheses {
					if hyp.Statement == statement {
						validation.AdjustedP = hyp.AdjustedP
					}
				}
			}
			method = run.Method
		}
	}
	if validation.AdjustedP == 0 && family == 1 {
		validation.AdjustedP = rawP
	}
	if family > 1 && validation.AdjustedP == 0 {
		validation.AdjustedP = learning.ClampPValue(rawP * float64(family))
	}
	validation.Correction = method
	validation.HypothesisCount = family
	harmCases := harmCasesFrom(pairs)
	harm := learning.EvaluateHarm(int(asFloat(pairs["fixed"])), int(asFloat(pairs["broken"])), len(filteredBase), validation.AdjustedP, asFloat(pairs["harm"]), 0, harmCases, f.harmPolicy(d, model.LessonJudgment))
	validation.Harm = harm
	match := f.matchPattern(d, slice, confirmIDs, split)
	validation.Match = match
	switch {
	case !learning.ValidPValue(rawP) || !learning.ValidPValue(validation.AdjustedP):
		validation.Verdict = "failed"
		validation.Reason = "invalid p-value"
	case len(filteredBase) == 0:
		validation.Verdict = "inconclusive"
		validation.Reason = "no confirmation case has a score"
	case match.Verdict != "supports":
		validation.Verdict = "inconclusive"
		validation.Reason = first(match.Limitation, "matched controls did not confirm a slice-specific effect")
	case !harm.Pass:
		validation.Verdict = harm.Verdict
		validation.Reason = harm.Reason
	case validation.AdjustedP > f.discoveryPolicy(d).Alpha:
		validation.Verdict = "inconclusive"
		validation.Reason = "adjusted significance does not survive multiple-comparison control"
	default:
		validation.Verdict = "supports"
		validation.Reason = "holdout, matched controls, harm tolerance, and adjusted significance all passed"
	}
	validation.Holdout["confirm_ids"] = confirmIDs
	validation.Holdout["baseline_scores"] = filteredBase
	validation.Holdout["candidate_scores"] = filteredCand
	if validation.Verdict == "supports" {
		if err := f.save("pattern", validation.ID, validation); err != nil {
			return PatternValidation{}, err
		}
		gate, gateErr := f.RunReplicationGate(domainID, "pattern", validation.ID, 1, true)
		if gateErr != nil {
			return PatternValidation{}, gateErr
		}
		validation.Replication = &gate
		if !gate.Passed {
			validation.Verdict = "failed"
			validation.Reason = replicationRefuseReason(gate)
		}
	}
	if err := f.save("pattern", validation.ID, validation); err != nil {
		return PatternValidation{}, err
	}
	return validation, nil
}

func (f *Factory) replayPatternScores(d model.Domain, ids []string, statement string) (map[string][]float64, map[string][]float64) {
	base := map[string][]float64{}
	cand := map[string][]float64{}
	lesson := model.Lesson{ID: "pattern", DomainID: d.ID, Statement: statement, Scope: map[string]any{"kind": "all"}, Effect: map[string]any{}}
	cfg, err := f.getConfig(d.CurrentConfigurationID)
	if err != nil {
		return base, cand
	}
	for _, id := range ids {
		c, err := f.getCase(id)
		if err != nil {
			continue
		}
		truth, ok := f.groundTruth(c, AssessOptions{HeldOut: true})
		if !ok {
			continue
		}
		for i := 0; i < learning.AssessRepeats; i++ {
			before, err1 := f.replayAnswer(f.gradedContext(), c, d, cfg, nil)
			after, err2 := f.replayAnswer(f.gradedContext(), c, d, cfg, &lesson)
			if err1 != nil || err2 != nil {
				continue
			}
			base[id] = append(base[id], scoreReplay(before, truth))
			cand[id] = append(cand[id], scoreReplay(after, truth))
		}
	}
	return base, cand
}

func scoreReplay(answer, truth any) float64 {
	if learning.AnswersEqual(answer, truth) {
		return 1
	}
	return 0
}

func (f *Factory) matchPattern(d model.Domain, slice string, confirmIDs []string, split learning.HoldoutSplit) learning.MatchResult {
	policy := f.discoveryPolicy(d)
	allowed := map[string]bool{}
	for _, id := range confirmIDs {
		allowed[id] = true
	}
	records := f.matchRecords(d, policy)
	var exposed, pool []learning.MatchRecord
	for _, rec := range records {
		if rec.Slice == slice {
			exposed = append(exposed, rec)
		}
		pool = append(pool, rec)
	}
	if slice == "" {
		return learning.MatchResult{Verdict: "inconclusive", Limitation: "candidate slice is missing", Dimensions: policy.MatchDimensions}
	}
	return learning.MatchControls(slice, f.Store.CurrentTenant(), exposed, pool, policy.MatchDimensions, policy.MinControls, allowed)
}

func (f *Factory) matchRecords(d model.Domain, policy model.DiscoveryPolicy) []learning.MatchRecord {
	rows, _ := f.findDomain("case", d.ID)
	tenant := f.Store.CurrentTenant()
	var out []learning.MatchRecord
	for _, raw := range rows {
		c, err := decode[model.Case](raw)
		if err != nil {
			continue
		}
		rec, _ := f.matchRecord(c, policy, AssessOptions{HeldOut: true, IncludeProposed: true})
		rec.TenantID = tenant
		out = append(out, rec)
	}
	return out
}

// matchRecord reads one case's measured outcome. It is false when the case has
// neither a settled answer nor a before and after value.
func (f *Factory) matchRecord(c model.Case, policy model.DiscoveryPolicy, opts AssessOptions) (learning.MatchRecord, bool) {
	truth, ok := f.groundTruth(c, opts)
	before, after := 0.0, 0.0
	if c.Metadata != nil {
		before = asFloat(c.Metadata["before"])
		after = asFloat(c.Metadata["after"])
	}
	measured := before != 0 || after != 0
	outcome := after - before
	if !measured && ok {
		if learning.AnswersEqual(truth, "complete") || learning.AnswersEqual(truth, true) {
			outcome = 1
		}
	}
	return learning.MatchRecord{
		ID: c.ID, Slice: learning.SliceFromRecord(c.Input, c.Metadata, policy.SliceKey),
		Dimensions: learning.DimensionsFromRecord(c.Input, c.Metadata, policy.MatchDimensions),
		Before:     before, After: after, Outcome: outcome,
	}, ok || measured
}

func (f *Factory) duplicateIndex(domainID string) map[string]string {
	out := map[string]string{}
	rows, _ := f.findDomain("case", domainID)
	for _, raw := range rows {
		c, err := decode[model.Case](raw)
		if err != nil || c.Metadata == nil {
			continue
		}
		dup := strings.TrimSpace(fmt.Sprint(c.Metadata["duplicate_of"]))
		if dup != "" && dup != "<nil>" {
			out[c.ID] = dup
		}
	}
	return out
}

func (f *Factory) holdoutConsumed(splitID, hypothesis string) bool {
	raw, _ := f.Store.Get("holdout_use", splitID+":"+hypothesis)
	if raw == nil {
		return false
	}
	use, err := decode[learning.HoldoutUse](raw)
	return err == nil && use.Consumed
}

// ConsumeHoldout marks validation as used after a hypothesis revision.
func (f *Factory) ConsumeHoldout(splitID, hypothesis, reason string) error {
	use := learning.HoldoutUse{SplitID: splitID, Hypothesis: hypothesis, Partition: learning.PartitionValidation, Consumed: true, Reason: reason}
	return f.save("holdout_use", splitID+":"+hypothesis, use)
}

// ReassessLessons recomputes stored assessments with the stable significance test.
func (f *Factory) ReassessLessons(domainID string) ([]map[string]any, error) {
	rows, err := f.findDomain("lesson", domainID)
	if err != nil {
		return nil, err
	}
	var out []map[string]any
	for _, raw := range rows {
		lesson, err := decode[model.Lesson](raw)
		if err != nil {
			continue
		}
		prev := map[string]any{}
		if lesson.Evidence != nil {
			prev["p_value"] = lesson.Evidence["p_value"]
			prev["verdict"] = lesson.Evidence["verdict"]
		}
		item := map[string]any{"lesson_id": lesson.ID, "state": lesson.State, "previous": prev}
		if lesson.State == model.LessonUnderAssessment {
			result, assessErr := f.AssessLessonWithOptions(lesson.ID, nil, nil, nil, nil, AssessOptions{HeldOut: true})
			item["reassessed"] = result
			if assessErr != nil {
				item["error"] = assessErr.Error()
			}
		} else if lesson.Evidence != nil {
			p := asFloat(lesson.Evidence["p_value"])
			item["previous_p_valid"] = learning.ValidPValue(p)
			if !learning.ValidPValue(p) {
				item["action"] = "reassess before trusting the stored verdict"
			}
		}
		out = append(out, item)
	}
	return out, nil
}

func (f *Factory) GetPattern(id string) (PatternValidation, error) {
	raw, err := f.Store.Get("pattern", id)
	if err != nil {
		return PatternValidation{}, err
	}
	if raw == nil {
		return PatternValidation{}, f.refuse("Discover", "unknown pattern")
	}
	return decode[PatternValidation](raw)
}

func (f *Factory) GetDiscoveryRun(id string) (DiscoveryRun, error) {
	return f.getDiscoveryRun(id)
}

func filterScores(scores map[string][]float64, ids []string) map[string][]float64 {
	if len(scores) == 0 {
		return map[string][]float64{}
	}
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	out := map[string][]float64{}
	for id, runs := range scores {
		if want[id] {
			out[id] = runs
		}
	}
	return out
}

func harmCasesFrom(result map[string]any) []learning.HarmCase {
	var out []learning.HarmCase
	for _, id := range stringSlice(result["worse_cases"]) {
		out = append(out, learning.HarmCase{CaseID: id, Magnitude: 1})
	}
	return out
}

func lessonNeedsHoldout(lesson model.Lesson) bool {
	return len(lesson.DiscoveryCaseIDs) > 1 || lesson.DiscoveryRunID != "" || lesson.HoldoutSplitID != ""
}

func (f *Factory) applyHoldout(lesson model.Lesson, kept []string, opts AssessOptions) ([]string, map[string]any, error) {
	split, err := f.EnsureHoldoutSplit(lesson.DomainID)
	if err != nil {
		return nil, nil, err
	}
	if opts.ReviseHypothesis {
		_ = f.ConsumeHoldout(split.ID, lesson.ID, "hypothesis revised after validation feedback")
	}
	consumed := f.holdoutConsumed(split.ID, lesson.ID)
	part, confirmIDs, ok := learning.NextHoldoutPartition(split, consumed)
	audit := map[string]any{
		"split_id": split.ID, "snapshot_hash": split.SnapshotHash, "partition": part,
		"discovery_size": split.DiscoverySize, "validation_size": split.ValidationSize, "test_size": split.TestSize,
		"consumed_validation": consumed,
	}
	if !ok {
		return nil, audit, nil
	}
	discovery := append([]string{}, lesson.DiscoveryCaseIDs...)
	discovery = append(discovery, split.Discovery...)
	families := f.familiesNow()
	if leak := learning.DiscoveryLeak(discovery, opts.HeldOutCaseIDs, families, f.duplicateIndex(lesson.DomainID)); len(leak) > 0 {
		return nil, audit, f.refuse("Assess", "held-out cases cannot include discovery records or their duplicates")
	}
	allowed := map[string]bool{}
	for _, id := range confirmIDs {
		allowed[id] = true
	}
	filtered := learning.ExcludeDiscovery(kept, discovery, families, f.duplicateIndex(lesson.DomainID))
	var out []string
	for _, id := range filtered {
		if allowed[id] {
			out = append(out, id)
		}
	}
	audit["confirmation_cases"] = len(out)
	return out, audit, nil
}

func (f *Factory) attachMatchedControls(d model.Domain, lesson model.Lesson, result map[string]any) {
	policy := f.discoveryPolicy(d)
	if len(policy.MatchDimensions) == 0 && lesson.DiscoveryRunID == "" {
		return
	}
	slice := learning.SliceFromRecord(nil, map[string]any{"slice": lesson.Scope["equals"]}, policy.SliceKey)
	if slice == "" {
		if lesson.Scope != nil {
			slice = strings.TrimSpace(fmt.Sprint(lesson.Scope["equals"]))
			if slice == "<nil>" {
				slice = ""
			}
		}
	}
	confirm := stringSlice(result["held_out_case_ids"])
	if holdout := asMap(result["holdout"]); holdout != nil && fmt.Sprint(holdout["partition"]) != "" {
		if split, err := f.EnsureHoldoutSplit(d.ID); err == nil {
			_, ids, _ := learning.NextHoldoutPartition(split, f.holdoutConsumed(split.ID, lesson.ID))
			confirm = ids
			match := f.matchPattern(d, slice, confirm, split)
			result["matched_controls"] = match
			if match.Verdict != "supports" && lessonNeedsHoldout(lesson) {
				result["verdict"] = "inconclusive"
				result["reason"] = first(match.Limitation, "matched controls did not confirm a slice-specific effect")
			}
		}
	}
}
