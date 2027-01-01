package model

import "fmt"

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
	// TeamRequired means a person's rule asks for the team, whatever the score.
	TeamRequired bool              `json:"team_required,omitempty"`
	Rounds       []SwarmBuildRound `json:"rounds"`
	// PracticeCases were shown to the steward. HeldOutCases never were.
	PracticeCases int         `json:"practice_cases"`
	HeldOutCases  int         `json:"held_out_cases"`
	Single        *SwarmScore `json:"single,omitempty"`
	Team          *SwarmScore `json:"team,omitempty"`
	// Previous is the replaced design's score on the same held-back cases.
	Previous *SwarmScore `json:"previous,omitempty"`
	// Baseline is the same-as-today score on held-back numeric cases that have a
	// prior value. Cases with no prior value are left out.
	Baseline *SwarmScore `json:"baseline,omitempty"`
	// DesignRate, BaselineRate and Skill compare the design with that baseline
	// on the same cases. Skill is 1 - designError/baselineError.
	DesignRate   *float64 `json:"design_rate,omitempty"`
	BaselineRate *float64 `json:"baseline_rate,omitempty"`
	Skill        *float64 `json:"skill,omitempty"`
	MinSkill     *float64 `json:"min_skill,omitempty"`
	TotalTokens  int      `json:"total_tokens"`
	// CostUSD is everything the build spent. Its spending limit holds for this sum.
	CostUSD float64 `json:"cost_usd,omitempty"`
	// SpendingLimit is the USD cap for this build and, for a new domain, the domain it creates.
	SpendingLimit float64 `json:"spending_limit,omitempty"`
	// UnlimitedSpending says that an owner chose to have no cap in USD.
	UnlimitedSpending bool `json:"unlimited_spending,omitempty"`
	// MaxTokens is the token cap for this build. The spending limit remains the hard stop on money.
	MaxTokens int `json:"max_tokens,omitempty"`
	// GoalMet says whether enough held-back answers were right, more than one
	// fixed answer would get, and a numeric design beat repeating today's value
	// by MinSkill. It is empty when nothing was tested.
	GoalMet *bool `json:"goal_met,omitempty"`
	// AnswerChecks are the past answers the evidence contradicts, and what became of them.
	AnswerChecks []AnswerCheck `json:"answer_checks,omitempty"`
	// AnswersNote says why past answers were used as given although many looked wrong.
	AnswersNote string `json:"answers_note,omitempty"`
	// AsGiven is the result's score against the held-back answers as they were
	// before this build's last checks. It is empty when those changed nothing.
	AsGiven *SwarmScore `json:"as_given,omitempty"`
	// Rules were supplied with the goal or are already on for the domain.
	Rules      []RuleRef `json:"rules,omitempty"`
	CreatedBy  string    `json:"created_by,omitempty"`
	CreatedAt  string    `json:"created_at"`
	UpdatedAt  string    `json:"updated_at,omitempty"`
	FinishedAt string    `json:"finished_at,omitempty"`
	// Resume is the saved progress a later build --resume continues from.
	// It is cleared when the build finishes its final test.
	Resume *SwarmBuildResume `json:"resume,omitempty"`
}

// SwarmBuildResume is the progress a stopped build keeps so it can continue.
// Prior spend counts toward the new spending limit.
type SwarmBuildResume struct {
	Input      map[string]any   `json:"input,omitempty"`
	Practice   []map[string]any `json:"practice,omitempty"`
	HeldOut    []map[string]any `json:"held_out,omitempty"`
	Trial      []map[string]any `json:"trial,omitempty"`
	Unseen     []int            `json:"unseen,omitempty"`
	BestDraft  map[string]any   `json:"best_draft,omitempty"`
	BestShown  *SwarmScore      `json:"best_shown,omitempty"`
	BestUnseen *SwarmScore      `json:"best_unseen,omitempty"`
	Feedback   map[string]any   `json:"feedback,omitempty"`
	CaseUSD    float64          `json:"case_usd,omitempty"`
	SpentUSD   float64          `json:"spent_usd,omitempty"`
	ChargedUSD float64          `json:"charged_usd,omitempty"`
	NextRound  int              `json:"next_round,omitempty"`
}

// SwarmBuildRound is one design the steward tried.
type SwarmBuildRound struct {
	Round  int    `json:"round"`
	Change string `json:"change,omitempty"`
	// Causes are the steward's reasons for the mistakes this design made.
	Causes   []string    `json:"causes,omitempty"`
	Agents   []string    `json:"agents"`
	Error    string      `json:"error,omitempty"`
	Practice *SwarmScore `json:"practice,omitempty"`
	// Unseen is the part of Practice on cases the steward was not shown.
	Unseen *SwarmScore `json:"unseen,omitempty"`
}

// SwarmScore counts answers that matched the known answer.
type SwarmScore struct {
	Correct int `json:"correct"`
	Total   int `json:"total"`
	// Fields counts the parts of answers that have named fields.
	Fields        int `json:"fields,omitempty"`
	FieldsCorrect int `json:"fields_correct,omitempty"`
	// Numbers counts numeric answers. Closeness adds up how near each one came:
	// 1 is exact, 0 is off by the whole amount or more.
	Numbers   int     `json:"numbers,omitempty"`
	Closeness float64 `json:"closeness,omitempty"`
	// NumbersExact counts the numeric answers that were exactly right.
	NumbersExact int         `json:"numbers_exact,omitempty"`
	Errors       int         `json:"errors,omitempty"`
	Tokens       int         `json:"tokens"`
	CostUSD      float64     `json:"cost_usd,omitempty"`
	Misses       []SwarmMiss `json:"misses,omitempty"`
	// Near is how close each case came. It stays off the record; the goal check
	// uses it to compare the design with a baseline on the same cases.
	Near map[string]float64 `json:"-"`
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

// Tally puts the score in words, such as "7 of 8", with fields when answers have them.
func (s SwarmScore) Tally() string {
	text := fmt.Sprintf("%d of %d", s.Correct, s.Total)
	if s.Fields > 0 {
		text += fmt.Sprintf(" (%d of %d fields)", s.FieldsCorrect, s.Fields)
	}
	if s.Numbers > 0 {
		text += fmt.Sprintf(", numbers %.1f%% close on average", 100*s.Closeness/float64(s.Numbers))
	}
	if s.Errors > 0 {
		text += fmt.Sprintf(", %d without an answer", s.Errors)
	}
	return text
}

// Better says whether s beats other on the same cases. Answers with named fields
// are compared field by field, so an answer that is nearly right counts for more.
// Numbers are compared by how close they came, because a forecast is never exact.
//
// A case that got no answer says nothing about the design, because the provider
// may have been down. The other side is given those cases, so an outage never
// decides the comparison.
func (s SwarmScore) Better(other SwarmScore) bool {
	other = other.withMissingAnswersRight()
	if gap := s.Closeness - other.Closeness; s.Numbers > 0 && (gap > 1e-9 || gap < -1e-9) {
		return gap > 0
	}
	if s.FieldsCorrect != other.FieldsCorrect {
		return s.FieldsCorrect > other.FieldsCorrect
	}
	return s.Correct > other.Correct
}

// withMissingAnswersRight is the best score s could have had if every case that
// got no answer had been answered perfectly.
func (s SwarmScore) withMissingAnswersRight() SwarmScore {
	if s.Errors <= 0 || s.Total <= 0 {
		return s
	}
	missing := func(parts int) int { return (s.Errors*parts + s.Total - 1) / s.Total }
	s.Correct = min(s.Correct+s.Errors, s.Total)
	s.FieldsCorrect = min(s.FieldsCorrect+missing(s.Fields), s.Fields)
	s.Closeness = min(s.Closeness+float64(missing(s.Numbers)), float64(s.Numbers))
	return s
}

// Share is how much of the job was done right. Unlike Rate, it counts the other
// fields of an answer beside its numbers.
func (s SwarmScore) Share() float64 {
	if s.Numbers > 0 && s.Fields > s.Numbers {
		return (s.Closeness + float64(s.FieldsCorrect-s.NumbersExact)) / float64(s.Fields)
	}
	return s.Rate()
}

// Rate is the share answered correctly: of fields when answers have them,
// otherwise of cases. For numbers it is how close they came on average.
func (s SwarmScore) Rate() float64 {
	if s.Numbers > 0 {
		return s.Closeness / float64(s.Numbers)
	}
	if s.Fields > 0 {
		return float64(s.FieldsCorrect) / float64(s.Fields)
	}
	if s.Total == 0 {
		return 0
	}
	return float64(s.Correct) / float64(s.Total)
}
