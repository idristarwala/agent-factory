package model

// Triage cascade stage kinds. Code runs first, then a cheap model, then a strong model.
const (
	TriageStageDeterministic = "deterministic"
	TriageStageCheapModel    = "cheap_model"
	TriageStageStrongModel   = "strong_model"

	TriageActionPass      = "pass"
	TriageActionDiscard   = "discard"
	TriageActionUnsettled = "unsettled"
	TriageActionSettle    = "settle"
	TriageActionBudget    = "budget_stop"

	TriageStatusCompleted     = "completed"
	TriageStatusBudgetStopped = "budget_stopped"
	TriageStatusFailed        = "failed"
)

// TriageRule is one deterministic field predicate.
type TriageRule struct {
	Field  string   `json:"field,omitempty" yaml:"field"`
	Equals string   `json:"equals,omitempty" yaml:"equals"`
	In     []string `json:"in,omitempty" yaml:"in"`
	Exists *bool    `json:"exists,omitempty" yaml:"exists"`
	Action string   `json:"action,omitempty" yaml:"action"`
}

// TriageStage is one declared cascade stage.
type TriageStage struct {
	ID             string       `json:"id,omitempty" yaml:"id"`
	Kind           string       `json:"kind" yaml:"kind"`
	Rules          []TriageRule `json:"rules,omitempty" yaml:"rules"`
	SQL            string       `json:"sql,omitempty" yaml:"sql"`
	Starlark       string       `json:"starlark,omitempty" yaml:"starlark"`
	DiscardLabels  []string     `json:"discard_labels,omitempty" yaml:"discard_labels"`
	SettleLabels   []string     `json:"settle_labels,omitempty" yaml:"settle_labels"`
	Model          string       `json:"model,omitempty" yaml:"model"`
	CostUSDPerItem float64      `json:"cost_usd_per_item,omitempty" yaml:"cost_usd_per_item"`
}

// TriageCascade is the domain-declared code-first filter pipeline.
type TriageCascade struct {
	AuditRate     float64       `json:"audit_rate,omitempty" yaml:"audit_rate"`
	AuditSeed     int64         `json:"audit_seed,omitempty" yaml:"audit_seed"`
	BudgetUSD     float64       `json:"budget_usd,omitempty" yaml:"budget_usd"`
	CheapModel    string        `json:"cheap_model,omitempty" yaml:"cheap_model"`
	StrongModel   string        `json:"strong_model,omitempty" yaml:"strong_model"`
	CheapCostUSD  float64       `json:"cheap_cost_usd,omitempty" yaml:"cheap_cost_usd"`
	StrongCostUSD float64       `json:"strong_cost_usd,omitempty" yaml:"strong_cost_usd"`
	Stages        []TriageStage `json:"stages,omitempty" yaml:"stages"`
}

// TriageItemDecision records one item at one stage.
type TriageItemDecision struct {
	ItemID    string         `json:"item_id"`
	StageID   string         `json:"stage_id"`
	StageKind string         `json:"stage_kind"`
	Action    string         `json:"action"`
	Label     string         `json:"label,omitempty"`
	Reason    string         `json:"reason,omitempty"`
	Item      map[string]any `json:"item,omitempty"`
}

// TriageStageReport is per-stage counts, tokens, and cost.
type TriageStageReport struct {
	StageID    string  `json:"stage_id"`
	Kind       string  `json:"kind"`
	In         int     `json:"in"`
	Passed     int     `json:"passed"`
	Discarded  int     `json:"discarded"`
	Unsettled  int     `json:"unsettled"`
	Tokens     int     `json:"tokens"`
	CostUSD    float64 `json:"cost_usd"`
	AuditCount int     `json:"audit_count"`
}

// TriageAuditSample is a discarded item retained for human audit.
type TriageAuditSample struct {
	RunID     string         `json:"run_id"`
	StageID   string         `json:"stage_id"`
	ItemID    string         `json:"item_id"`
	Item      map[string]any `json:"item,omitempty"`
	Reason    string         `json:"reason,omitempty"`
	Seed      int64          `json:"seed"`
	CreatedAt string         `json:"created_at"`
}

// TriageRun is a persisted cascade execution and its report.
type TriageRun struct {
	ID                string               `json:"id"`
	TenantID          string               `json:"tenant_id,omitempty"`
	DomainID          string               `json:"domain_id"`
	Status            string               `json:"status"`
	StopReason        string               `json:"stop_reason,omitempty"`
	AuditSeed         int64                `json:"audit_seed"`
	AuditRate         float64              `json:"audit_rate"`
	BudgetUSD         float64              `json:"budget_usd,omitempty"`
	Stages            []TriageStageReport  `json:"stages"`
	Decisions         []TriageItemDecision `json:"decisions,omitempty"`
	AuditSample       []TriageAuditSample  `json:"audit_sample,omitempty"`
	PassedItems       []map[string]any     `json:"passed_items,omitempty"`
	TotalCostUSD      float64              `json:"total_cost_usd"`
	StrongOnlyCostUSD float64              `json:"strong_only_cost_usd"`
	SavingsUSD        float64              `json:"savings_usd"`
	ItemsIn           int                  `json:"items_in"`
	ItemsPassed       int                  `json:"items_passed"`
	ItemsDiscarded    int                  `json:"items_discarded"`
	CreatedAt         string               `json:"created_at"`
	FinishedAt        string               `json:"finished_at,omitempty"`
}
