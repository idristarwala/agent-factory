// Package reports renders findings, scorecards, and run reports from structured
// data using reusable HTML templates. Agents supply data, not markup.
package reports

// Kind names one HTML report template.
const (
	KindFinding   = "finding"
	KindScorecard = "scorecard"
	KindRun       = "run"
)

// KV is one labeled value in a deterministic table.
type KV struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// Badge is a status chip shown in the shared layout.
type Badge struct {
	Label string `json:"label"`
	Tone  string `json:"tone"`
}

// EvidenceItem is one supporting or contradicting record.
type EvidenceItem struct {
	Kind   string `json:"kind,omitempty"`
	Ref    string `json:"ref,omitempty"`
	CaseID string `json:"case_id,omitempty"`
	Note   string `json:"note,omitempty"`
}

// CheckResult is one done-criteria check evaluation.
type CheckResult struct {
	ID       string `json:"id"`
	Kind     string `json:"kind,omitempty"`
	Expected string `json:"expected,omitempty"`
	Observed string `json:"observed,omitempty"`
	Passed   bool   `json:"passed"`
	Error    string `json:"error,omitempty"`
}

// StageCost is one triage-stage spend row.
type StageCost struct {
	Stage   string  `json:"stage"`
	CostUSD float64 `json:"cost_usd,omitempty"`
	Tokens  int     `json:"tokens,omitempty"`
}

// CriticOutcome is one critic verdict recorded on a run.
type CriticOutcome struct {
	Verdict string `json:"verdict,omitempty"`
	Status  string `json:"status,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

// EpicFields are optional v1.4.0 result blocks. Missing fields stay hidden.
type EpicFields struct {
	DoneChecks       []CheckResult   `json:"done_checks,omitempty"`
	WorstOfN         *float64        `json:"worst_of_n,omitempty"`
	Mean             *float64        `json:"mean,omitempty"`
	WorstOfNCount    int             `json:"n,omitempty"`
	EvaluatorHash    string          `json:"evaluator_hash,omitempty"`
	TriageStageCosts []StageCost     `json:"triage_stage_costs,omitempty"`
	CriticOutcomes   []CriticOutcome `json:"critic_outcomes,omitempty"`
}

// FindingReport is the structured finding or pattern review model.
type FindingReport struct {
	ID               string         `json:"id"`
	DomainID         string         `json:"domain_id,omitempty"`
	Statement        string         `json:"statement"`
	Slice            string         `json:"slice,omitempty"`
	Mechanism        string         `json:"mechanism,omitempty"`
	Status           string         `json:"status,omitempty"`
	ValidationStatus string         `json:"validation_status,omitempty"`
	External         bool           `json:"external,omitempty"`
	Untrusted        bool           `json:"untrusted,omitempty"`
	Confidence       *float64       `json:"confidence,omitempty"`
	RawP             *float64       `json:"raw_p,omitempty"`
	AdjustedP        *float64       `json:"adjusted_p,omitempty"`
	Claimed          []KV           `json:"claimed,omitempty"`
	Verified         []KV           `json:"verified,omitempty"`
	Holdout          []KV           `json:"holdout,omitempty"`
	Match            []KV           `json:"match,omitempty"`
	Supporting       []EvidenceItem `json:"supporting,omitempty"`
	Contradicting    []EvidenceItem `json:"contradicting,omitempty"`
	Notes            []string       `json:"notes,omitempty"`
	Epic             EpicFields     `json:"epic,omitempty"`
}

// Table is one named scorecard or run table.
type Table struct {
	Title   string     `json:"title"`
	Headers []string   `json:"headers"`
	Rows    [][]string `json:"rows"`
}

// ScorecardReport is the structured scorecard model.
type ScorecardReport struct {
	Title       string     `json:"title,omitempty"`
	Version     string     `json:"version,omitempty"`
	Mode        string     `json:"mode,omitempty"`
	Status      string     `json:"status,omitempty"`
	Summary     []KV       `json:"summary,omitempty"`
	Gates       []KV       `json:"gates,omitempty"`
	Tables      []Table    `json:"tables,omitempty"`
	Limitations []string   `json:"limitations,omitempty"`
	Notes       []string   `json:"notes,omitempty"`
	Epic        EpicFields `json:"epic,omitempty"`
}

// RunReport is the structured evaluation or investigation run model.
type RunReport struct {
	ID       string     `json:"id"`
	Kind     string     `json:"kind,omitempty"`
	DomainID string     `json:"domain_id,omitempty"`
	Status   string     `json:"status,omitempty"`
	Title    string     `json:"title,omitempty"`
	Question string     `json:"question,omitempty"`
	Mode     string     `json:"mode,omitempty"`
	Metrics  []KV       `json:"metrics,omitempty"`
	Patterns []string   `json:"patterns,omitempty"`
	Notes    []string   `json:"notes,omitempty"`
	Epic     EpicFields `json:"epic,omitempty"`
}

// Page is the shared layout payload passed to html/template.
type Page struct {
	Title     string
	Kind      string
	Status    string
	Badges    []Badge
	Finding   *FindingReport
	Scorecard *ScorecardReport
	Run       *RunReport
	Epic      EpicFields
}
