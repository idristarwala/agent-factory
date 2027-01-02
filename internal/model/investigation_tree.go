package model

// InvestigationTree is an investigation as a reader follows it: every idea, what
// was said for and against it, and what it cost.
type InvestigationTree struct {
	InvestigationID string `json:"investigation_id"`
	DomainID        string `json:"domain_id"`
	Status          string `json:"status"`
	// GovernanceMode says who may act on what is found.
	GovernanceMode string       `json:"governance_mode"`
	Spending       TreeSpending `json:"spending"`
	Ideas          []TreeIdea   `json:"ideas"`
}

// TreeSpending compares what the run used with its limits. A zero limit means that
// the request named none.
type TreeSpending struct {
	CostUSD    float64 `json:"cost_usd"`
	MaxCostUSD float64 `json:"max_cost_usd"`
	Tokens     int     `json:"tokens"`
	MaxTokens  int     `json:"max_tokens"`
	Exhausted  bool    `json:"exhausted"`
}

// TreeIdea is one idea. ParentIDs are the ideas it came from or belongs to. CostUSD
// and Tokens are nil when no trace of the idea was kept, because that does not mean
// it was free.
type TreeIdea struct {
	ID        string         `json:"id"`
	ParentIDs []string       `json:"parent_ids"`
	Statement string         `json:"statement"`
	Slice     map[string]any `json:"slice,omitempty"`
	Mechanism string         `json:"mechanism,omitempty"`
	Measure   string         `json:"measure,omitempty"`
	// Status is one of the Hypothesis states.
	Status string `json:"status"`
	// Ruling is promote, reject, or hold when a debate ended with one.
	Ruling string `json:"ruling,omitempty"`
	// Joined marks one cause that explains several findings.
	Joined    bool           `json:"joined,omitempty"`
	Proposer  string         `json:"proposer,omitempty"`
	Round     int            `json:"round,omitempty"`
	RawP      float64        `json:"raw_p,omitempty"`
	AdjustedP float64        `json:"adjusted_p,omitempty"`
	CostUSD   *float64       `json:"cost_usd,omitempty"`
	Tokens    *int           `json:"tokens,omitempty"`
	Debate    []TreeArgument `json:"debate"`
	// Repeats counts how often the same idea came up again.
	Repeats int `json:"repeats"`
}

// TreeArgument is one argument or check for or against an idea. Error means that a
// check did not run, which says nothing about the idea.
type TreeArgument struct {
	Kind  string `json:"kind"`
	By    string `json:"by"`
	Model string `json:"model,omitempty"`
	Round int    `json:"round,omitempty"`
	Body  string `json:"body"`
	Error string `json:"error,omitempty"`
}
