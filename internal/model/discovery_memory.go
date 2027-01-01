package model

// DiscoveryMemoryEntry is one persisted cross-run discovery memory row.
type DiscoveryMemoryEntry struct {
	ID              string         `json:"id"`
	DomainID        string         `json:"domain_id"`
	TenantID        string         `json:"tenant_id,omitempty"`
	Kind            string         `json:"kind"`
	Fingerprint     string         `json:"fingerprint"`
	Statement       string         `json:"statement,omitempty"`
	Slice           map[string]any `json:"slice,omitempty"`
	Mechanism       string         `json:"mechanism,omitempty"`
	Measure         string         `json:"measure,omitempty"`
	InvestigationID string         `json:"investigation_id,omitempty"`
	EvidenceHash    string         `json:"evidence_hash,omitempty"`
	Verified        bool           `json:"verified"`
	Source          string         `json:"source,omitempty"`
	Scope           string         `json:"scope,omitempty"`
	CreatedAt       string         `json:"created_at"`
}

// DiscoveryHypothesisTrace is one persisted per-hypothesis observability row.
type DiscoveryHypothesisTrace struct {
	ID              string         `json:"id"`
	DomainID        string         `json:"domain_id"`
	InvestigationID string         `json:"investigation_id,omitempty"`
	TenantID        string         `json:"tenant_id,omitempty"`
	Hypothesis      string         `json:"hypothesis"`
	Mechanism       string         `json:"mechanism,omitempty"`
	Measure         string         `json:"measure,omitempty"`
	Slice           map[string]any `json:"slice,omitempty"`
	Turn            int            `json:"turn,omitempty"`
	Partition       string         `json:"partition,omitempty"`
	CostUSD         float64        `json:"cost_usd"`
	Tokens          int            `json:"tokens"`
	LatencyMS       int64          `json:"latency_ms"`
	Queries         []string       `json:"queries,omitempty"`
	Verdict         string         `json:"verdict"`
	CreatedAt       string         `json:"created_at,omitempty"`
}
