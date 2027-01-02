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

	// RollbackPending is saved before the target is called, so a crash in between
	// leaves a rollback to pick up.
	RollbackPending   = "pending"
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
	// Enabled turns the loop on. An autonomous domain has it on without this.
	Enabled bool `json:"enabled,omitempty" yaml:"enabled"`
	// Disabled keeps the loop off, also in an autonomous domain.
	Disabled              bool    `json:"disabled,omitempty" yaml:"disabled"`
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
	// ControlField is the target's metric for a group the actions do not touch.
	ControlField string `json:"control_field,omitempty" yaml:"control_field"`
	// Guardrails are metrics that may not get worse while the main one improves.
	Guardrails []GuardrailConfig `json:"guardrails,omitempty" yaml:"guardrails"`
}

// GuardrailConfig names a metric of the target and how much worse it may get.
type GuardrailConfig struct {
	Field          string `json:"field" yaml:"field"`
	HigherIsBetter *bool  `json:"higher_is_better" yaml:"higher_is_better"`
	// MaxDegrade is a share of the earlier value. Zero uses rollback_degrade.
	MaxDegrade float64 `json:"max_degrade,omitempty" yaml:"max_degrade"`
}

// GuardrailReading is a guardrail metric before and after an action.
type GuardrailReading struct {
	Name           string   `json:"name"`
	Pre            *float64 `json:"pre"`
	Post           *float64 `json:"post"`
	HigherIsBetter *bool    `json:"higher_is_better,omitempty"`
	MaxDegrade     float64  `json:"max_degrade,omitempty"`
	ControlPre     *float64 `json:"control_pre,omitempty"`
	ControlPost    *float64 `json:"control_post,omitempty"`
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
	ID            string   `json:"id"`
	DomainID      string   `json:"domain_id"`
	FindingType   string   `json:"finding_type"`
	Kind          string   `json:"kind"`
	OutcomeID     string   `json:"outcome_id,omitempty"`
	PredictionID  string   `json:"prediction_id,omitempty"`
	FindingID     string   `json:"finding_id,omitempty"`
	ActionID      string   `json:"action_id,omitempty"`
	CaseID        string   `json:"case_id,omitempty"`
	Score         float64  `json:"score"`
	Held          bool     `json:"held"`
	FindingResult string   `json:"finding_result,omitempty"`
	ActionResult  string   `json:"action_result,omitempty"`
	PreMetric     *float64 `json:"pre_metric,omitempty"`
	PostMetric    *float64 `json:"post_metric,omitempty"`
	// Method says what the action was compared with: counterfactual,
	// difference_in_differences, or before_after. Expected is that value.
	Method   string   `json:"method,omitempty"`
	Expected *float64 `json:"expected,omitempty"`
	// GuardrailsBreached got worse than allowed. GuardrailsUnknown could not be
	// read, which is not the same as being fine. Both keep trust from growing.
	GuardrailsBreached []string       `json:"guardrails_breached,omitempty"`
	GuardrailsUnknown  []string       `json:"guardrails_unknown,omitempty"`
	ModelName          string         `json:"model_name,omitempty"`
	VerificationIDs    []string       `json:"verification_ids,omitempty"`
	Metrics            map[string]any `json:"metrics,omitempty"`
	Seq                int            `json:"seq"`
	CreatedAt          string         `json:"created_at"`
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
	// CanaryPaused says why no new action of this type may run.
	CanaryPaused string `json:"canary_paused,omitempty"`
	UpdatedAt    string `json:"updated_at"`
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
	// Holdouts are the windows of outcomes that already judged a change. Each one
	// judges once and is training data afterwards.
	Holdouts  []OutcomeHoldout `json:"holdouts,omitempty"`
	UpdatedAt string           `json:"updated_at"`
}

// OutcomeHoldout is a window of outcomes, by sequence number, that judged a
// policy change.
type OutcomeHoldout struct {
	FromSeq    int    `json:"from_seq"`
	ThroughSeq int    `json:"through_seq"`
	Outcomes   int    `json:"outcomes"`
	Result     string `json:"result"`
	UsedAt     string `json:"used_at"`
}

// OutcomeAlert asks a person to look at the closed loop. It stays open until the
// cause is gone.
type OutcomeAlert struct {
	ID          string `json:"id"`
	DomainID    string `json:"domain_id"`
	FindingType string `json:"finding_type,omitempty"`
	ActionID    string `json:"action_id,omitempty"`
	RollbackID  string `json:"rollback_id,omitempty"`
	Kind        string `json:"kind"`
	Message     string `json:"message"`
	CreatedAt   string `json:"created_at"`
	ResolvedAt  string `json:"resolved_at,omitempty"`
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
	// FindingType has no new canaries while this rollback is open.
	FindingType string `json:"finding_type,omitempty"`
	Attempts    int    `json:"attempts,omitempty"`
	// NextAttemptAt is when a failed or unknown rollback is looked at again.
	NextAttemptAt string `json:"next_attempt_at,omitempty"`
	// DeadLetter is set when the retries ran out and a person has to act.
	DeadLetter bool   `json:"dead_letter,omitempty"`
	UpdatedAt  string `json:"updated_at,omitempty"`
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
	Alerts       []OutcomeAlert     `json:"alerts,omitempty"`
	// Errors are steps of the loop that failed. Each is also in the audit trail.
	Errors []string `json:"errors,omitempty"`
}
