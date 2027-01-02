package model

// Clarify-first intake statuses and paths.
const (
	IntakeStatusPending    = "pending"
	IntakeStatusConfirmed  = "confirmed"
	IntakeStatusSkipped    = "skipped"
	IntakeStatusStandin    = "steward_standin"
	IntakePathHuman        = "human"
	IntakePathSkip         = "skip"
	IntakePathSteward      = "steward_standin"
	IntakePathDisabled     = "disabled"
	MaxIntakeQuestions     = 5
	IntakeQuestionGoal     = "goal"
	IntakeQuestionAudience = "audience"
	IntakeQuestionTried    = "tried"
	IntakeQuestionBad      = "bad_result"
	IntakeQuestionSuccess  = "success"
)

// IntakeConfig is the domain-declared clarify-first intake policy.
type IntakeConfig struct {
	Enabled        *bool    `json:"enabled,omitempty" yaml:"enabled"`
	StewardStandin bool     `json:"steward_standin,omitempty" yaml:"steward_standin"`
	Questions      []string `json:"questions,omitempty" yaml:"questions"`
}

// IntakeQuestion is one clarifying question, capped at five per job.
type IntakeQuestion struct {
	ID     string `json:"id"`
	Topic  string `json:"topic"`
	Prompt string `json:"prompt"`
}

// IntakeRecord is the durable restatement, questions, answers, and confirmation.
type IntakeRecord struct {
	ID                   string            `json:"id"`
	TenantID             string            `json:"tenant_id,omitempty"`
	DomainID             string            `json:"domain_id"`
	SubjectKind          string            `json:"subject_kind"`
	SubjectID            string            `json:"subject_id"`
	GovernanceMode       string            `json:"governance_mode"`
	Path                 string            `json:"path"`
	Status               string            `json:"status"`
	Restatement          string            `json:"restatement"`
	CorrectedRestatement string            `json:"corrected_restatement,omitempty"`
	Questions            []IntakeQuestion  `json:"questions"`
	Answers              map[string]string `json:"answers,omitempty"`
	ConfirmedBy          string            `json:"confirmed_by,omitempty"`
	ConfirmedAt          string            `json:"confirmed_at,omitempty"`
	PlanGoal             string            `json:"plan_goal,omitempty"`
	// HoldAdvance keeps the case waiting for a person's next step after intake,
	// because it was admitted with auto_advance off.
	HoldAdvance bool   `json:"hold_advance,omitempty"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
}

// EffectiveRestatement returns the human correction when present.
func (r IntakeRecord) EffectiveRestatement() string {
	if r.CorrectedRestatement != "" {
		return r.CorrectedRestatement
	}
	return r.Restatement
}
