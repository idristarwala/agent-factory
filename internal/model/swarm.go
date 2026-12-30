package model

const (
	// SwarmBuildRunning means the steward is still working.
	SwarmBuildRunning = "building"
	// SwarmBuildReady means the steward's design is loaded and starts in practice mode.
	SwarmBuildReady = "ready"
	// SwarmBuildNeedsAnswers means the steward cannot choose without a person.
	SwarmBuildNeedsAnswers = "needs_answers"
	// SwarmBuildFailed means no design loaded.
	SwarmBuildFailed = "failed"

	// ReportsFinding marks an agent that reports one finding to the coordinator
	// instead of answering the whole case.
	ReportsFinding = "finding"
)

// SwarmBuild records how the steward turned one goal into a working domain.
type SwarmBuild struct {
	ID       string `json:"id"`
	DomainID string `json:"domain_id,omitempty"`
	Goal     string `json:"goal"`
	// Kind is "build" for a new domain and "improve" for a change to one.
	Kind   string `json:"kind"`
	Status string `json:"status"`
	// Step says in plain words what the steward is doing.
	Step      string   `json:"step,omitempty"`
	Reason    string   `json:"reason,omitempty"`
	Questions []string `json:"questions,omitempty"`
	// Assumptions are the choices the steward made without asking.
	Assumptions []string `json:"assumptions,omitempty"`
	// Agents is the team the steward designed. TeamKept says whether it runs.
	Agents   []SpecialistTemplate `json:"agents"`
	TeamKept bool                 `json:"team_kept"`
	Rounds   []SwarmBuildRound    `json:"rounds"`
	// PracticeCases were shown to the steward. HeldOutCases never were.
	PracticeCases int         `json:"practice_cases"`
	HeldOutCases  int         `json:"held_out_cases"`
	Single        *SwarmScore `json:"single,omitempty"`
	Team          *SwarmScore `json:"team,omitempty"`
	// Previous is the replaced design's score on the same held-back cases.
	Previous    *SwarmScore `json:"previous,omitempty"`
	TotalTokens int         `json:"total_tokens"`
	CreatedBy   string      `json:"created_by,omitempty"`
	CreatedAt   string      `json:"created_at"`
	UpdatedAt   string      `json:"updated_at,omitempty"`
	FinishedAt  string      `json:"finished_at,omitempty"`
}

// SwarmBuildRound is one design the steward tried.
type SwarmBuildRound struct {
	Round    int         `json:"round"`
	Change   string      `json:"change,omitempty"`
	Agents   []string    `json:"agents"`
	Error    string      `json:"error,omitempty"`
	Practice *SwarmScore `json:"practice,omitempty"`
}

// SwarmScore counts answers that matched the known answer.
type SwarmScore struct {
	Correct int         `json:"correct"`
	Total   int         `json:"total"`
	Errors  int         `json:"errors,omitempty"`
	Tokens  int         `json:"tokens"`
	Misses  []SwarmMiss `json:"misses,omitempty"`
}

// SwarmMiss is one case the design answered wrongly.
type SwarmMiss struct {
	CaseID   string           `json:"case_id"`
	Input    map[string]any   `json:"input,omitempty"`
	Expected any              `json:"expected"`
	Got      any              `json:"got,omitempty"`
	Error    string           `json:"error,omitempty"`
	Reports  []map[string]any `json:"reports,omitempty"`
}

// Rate is the share of cases answered correctly.
func (s SwarmScore) Rate() float64 {
	if s.Total == 0 {
		return 0
	}
	return float64(s.Correct) / float64(s.Total)
}
