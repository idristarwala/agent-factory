package model

// How a realized outcome was established.
const (
	// OutcomeObserved is later observed data, such as realized demand.
	OutcomeObserved = "observed"
	// OutcomeBacktest is a point-in-time backtest with an enforced cutoff.
	OutcomeBacktest = "backtest"
	// OutcomeHoldoutValidation is a finding that held on set-aside data.
	OutcomeHoldoutValidation = "holdout_validation"
	// OutcomeExperiment is the measured effect of a confirmed action.
	OutcomeExperiment = "experiment"
)

// OutcomeProvenance says where a verified outcome comes from: its source, the
// time window it covers, and how it was verified.
type OutcomeProvenance struct {
	OutcomeID       string   `json:"outcome_id"`
	CaseID          string   `json:"case_id,omitempty"`
	TargetField     string   `json:"target_field,omitempty"`
	Source          string   `json:"source"`
	Method          string   `json:"method"`
	WindowStart     string   `json:"window_start,omitempty"`
	WindowEnd       string   `json:"window_end,omitempty"`
	ObservedAt      string   `json:"observed_at"`
	VerificationIDs []string `json:"verification_ids,omitempty"`
}

// OutcomeTrack is how one kind of discovered problem, action, or forecast
// turned out in verified outcomes.
type OutcomeTrack struct {
	FindingType string `json:"finding_type"`
	Kind        string `json:"kind"`
	// Scored counts verified outcomes and Held the ones that went as claimed.
	Scored    int     `json:"scored"`
	Held      int     `json:"held"`
	MeanScore float64 `json:"mean_score"`
	// Outcomes are the newest verified outcomes behind these numbers.
	Outcomes []OutcomeProvenance `json:"outcomes,omitempty"`
}
