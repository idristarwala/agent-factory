package model

// Done-criteria check kinds. A contract is a short list of these checks.
const (
	DoneCheckMetric   = "metric_threshold"
	DoneCheckTest     = "passing_test"
	DoneCheckArtifact = "artifact"
)

// DoneCheck is one machine-checkable success condition declared before work starts.
type DoneCheck struct {
	ID       string   `json:"id" yaml:"id"`
	Kind     string   `json:"kind" yaml:"kind"`
	Metric   string   `json:"metric,omitempty" yaml:"metric"`
	Operator string   `json:"operator,omitempty" yaml:"operator"`
	Value    *float64 `json:"value,omitempty" yaml:"value"`
	Test     string   `json:"test,omitempty" yaml:"test"`
	Command  string   `json:"command,omitempty" yaml:"command"`
	Path     string   `json:"path,omitempty" yaml:"path"`
	Schema   string   `json:"schema,omitempty" yaml:"schema"`
}

// DoneCriteria is the declared success contract for a domain, case, or job.
type DoneCriteria struct {
	Checks []DoneCheck `json:"checks" yaml:"checks"`
	Hash   string      `json:"hash,omitempty" yaml:"hash,omitempty"`
}

// DoneCheckResult is one evaluation of a declared check.
type DoneCheckResult struct {
	CheckID   string `json:"check_id"`
	Kind      string `json:"kind"`
	Expected  string `json:"expected"`
	Observed  string `json:"observed"`
	Passed    bool   `json:"passed"`
	Timestamp string `json:"timestamp"`
	Error     string `json:"error,omitempty"`
}

// DoneEvaluation is the durable record of one done-criteria evaluation.
type DoneEvaluation struct {
	ID           string            `json:"id"`
	TenantID     string            `json:"tenant_id,omitempty"`
	DomainID     string            `json:"domain_id"`
	SubjectKind  string            `json:"subject_kind"`
	SubjectID    string            `json:"subject_id"`
	ContractHash string            `json:"contract_hash,omitempty"`
	Unchecked    bool              `json:"unchecked"`
	Passed       bool              `json:"passed"`
	Status       string            `json:"status"`
	Attempt      int               `json:"attempt"`
	Results      []DoneCheckResult `json:"results"`
	CreatedAt    string            `json:"created_at"`
}

const (
	DoneStatusUnchecked                   = "unchecked"
	DoneStatusPassed                      = "passed"
	DoneStatusFailed                      = "failed"
	DoneStatusIncomplete                  = "incomplete"
	CaseIncomplete          CaseCondition = "incomplete"
	InvestigationIncomplete               = "incomplete"
)
