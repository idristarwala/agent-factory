package model

// Trust-ladder tiers for built-in, MCP, and HTTP tools.
const (
	ToolTierAllowed = "allowed"
	ToolTierNotYet  = "not_yet"
	ToolTierNever   = "never"

	SecretPolicyBlock = "block"
	SecretPolicyFlag  = "flag"

	DestructivePolicyAllow     = "allow"
	DestructivePolicyDeny      = "deny"
	DestructivePolicyArbitrate = "arbitrate"
	DestructivePolicyApprove   = "approve"

	NotYetDispatchAllow = "allow"
	NotYetDispatchDeny  = "deny"
)

// TrustLadderConfig is the domain-declared tool permission ladder.
type TrustLadderConfig struct {
	Enabled               bool              `json:"enabled,omitempty" yaml:"enabled"`
	DefaultTier           string            `json:"default_tier,omitempty" yaml:"default_tier"`
	PromoteAfterSuccesses int               `json:"promote_after_successes,omitempty" yaml:"promote_after_successes"`
	MaxFailures           int               `json:"max_failures,omitempty" yaml:"max_failures"`
	SecretPolicy          string            `json:"secret_policy,omitempty" yaml:"secret_policy"`
	DestructivePolicy     string            `json:"destructive_policy,omitempty" yaml:"destructive_policy"`
	NotYetDispatch        string            `json:"not_yet_dispatch,omitempty" yaml:"not_yet_dispatch"`
	Tools                 map[string]string `json:"tools,omitempty" yaml:"tools"`
	Never                 []string          `json:"never,omitempty" yaml:"never"`
	DestructiveActions    []string          `json:"destructive_actions,omitempty" yaml:"destructive_actions"`
}

// Arbiter destructive-action verdicts. Only an explicit approve lets the action proceed.
const (
	ArbiterVerdictApprove = "approve"
	ArbiterVerdictReject  = "reject"
)

// ArbiterPolicyAnswer marks a receipt about a proposed answer.
const ArbiterPolicyAnswer = "settle_answer"

// ArbiterReceipt is the durable record of one decision by the arbiter.
type ArbiterReceipt struct {
	ID         string  `json:"id"`
	CaseID     string  `json:"case_id"`
	DomainID   string  `json:"domain_id"`
	Subject    string  `json:"subject"`
	Policy     string  `json:"policy"`
	Verdict    string  `json:"verdict"`
	Reason     string  `json:"reason"`
	Confidence float64 `json:"confidence"`
	Approved   bool    `json:"approved"`
	// Decided is set when the arbiter gave a verdict. Without it the receipt
	// refuses because the arbiter could not be asked or could not be read.
	Decided    bool           `json:"decided,omitempty"`
	Provider   string         `json:"provider,omitempty"`
	Model      string         `json:"model,omitempty"`
	CostUSD    float64        `json:"cost_usd"`
	Usage      map[string]any `json:"usage,omitempty"`
	Source     string         `json:"source"`
	ToolCallID string         `json:"tool_call_id,omitempty"`
	DeferredID string         `json:"deferred_id,omitempty"`
	CreatedAt  string         `json:"created_at"`
}

// ToolTrustRecord is the per-agent, per-domain track record for one tool.
type ToolTrustRecord struct {
	ID             string `json:"id"`
	DomainID       string `json:"domain_id"`
	AgentID        string `json:"agent_id"`
	ToolName       string `json:"tool_name"`
	Tier           string `json:"tier"`
	Successes      int    `json:"successes"`
	Failures       int    `json:"failures"`
	Violations     int    `json:"violations"`
	SecretFindings int    `json:"secret_findings"`
	UpdatedAt      string `json:"updated_at"`
}

// ToolTierChange records one promotion or demotion.
type ToolTierChange struct {
	ID        string `json:"id"`
	DomainID  string `json:"domain_id"`
	AgentID   string `json:"agent_id"`
	ToolName  string `json:"tool_name"`
	FromTier  string `json:"from_tier"`
	ToTier    string `json:"to_tier"`
	Reason    string `json:"reason"`
	CreatedAt string `json:"created_at"`
}

// SecretFinding is one scanned secret with a redacted excerpt.
type SecretFinding struct {
	Kind    string `json:"kind"`
	Path    string `json:"path,omitempty"`
	Excerpt string `json:"excerpt"`
}

// CriticConfig controls the fresh-context adversarial critic.
type CriticConfig struct {
	Enabled           bool     `json:"enabled,omitempty" yaml:"enabled"`
	CostThresholdUSD  float64  `json:"cost_threshold_usd,omitempty" yaml:"cost_threshold_usd"`
	IrreversibleVerbs []string `json:"irreversible_verbs,omitempty" yaml:"irreversible_verbs"`
}

// CriticSource cites the record, document, event, or tool result behind a fact.
type CriticSource struct {
	Kind string `json:"kind"`
	Ref  string `json:"ref"`
}

// CriticObjection is one labeled argument against a proposed action.
type CriticObjection struct {
	ID     string        `json:"id,omitempty"`
	Claim  string        `json:"claim"`
	Label  string        `json:"label"`
	Source *CriticSource `json:"source,omitempty"`
	// Quote is the value the critic read at Source. It is compared with the record.
	Quote    any     `json:"quote,omitempty"`
	Damage   float64 `json:"damage,omitempty"`
	Guess    bool    `json:"guess,omitempty"`
	Verified *bool   `json:"verified,omitempty"`
}

// CriticContext is the isolated input given to the critic. It never includes
// planner conversation, reasoning, or prior conclusions.
type CriticContext struct {
	Plan           string         `json:"plan"`
	ProposedAction map[string]any `json:"proposed_action"`
	EvidenceRefs   []string       `json:"evidence_refs"`
	CaseID         string         `json:"case_id,omitempty"`
	ActionID       string         `json:"action_id,omitempty"`
	ToolName       string         `json:"tool_name,omitempty"`
}

// CriticFixture injects a deterministic critic for offline tests.
type CriticFixture struct {
	Objections []CriticObjection `json:"objections"`
}

// CriticReview is the persisted critic result for one costly or irreversible action.
type CriticReview struct {
	ID       string `json:"id"`
	CaseID   string `json:"case_id"`
	DomainID string `json:"domain_id"`
	ActionID string `json:"action_id,omitempty"`
	ToolName string `json:"tool_name,omitempty"`
	// ActionHash covers the exact action and arguments. An approval holds only for them.
	ActionHash string `json:"action_hash,omitempty"`
	// Source is model, fixture, offline, or fail_closed.
	Source             string            `json:"source,omitempty"`
	Model              string            `json:"model,omitempty"`
	Trigger            string            `json:"trigger"`
	Context            CriticContext     `json:"context"`
	Objections         []CriticObjection `json:"objections"`
	MostDamagingFact   *CriticObjection  `json:"most_damaging_fact,omitempty"`
	VerificationOK     bool              `json:"verification_ok"`
	VerificationDetail string            `json:"verification_detail,omitempty"`
	StandingObjection  bool              `json:"standing_objection"`
	Decision           string            `json:"decision"`
	GovernanceMode     string            `json:"governance_mode"`
	Approved           bool              `json:"approved,omitempty"`
	ApprovedBy         string            `json:"approved_by,omitempty"`
	CreatedAt          string            `json:"created_at"`
}

const (
	CriticLabelFact  = "fact"
	CriticLabelGuess = "guess"

	CriticDecisionAllow   = "allow"
	CriticDecisionBlock   = "block"
	CriticDecisionApprove = "approve"
)
