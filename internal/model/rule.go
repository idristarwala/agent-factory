package model

// Where a rule came from.
const (
	RuleSupplied   = "supplied"
	RuleDiscovered = "discovered"
	RuleFeedback   = "feedback"
)

// What a person sees a rule doing.
const (
	RuleOn      = "on"
	RuleTesting = "testing"
	RuleWaiting = "waiting"
	RulePaused  = "paused"
	RuleOff     = "off"
)

// What the measured results say about a rule.
const (
	RuleHelpful  = "helpful"
	RuleNeutral  = "neutral"
	RuleHarmful  = "harmful"
	RuleTooEarly = "too_early"
)

// RuleAboutTeam marks a rule about who works on a case, not about its answer.
const RuleAboutTeam = "team"

// RuleImpact compares the same settled cases with and without one rule.
type RuleImpact struct {
	Verdict string `json:"verdict"`
	// Compared is the number of settled cases answered both ways.
	Compared     int `json:"compared"`
	RightWith    int `json:"right_with"`
	RightWithout int `json:"right_without"`
	// Fixed cases are right only with the rule. Broken cases are right only without it.
	Fixed       int      `json:"fixed"`
	Broken      int      `json:"broken"`
	BrokenCases []string `json:"broken_cases,omitempty"`
	// Runs is how many times it was measured. The figures are from the worst run.
	Runs       int     `json:"runs"`
	CostUSD    float64 `json:"cost_usd,omitempty"`
	Error      string  `json:"error,omitempty"`
	MeasuredAt string  `json:"measured_at"`
}

// RuleReview is what an agent that did not write a rule decided about it.
type RuleReview struct {
	Approved bool   `json:"approved"`
	Reason   string `json:"reason"`
	By       string `json:"by"`
	At       string `json:"at,omitempty"`
	// Failed counts the reviews that gave no usable answer.
	Failed int `json:"failed,omitempty"`
}

// RuleRef names a rule that was in force for a result, as it was at that moment.
type RuleRef struct {
	ID        string `json:"id"`
	Statement string `json:"statement"`
	Source    string `json:"source"`
	// From says in plain words who or what the rule came from.
	From string `json:"from"`
}

// Rule is what a person reviewing the factory's rules needs to see.
type Rule struct {
	RuleRef
	DomainID string `json:"domain_id"`
	State    string `json:"state"`
	// Why explains a rule that is waiting or paused.
	Why string `json:"why,omitempty"`
	// Words is what the person originally said.
	Words         string   `json:"words,omitempty"`
	About         string   `json:"about,omitempty"`
	Affects       string   `json:"affects,omitempty"`
	ActorID       string   `json:"actor_id,omitempty"`
	CaseID        string   `json:"case_id,omitempty"`
	FindingID     string   `json:"finding_id,omitempty"`
	ConflictsWith []string `json:"conflicts_with,omitempty"`
	ApprovedBy    string   `json:"approved_by,omitempty"`
	// ConfirmedBy is the person who decided that the rule should be on, and
	// ConfirmedWhy the reason they gave.
	ConfirmedBy  string `json:"confirmed_by,omitempty"`
	ConfirmedWhy string `json:"confirmed_why,omitempty"`
	// Outside means the rule may rest on information from outside the factory.
	Outside   bool        `json:"outside,omitempty"`
	Review    *RuleReview `json:"review,omitempty"`
	Impact    *RuleImpact `json:"impact,omitempty"`
	CreatedAt string      `json:"created_at"`
}

// RuleReport says what one round of learning changed.
type RuleReport struct {
	DomainID   string   `json:"domain_id"`
	Added      []Rule   `json:"added"`
	SwitchedOn []Rule   `json:"switched_on"`
	Waiting    []Rule   `json:"waiting"`
	Paused     []Rule   `json:"paused"`
	Notes      []string `json:"notes,omitempty"`
}
