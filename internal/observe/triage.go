package observe

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math/rand"
	"strings"

	"github.com/idristarwala/agent-factory/internal/codemode"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/providers"
	_ "modernc.org/sqlite"
)

// TriageRequest runs a declared cascade over a set of items.
type TriageRequest struct {
	DomainID  string           `json:"domain_id"`
	Items     []map[string]any `json:"items"`
	BudgetUSD float64          `json:"budget_usd,omitempty"`
	AuditRate *float64         `json:"audit_rate,omitempty"`
	AuditSeed *int64           `json:"audit_seed,omitempty"`
}

func normalizeTriageCascade(in *model.TriageCascade) (*model.TriageCascade, error) {
	if in == nil {
		return nil, nil
	}
	out := *in
	if out.AuditRate < 0 || out.AuditRate > 1 {
		return nil, fmt.Errorf("triage_cascade.audit_rate must be between 0 and 1")
	}
	if out.AuditRate == 0 {
		out.AuditRate = 0.1
	}
	if len(out.Stages) == 0 {
		out.Stages = []model.TriageStage{
			{ID: "deterministic", Kind: model.TriageStageDeterministic},
			{ID: "cheap", Kind: model.TriageStageCheapModel, DiscardLabels: []string{"junk", "discard", "skip"}},
			{ID: "strong", Kind: model.TriageStageStrongModel},
		}
	}
	seen := map[string]bool{}
	for i := range out.Stages {
		stage := &out.Stages[i]
		stage.Kind = strings.TrimSpace(stage.Kind)
		if stage.ID == "" {
			stage.ID = stage.Kind
		}
		if seen[stage.ID] {
			return nil, fmt.Errorf("duplicate triage stage id %q", stage.ID)
		}
		seen[stage.ID] = true
		switch stage.Kind {
		case model.TriageStageDeterministic, model.TriageStageCheapModel, model.TriageStageStrongModel:
		default:
			return nil, fmt.Errorf("unknown triage stage kind %q", stage.Kind)
		}
		if stage.Kind == model.TriageStageCheapModel && len(stage.DiscardLabels) == 0 {
			stage.DiscardLabels = []string{"junk", "discard", "skip"}
		}
	}
	if out.CheapCostUSD == 0 {
		out.CheapCostUSD = 0.001
	}
	if out.StrongCostUSD == 0 {
		out.StrongCostUSD = 0.01
	}
	return &out, nil
}

// RunTriage executes the domain cascade: deterministic filters, cheap model, then strong model.
func (s *Service) RunTriage(req TriageRequest) (model.TriageRun, error) {
	if strings.TrimSpace(req.DomainID) == "" {
		return model.TriageRun{}, s.Host.Refuse("Triage", "domain_id is required")
	}
	d, err := s.Host.GetDomain(req.DomainID)
	if err != nil {
		return model.TriageRun{}, err
	}
	if d.TriageCascade == nil {
		return model.TriageRun{}, s.Host.Refuse("Triage", "domain does not declare a triage_cascade")
	}
	cascade, err := normalizeTriageCascade(d.TriageCascade)
	if err != nil {
		return model.TriageRun{}, s.Host.Refuse("Triage", err.Error())
	}
	rate := cascade.AuditRate
	if req.AuditRate != nil {
		rate = *req.AuditRate
	}
	seed := cascade.AuditSeed
	if req.AuditSeed != nil {
		seed = *req.AuditSeed
	}
	budget := cascade.BudgetUSD
	if req.BudgetUSD > 0 {
		budget = req.BudgetUSD
	}
	now := s.Host.Clock().NowISO()
	run := model.TriageRun{
		ID: ids.New("tri"), TenantID: s.Host.Store().CurrentTenant(), DomainID: d.ID,
		Status: model.TriageStatusCompleted, AuditSeed: seed, AuditRate: rate, BudgetUSD: budget,
		ItemsIn: len(req.Items), CreatedAt: now,
		StrongOnlyCostUSD: float64(len(req.Items)) * cascade.StrongCostUSD,
	}
	guard := NewBudgetGuard(budget)
	remaining := cloneItems(req.Items)
	var passed []map[string]any
	for stageIndex, stage := range cascade.Stages {
		report := model.TriageStageReport{StageID: stage.ID, Kind: stage.Kind, In: len(remaining)}
		var next []map[string]any
		var discarded []model.TriageItemDecision
		for _, item := range remaining {
			itemID := triageItemID(item)
			decision := model.TriageItemDecision{ItemID: itemID, StageID: stage.ID, StageKind: stage.Kind, Item: item}
			switch stage.Kind {
			case model.TriageStageDeterministic:
				action, reason, detErr := s.runDeterministicStage(stage, item)
				if detErr != nil {
					return run, s.Host.Refuse("Triage", detErr.Error())
				}
				decision.Action = action
				decision.Reason = reason
			default:
				cost := stageCost(cascade, stage)
				if !guard.Reserve(cost) {
					decision.Action = model.TriageActionBudget
					decision.Reason = "hard_budget_cap"
					run.Decisions = append(run.Decisions, decision)
					s.Host.Event("triage_stage_decision", map[string]any{
						"run_id": run.ID, "domain_id": d.ID, "item_id": itemID, "stage_id": stage.ID,
						"stage_kind": stage.Kind, "action": decision.Action, "reason": decision.Reason,
					})
					run.Status = model.TriageStatusBudgetStopped
					run.StopReason = "hard_budget_cap"
					next = append(next, item)
					continue
				}
				label, tokens, labelErr := s.labelTriageItem(d, cascade, stage, item)
				guard.Commit(cost, cost)
				report.Tokens += tokens
				report.CostUSD += cost
				if labelErr != nil {
					decision.Action = model.TriageActionUnsettled
					decision.Reason = labelErr.Error()
				} else {
					decision.Label = label
					decision.Action, decision.Reason = classifyModelLabel(stage, label)
				}
			}
			run.Decisions = append(run.Decisions, decision)
			s.Host.Event("triage_stage_decision", map[string]any{
				"run_id": run.ID, "domain_id": d.ID, "item_id": itemID, "stage_id": stage.ID,
				"stage_kind": stage.Kind, "action": decision.Action, "label": decision.Label, "reason": decision.Reason,
			})
			switch decision.Action {
			case model.TriageActionDiscard:
				report.Discarded++
				discarded = append(discarded, decision)
			case model.TriageActionSettle, model.TriageActionPass:
				if stage.Kind == model.TriageStageStrongModel || decision.Action == model.TriageActionSettle {
					report.Passed++
					passed = append(passed, item)
				} else {
					report.Passed++
					next = append(next, item)
				}
			default:
				report.Unsettled++
				if stage.Kind == model.TriageStageStrongModel {
					report.Passed++
					passed = append(passed, item)
				} else {
					next = append(next, item)
				}
			}
		}
		sample := sampleDiscarded(discarded, rate, seed+int64(stageIndex), run.ID, now)
		report.AuditCount = len(sample)
		run.AuditSample = append(run.AuditSample, sample...)
		run.Stages = append(run.Stages, report)
		run.ItemsDiscarded += report.Discarded
		run.TotalCostUSD += report.CostUSD
		if run.Status == model.TriageStatusBudgetStopped {
			remaining = next
			break
		}
		remaining = next
		if stage.Kind == model.TriageStageStrongModel {
			remaining = nil
		}
	}
	if run.Status != model.TriageStatusBudgetStopped {
		passed = append(passed, remaining...)
	}
	run.PassedItems = passed
	run.ItemsPassed = len(passed)
	run.SavingsUSD = run.StrongOnlyCostUSD - run.TotalCostUSD
	run.FinishedAt = s.Host.Clock().NowISO()
	if err := s.Host.Store().PutTriageRun(run); err != nil {
		return run, err
	}
	s.Host.Event("triage_run", map[string]any{
		"run_id": run.ID, "domain_id": d.ID, "status": run.Status, "items_in": run.ItemsIn,
		"items_passed": run.ItemsPassed, "items_discarded": run.ItemsDiscarded,
		"total_cost_usd": run.TotalCostUSD, "strong_only_cost_usd": run.StrongOnlyCostUSD,
		"budget_spent": guard.Spent(),
	})
	return run, nil
}

// GetTriageRun loads one persisted cascade report.
func (s *Service) GetTriageRun(id string) (model.TriageRun, error) {
	got, err := s.Host.Store().GetTriageRun(id)
	if err != nil {
		return model.TriageRun{}, err
	}
	if got == nil {
		return model.TriageRun{}, s.Host.Refuse("Triage", "unknown triage run "+id)
	}
	return *got, nil
}

// ListTriageRuns lists persisted cascade reports.
func (s *Service) ListTriageRuns(domainID string) ([]model.TriageRun, error) {
	return s.Host.Store().ListTriageRuns(domainID)
}

func (s *Service) runDeterministicStage(stage model.TriageStage, item map[string]any) (string, string, error) {
	for _, rule := range stage.Rules {
		if matchTriageRule(rule, item) {
			action := strings.TrimSpace(rule.Action)
			if action == "" {
				action = model.TriageActionDiscard
			}
			return action, "rule:" + rule.Field, nil
		}
	}
	if strings.TrimSpace(stage.SQL) != "" {
		keep, err := sqlKeepsItem(stage.SQL, item)
		if err != nil {
			return "", "", err
		}
		if !keep {
			return model.TriageActionDiscard, "sql", nil
		}
	}
	if strings.TrimSpace(stage.Starlark) != "" {
		keep, err := starlarkKeepsItem(stage.Starlark, item)
		if err != nil {
			return "", "", err
		}
		if !keep {
			return model.TriageActionDiscard, "starlark", nil
		}
	}
	return model.TriageActionPass, "deterministic_pass", nil
}

func matchTriageRule(rule model.TriageRule, item map[string]any) bool {
	field := strings.TrimSpace(rule.Field)
	if field == "" {
		return false
	}
	value, ok := item[field]
	if rule.Exists != nil {
		return ok == *rule.Exists
	}
	if !ok {
		return false
	}
	text := strings.TrimSpace(fmt.Sprint(value))
	if rule.Equals != "" && text == rule.Equals {
		return true
	}
	for _, candidate := range rule.In {
		if text == candidate {
			return true
		}
	}
	return false
}

func sqlKeepsItem(query string, item map[string]any) (bool, error) {
	keep, err := sqlKeepsItemColumns(query, item)
	if err == nil {
		return keep, nil
	}
	db, openErr := sql.Open("sqlite", "file:"+ids.New("triagesql")+"?mode=memory")
	if openErr != nil {
		return false, openErr
	}
	defer db.Close()
	if _, execErr := db.Exec(`CREATE TABLE items (id TEXT, body TEXT)`); execErr != nil {
		return false, execErr
	}
	raw, _ := json.Marshal(item)
	id := triageItemID(item)
	if _, execErr := db.Exec(`INSERT INTO items(id, body) VALUES (?, ?)`, id, string(raw)); execErr != nil {
		return false, execErr
	}
	rows, queryErr := db.Query(query)
	if queryErr != nil {
		return false, err
	}
	defer rows.Close()
	return rows.Next(), rows.Err()
}

func sqlKeepsItemColumns(query string, item map[string]any) (bool, error) {
	db, err := sql.Open("sqlite", "file:"+ids.New("triagecols")+"?mode=memory")
	if err != nil {
		return false, err
	}
	defer db.Close()
	cols := []string{"id TEXT"}
	args := []any{triageItemID(item)}
	placeholders := []string{"?"}
	names := []string{"id"}
	for key, value := range item {
		if !safeSQLIdent(key) || key == "id" {
			continue
		}
		cols = append(cols, key+" TEXT")
		names = append(names, key)
		placeholders = append(placeholders, "?")
		args = append(args, fmt.Sprint(value))
	}
	if _, err := db.Exec(`CREATE TABLE items (` + strings.Join(cols, ",") + `)`); err != nil {
		return false, err
	}
	if _, err := db.Exec(`INSERT INTO items(`+strings.Join(names, ",")+`) VALUES (`+strings.Join(placeholders, ",")+`)`, args...); err != nil {
		return false, err
	}
	rows, err := db.Query(query)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	return rows.Next(), rows.Err()
}

func safeSQLIdent(name string) bool {
	if name == "" {
		return false
	}
	for i, r := range name {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '_' || (i > 0 && r >= '0' && r <= '9') {
			continue
		}
		return false
	}
	return true
}

func starlarkKeepsItem(script string, item map[string]any) (bool, error) {
	result, err := codemode.EvalPure(context.Background(), script, map[string]any{"item": item}, codemode.Limits{})
	if err != nil {
		return false, err
	}
	switch v := result.Value.(type) {
	case bool:
		return v, nil
	case map[string]any:
		if discard, ok := v["discard"].(bool); ok && discard {
			return false, nil
		}
		if keep, ok := v["keep"].(bool); ok {
			return keep, nil
		}
		if action, ok := v["action"].(string); ok {
			return action != model.TriageActionDiscard, nil
		}
	}
	return true, nil
}

func (s *Service) labelTriageItem(d model.Domain, cascade *model.TriageCascade, stage model.TriageStage, item map[string]any) (string, int, error) {
	if label := fixtureTriageLabel(stage, item); label != "" {
		return label, 8, nil
	}
	provider := s.Host.Provider()
	if provider == nil {
		provider = providers.NewOffline()
	}
	if provider.Name() == "offline" {
		if junk, ok := item["junk"].(bool); ok && junk {
			return "junk", 8, nil
		}
		if label, ok := item["label"].(string); ok && label != "" {
			return label, 8, nil
		}
		return "keep", 8, nil
	}
	modelName := stage.Model
	if modelName == "" && stage.Kind == model.TriageStageCheapModel {
		modelName = cascade.CheapModel
	}
	if modelName == "" && stage.Kind == model.TriageStageStrongModel {
		modelName = cascade.StrongModel
	}
	req := providers.Request{
		Purpose:      "triage",
		Instructions: "Label the item as keep, junk, or unsettled. Reply with the label only.",
		Snapshot:     map[string]any{"item": item, "stage": stage.Kind, "model": modelName, "domain_id": d.ID},
		MaxTokens:    32,
	}
	resp, err := provider.Complete(obs.WithDomain(s.caseContext(""), d.ID), req)
	if err != nil {
		return "", 0, err
	}
	label := strings.TrimSpace(resp.Text)
	if label == "" {
		label = "unsettled"
	}
	tokens := resp.Usage.TotalTokens
	if tokens == 0 {
		tokens = resp.Usage.PromptTokens + resp.Usage.CompletionTokens
	}
	return label, tokens, nil
}

func fixtureTriageLabel(stage model.TriageStage, item map[string]any) string {
	keys := []string{stage.Kind + "_label", stage.ID + "_label"}
	if stage.Kind == model.TriageStageCheapModel {
		keys = append(keys, "cheap_label")
	}
	if stage.Kind == model.TriageStageStrongModel {
		keys = append(keys, "strong_label")
	}
	for _, key := range keys {
		if v, ok := item[key]; ok {
			text := strings.TrimSpace(fmt.Sprint(v))
			if text != "" && text != "<nil>" {
				return text
			}
		}
	}
	if labels, ok := item["triage_labels"].(map[string]any); ok {
		if v, ok := labels[stage.Kind]; ok {
			return strings.TrimSpace(fmt.Sprint(v))
		}
		if v, ok := labels[stage.ID]; ok {
			return strings.TrimSpace(fmt.Sprint(v))
		}
	}
	return ""
}

func classifyModelLabel(stage model.TriageStage, label string) (string, string) {
	norm := strings.ToLower(strings.TrimSpace(label))
	for _, discard := range stage.DiscardLabels {
		if norm == strings.ToLower(discard) {
			return model.TriageActionDiscard, "label:" + label
		}
	}
	if stage.Kind == model.TriageStageCheapModel {
		if norm == "" || norm == "unsettled" || norm == "unknown" {
			return model.TriageActionUnsettled, "label:" + label
		}
		for _, settle := range stage.SettleLabels {
			if norm == strings.ToLower(settle) {
				return model.TriageActionSettle, "label:" + label
			}
		}
		if len(stage.SettleLabels) == 0 && (norm == "keep" || norm == "pass") {
			return model.TriageActionSettle, "label:" + label
		}
		return model.TriageActionUnsettled, "label:" + label
	}
	if norm == "junk" || norm == "discard" {
		return model.TriageActionDiscard, "label:" + label
	}
	return model.TriageActionSettle, "label:" + label
}

func stageCost(cascade *model.TriageCascade, stage model.TriageStage) float64 {
	if stage.CostUSDPerItem > 0 {
		return stage.CostUSDPerItem
	}
	if stage.Kind == model.TriageStageCheapModel {
		return cascade.CheapCostUSD
	}
	if stage.Kind == model.TriageStageStrongModel {
		return cascade.StrongCostUSD
	}
	return 0
}

func sampleDiscarded(discarded []model.TriageItemDecision, rate float64, seed int64, runID, now string) []model.TriageAuditSample {
	if rate <= 0 || len(discarded) == 0 {
		return nil
	}
	rng := rand.New(rand.NewSource(seed))
	var out []model.TriageAuditSample
	for _, decision := range discarded {
		if rng.Float64() <= rate || rate >= 1 {
			out = append(out, model.TriageAuditSample{
				RunID: runID, StageID: decision.StageID, ItemID: decision.ItemID,
				Item: decision.Item, Reason: decision.Reason, Seed: seed, CreatedAt: now,
			})
		}
	}
	return out
}

func triageItemID(item map[string]any) string {
	if item == nil {
		return ids.New("item")
	}
	if id, ok := item["id"]; ok {
		text := strings.TrimSpace(fmt.Sprint(id))
		if text != "" && text != "<nil>" {
			return text
		}
	}
	return ids.New("item")
}

func cloneItems(items []map[string]any) []map[string]any {
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		copied := map[string]any{}
		for k, v := range item {
			copied[k] = v
		}
		out = append(out, copied)
	}
	return out
}
