package model

// Taint levels of a message between agents, from least to most suspect. An agent
// that reads a message passes at least its level on.
const (
	TaintClean     = "clean"
	TaintUntrusted = "untrusted_data_read"
	TaintSuspected = "injection_suspected"
)

// Kinds of message authors. They decide how far the message may direct a reader.
const (
	AuthorAgent = "agent"
	// AuthorCoordinator leads a team, so it may use every tool of its domain.
	AuthorCoordinator = "coordinator"
	// AuthorPerson is a registered person whose authority was checked.
	AuthorPerson = "person"
	// AuthorUnverified is a message without a valid signature.
	AuthorUnverified = "unverified"
)

// Provenance says where a message came from. Go code stamps it when the message is
// published, so nothing that a model writes can set or change it.
type Provenance struct {
	AuthorAgentID string `json:"author_agent_id"`
	AuthorRole    string `json:"author_role,omitempty"`
	AuthorKind    string `json:"author_kind"`
	TenantID      string `json:"tenant_id"`
	ModelID       string `json:"model_id,omitempty"`
	TaintLevel    string `json:"taint_level"`
	// TaintSources names the tools and streams that the taint came from.
	TaintSources []string `json:"taint_sources,omitempty"`
	// Tools are the tools the author could use when it wrote the message. Whoever
	// it asks gets no other ones for the answer.
	Tools            []string `json:"tools,omitempty"`
	EvidenceRefs     []string `json:"evidence_refs,omitempty"`
	ParentMessageIDs []string `json:"parent_message_ids,omitempty"`
	CreatedAt        string   `json:"created_at"`
}

func taintRank(level string) int {
	switch level {
	case TaintClean:
		return 0
	case TaintSuspected:
		return 2
	}
	// An unknown level is not clean.
	return 1
}

// MaxTaint returns the most suspect of the levels, or clean when there are none.
func MaxTaint(levels ...string) string {
	worst := 0
	for _, level := range levels {
		worst = max(worst, taintRank(level))
	}
	return []string{TaintClean, TaintUntrusted, TaintSuspected}[worst]
}

// AgentCard tells other agents of the tenant what an agent does and how to reach it.
type AgentCard struct {
	AgentID      string            `json:"agent_id"`
	TenantID     string            `json:"tenant_id"`
	DomainID     string            `json:"domain_id"`
	Role         string            `json:"role"`
	Description  string            `json:"description"`
	Capabilities AgentCapabilities `json:"capabilities"`
	// AcceptsMessageKinds are the kinds of messages the agent acts on.
	AcceptsMessageKinds []string `json:"accepts_message_kinds"`
	GovernanceMode      string   `json:"governance_mode"`
	// AuthorityCeiling is the most the agent may do: propose, review or decide.
	AuthorityCeiling string   `json:"authority_ceiling"`
	SubscribedTopics []string `json:"subscribed_topics"`
	Inbox            string   `json:"inbox"`
}

// AgentCapabilities is what an agent knows and may use.
type AgentCapabilities struct {
	Tags       []string `json:"tags"`
	Tools      []string `json:"tools"`
	DataScopes []string `json:"data_scopes"`
}

// Authority ceilings of agents.
const (
	CeilingPropose = "propose"
	CeilingReview  = "review"
	CeilingDecide  = "decide"
)

// AgentQuery selects agent cards. Empty fields match every card.
type AgentQuery struct {
	Capability string
	DomainID   string
	Topic      string
	Role       string
}
