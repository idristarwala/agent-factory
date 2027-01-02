package model

// Finding-type trust levels. New types start at canary and expand only after
// enough scored outcomes meet the documented thresholds.
const (
	TrustLevelCanary  = "canary"
	TrustLevelLimited = "limited"
	TrustLevelTrusted = "trusted"
	TrustLevelDemoted = "demoted"

	OutcomeKindForecast = "forecast"
	OutcomeKindFinding  = "finding"
	OutcomeKindAction   = "action"

	FindingHeld      = "held"
	FindingPersisted = "persisted"
	FindingResolved  = "resolved"
	FindingMissed    = "missed"

	ActionImproved  = "improved"
	ActionUnchanged = "unchanged"
	ActionDegraded  = "degraded"

	RollbackSucceeded = "succeeded"
	RollbackFailed    = "failed"
	RollbackUnknown   = "unknown"

	PolicyChangeRetained  = "retained"
	PolicyChangeDiscarded = "discarded"

	OutcomeLoopActor = "agent:outcome-loop"
)

// OutcomeAutonomyConfig holds the documented, operator-set limits for the
// closed-loop outcome scorer. Zero values take the documented defaults.
type OutcomeAutonomyConfig struct {
	Enabled               bool    `json:"enabled,omitempty" yaml:"enabled"`
	MinScoredOutcomes     int     `json:"min_scored_outcomes,omitempty" yaml:"min_scored_outcomes"`
	PromoteScore          float64 `json:"promote_score,omitempty" yaml:"promote_score"`
	DemoteScore           float64 `json:"demote_score,omitempty" yaml:"demote_score"`
	DriftWindow           int     `json:"drift_window,omitempty" yaml:"drift_window"`
	DriftDrop             float64 `json:"drift_drop,omitempty" yaml:"drift_drop"`
	CanaryBlastRadius     int     `json:"canary_blast_radius,omitempty" yaml:"canary_blast_radius"`
	ExpandedBlastRadius   int     `json:"expanded_blast_radius,omitempty" yaml:"expanded_blast_radius"`
	CanaryCostUSD         float64 `json:"canary_cost_usd,omitempty" yaml:"canary_cost_usd"`
	ExpandedCostUSD       float64 `json:"expanded_cost_usd,omitempty" yaml:"expanded_cost_usd"`
	RollbackDegrade       float64 `json:"rollback_degrade,omitempty" yaml:"rollback_degrade"`
	CalibrationMinSamples int     `json:"calibration_min_samples,omitempty" yaml:"calibration_min_samples"`
	VerificationMinScore  float64 `json:"verification_min_score,omitempty" yaml:"verification_min_score"`
	LoopBudgetUSD         float64 `json:"loop_budget_usd,omitempty" yaml:"loop_budget_usd"`
	ActionCostUSD         float64 `json:"action_cost_usd,omitempty" yaml:"action_cost_usd"`
	CostWindowHours       int     `json:"cost_window_hours,omitempty" yaml:"cost_window_hours"`
	MeasureAfterHours     int     `json:"measure_after_hours,omitempty" yaml:"measure_after_hours"`
	MetricField           string  `json:"metric_field,omitempty" yaml:"metric_field"`
	HigherIsBetter        *bool   `json:"higher_is_better,omitempty" yaml:"higher_is_better"`
}

// RolloutPolicy limits changes that are made because of a finding. Zero means the
// default of internal/rollout.
type RolloutPolicy struct {
	// MaterialityUSD is where hybrid mode starts to ask a person.
	MaterialityUSD float64 `json:"materiality_usd,omitempty" yaml:"materiality_usd"`
	// CanaryShare and CanaryUnits cap how many units a first try may change.
	CanaryShare   float64 `json:"canary_share,omitempty" yaml:"canary_share"`
	CanaryUnits   int     `json:"canary_units,omitempty" yaml:"canary_units"`
	CanaryCostUSD float64 `json:"canary_cost_usd,omitempty" yaml:"canary_cost_usd"`
	CostUSD       float64 `json:"cost_usd,omitempty" yaml:"cost_usd"`
}

// OutcomeScore is one realized comparison of a forecast, finding, or action.
type OutcomeScore struct {
	ID              string         `json:"id"`
	DomainID        string         `json:"domain_id"`
	FindingType     string         `json:"finding_type"`
	Kind            string         `json:"kind"`
	OutcomeID       string         `json:"outcome_id,omitempty"`
	PredictionID    string         `json:"prediction_id,omitempty"`
	FindingID       string         `json:"finding_id,omitempty"`
	ActionID        string         `json:"action_id,omitempty"`
	CaseID          string         `json:"case_id,omitempty"`
	Score           float64        `json:"score"`
	Held            bool           `json:"held"`
	FindingResult   string         `json:"finding_result,omitempty"`
	ActionResult    string         `json:"action_result,omitempty"`
	PreMetric       *float64       `json:"pre_metric,omitempty"`
	PostMetric      *float64       `json:"post_metric,omitempty"`
	ModelName       string         `json:"model_name,omitempty"`
	VerificationIDs []string       `json:"verification_ids,omitempty"`
	Metrics         map[string]any `json:"metrics,omitempty"`
	Seq             int            `json:"seq"`
	CreatedAt       string         `json:"created_at"`
}

// FindingTypeTrust is the current trust and autonomy for one finding type.
type FindingTypeTrust struct {
	ID              string  `json:"id"`
	DomainID        string  `json:"domain_id"`
	FindingType     string  `json:"finding_type"`
	Level           string  `json:"level"`
	PendingLevel    string  `json:"pending_level,omitempty"`
	ScoredOutcomes  int     `json:"scored_outcomes"`
	MeanScore       float64 `json:"mean_score"`
	RecentMean      float64 `json:"recent_mean"`
	BlastRadiusCap  int     `json:"blast_radius_cap"`
	CostCapUSD      float64 `json:"cost_cap_usd"`
	LiveActions     int     `json:"live_actions"`
	SpentUSD        float64 `json:"spent_usd"`
	ExpansionHalted bool    `json:"expansion_halted,omitempty"`
	UpdatedAt       string  `json:"updated_at"`
}

// OutcomePolicy is the live calibration, model choice, and verification floor.
type OutcomePolicy struct {
	ID                   string  `json:"id"`
	DomainID             string  `json:"domain_id"`
	CalibrationScale     float64 `json:"calibration_scale"`
	SelectedModel        string  `json:"selected_model,omitempty"`
	VerificationMinScore float64 `json:"verification_min_score"`
	LastRetainedChange   string  `json:"last_retained_change,omitempty"`
	LastDiscardedChange  string  `json:"last_discarded_change,omitempty"`
	LoopSpentUSD         float64 `json:"loop_spent_usd,omitempty"`
	UpdatedAt            string  `json:"updated_at"`
}

// OutcomeRollback records one automatic reverse of a degrading action.
type OutcomeRollback struct {
	ID        string `json:"id"`
	DomainID  string `json:"domain_id"`
	ActionID  string `json:"action_id"`
	OutcomeID string `json:"outcome_id,omitempty"`
	ScoreID   string `json:"score_id,omitempty"`
	Status    string `json:"status"`
	Reason    string `json:"reason"`
	Proof     string `json:"proof,omitempty"`
	CreatedAt string `json:"created_at"`
}

// OutcomeAuditEntry is one tamper-evident link in the outcome loop trail.
type OutcomeAuditEntry struct {
	Seq             int            `json:"seq"`
	ID              string         `json:"id"`
	DomainID        string         `json:"domain_id"`
	Kind            string         `json:"kind"`
	FindingID       string         `json:"finding_id,omitempty"`
	FindingType     string         `json:"finding_type,omitempty"`
	VerificationIDs []string       `json:"verification_ids,omitempty"`
	ActionID        string         `json:"action_id,omitempty"`
	OutcomeID       string         `json:"outcome_id,omitempty"`
	ScoreID         string         `json:"score_id,omitempty"`
	TrustFrom       string         `json:"trust_from,omitempty"`
	TrustTo         string         `json:"trust_to,omitempty"`
	RollbackID      string         `json:"rollback_id,omitempty"`
	Detail          map[string]any `json:"detail,omitempty"`
	PrevHash        string         `json:"prev_hash"`
	Hash            string         `json:"hash"`
	CreatedAt       string         `json:"created_at"`
}

// OutcomeLoopReport is the scheduler or operator view of one closed-loop pass.
type OutcomeLoopReport struct {
	DomainID     string             `json:"domain_id"`
	Scored       int                `json:"scored"`
	Promoted     int                `json:"promoted"`
	Demoted      int                `json:"demoted"`
	RolledBack   int                `json:"rolled_back"`
	RollbackFail int                `json:"rollback_failed"`
	Discarded    int                `json:"discarded_changes"`
	Trust        []FindingTypeTrust `json:"trust,omitempty"`
	Policy       OutcomePolicy      `json:"policy"`
	AuditOK      bool               `json:"audit_ok"`
}
