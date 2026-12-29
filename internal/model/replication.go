package model

// ReplicationPolicy configures the worst-of-N promotion gate.
type ReplicationPolicy struct {
	N         int     `json:"n,omitempty" yaml:"n"`
	Threshold float64 `json:"threshold,omitempty" yaml:"threshold"`
	CostUSD   float64 `json:"cost_usd,omitempty" yaml:"cost_usd"`
}

// ReplicationRun is one fresh replication attempt.
type ReplicationRun struct {
	Index     int     `json:"index"`
	Seed      int64   `json:"seed"`
	SessionID string  `json:"session_id"`
	Score     float64 `json:"score"`
	Passed    bool    `json:"passed"`
	Error     string  `json:"error,omitempty"`
	DoneOK    bool    `json:"done_ok"`
}

// ReplicationGate is the durable worst-of-N record for one candidate.
type ReplicationGate struct {
	ID              string           `json:"id"`
	TenantID        string           `json:"tenant_id,omitempty"`
	DomainID        string           `json:"domain_id"`
	SubjectKind     string           `json:"subject_kind"`
	SubjectID       string           `json:"subject_id"`
	N               int              `json:"n"`
	Threshold       float64          `json:"threshold"`
	Runs            []ReplicationRun `json:"runs"`
	Worst           float64          `json:"worst"`
	Mean            float64          `json:"mean"`
	Passed          bool             `json:"passed"`
	Reason          string           `json:"reason,omitempty"`
	BudgetExhausted bool             `json:"budget_exhausted,omitempty"`
	HypothesisID    string           `json:"hypothesis_id,omitempty"`
	CreatedAt       string           `json:"created_at"`
}

// EvaluatorFile is one hashed evaluator artifact.
type EvaluatorFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

// EvaluatorLock is the hash-locked evaluator manifest for one run.
type EvaluatorLock struct {
	ID        string          `json:"id"`
	TenantID  string          `json:"tenant_id,omitempty"`
	RunKind   string          `json:"run_kind"`
	RunID     string          `json:"run_id"`
	DomainID  string          `json:"domain_id,omitempty"`
	Hash      string          `json:"hash"`
	Files     []EvaluatorFile `json:"files"`
	Status    string          `json:"status"`
	Changed   []string        `json:"changed,omitempty"`
	CreatedAt string          `json:"created_at"`
	CheckedAt string          `json:"checked_at,omitempty"`
}
