package model

// Wiki source kinds stored as immutable raw objects.
const (
	WikiSourceDocument   = "document"
	WikiSourceRecord     = "record"
	WikiSourceToolOutput = "tool_output"
	WikiSourceTranscript = "transcript"
)

// Wiki claim kinds that the citation validator extracts.
const (
	WikiClaimNumber = "number"
	WikiClaimDate   = "date"
	WikiClaimName   = "name"
)

// Wiki lint finding reasons.
const (
	WikiLintUncited   = "uncited"
	WikiLintMismatch  = "mismatch"
	WikiLintMissing   = "missing_source"
	WikiLintQuoteMiss = "quote_not_in_source"
)

// Wiki page publication states.
const (
	WikiPagePublished     = "published"
	WikiPagePendingReview = "pending_review"
	WikiPageFlagged       = "flagged"
)

// WikiSource is an immutable, content-hashed raw object.
type WikiSource struct {
	ID          string `json:"id"`
	TenantID    string `json:"tenant_id,omitempty"`
	DomainID    string `json:"domain_id"`
	Kind        string `json:"kind"`
	Title       string `json:"title,omitempty"`
	Content     string `json:"content"`
	ContentHash string `json:"content_hash"`
	CreatedBy   string `json:"created_by,omitempty"`
	CreatedAt   string `json:"created_at"`
}

// WikiCitation binds one wiki claim to a raw source quote or location.
type WikiCitation struct {
	SourceID string `json:"source_id"`
	Quote    string `json:"quote,omitempty"`
	Location string `json:"location,omitempty"`
	Claim    string `json:"claim,omitempty"`
	Kind     string `json:"kind,omitempty"`
}

// WikiPage is a cited summary over immutable raw sources.
type WikiPage struct {
	ID             string         `json:"id"`
	TenantID       string         `json:"tenant_id,omitempty"`
	DomainID       string         `json:"domain_id"`
	Path           string         `json:"path"`
	Title          string         `json:"title"`
	Body           string         `json:"body"`
	Citations      []WikiCitation `json:"citations,omitempty"`
	Status         string         `json:"status"`
	GovernanceMode string         `json:"governance_mode,omitempty"`
	LintStatus     string         `json:"lint_status,omitempty"`
	CreatedBy      string         `json:"created_by,omitempty"`
	UpdatedBy      string         `json:"updated_by,omitempty"`
	CreatedAt      string         `json:"created_at"`
	UpdatedAt      string         `json:"updated_at"`
}

// WikiClaim is one extracted number, date, or name.
type WikiClaim struct {
	Kind  string `json:"kind"`
	Text  string `json:"text"`
	Line  int    `json:"line"`
	Start int    `json:"start"`
	End   int    `json:"end"`
}

// WikiLintFinding is one uncited or mismatched claim.
type WikiLintFinding struct {
	Kind     string `json:"kind"`
	Claim    string `json:"claim"`
	Reason   string `json:"reason"`
	Line     int    `json:"line,omitempty"`
	SourceID string `json:"source_id,omitempty"`
	Quote    string `json:"quote,omitempty"`
	Detail   string `json:"detail,omitempty"`
}

// WikiLintResult is the persisted validator output for one page.
type WikiLintResult struct {
	ID        string            `json:"id"`
	TenantID  string            `json:"tenant_id,omitempty"`
	DomainID  string            `json:"domain_id"`
	PageID    string            `json:"page_id"`
	Status    string            `json:"status"`
	Findings  []WikiLintFinding `json:"findings"`
	Claims    []WikiClaim       `json:"claims,omitempty"`
	CreatedAt string            `json:"created_at"`
}

// WikiAnswer is a navigation answer that pulled cited raw sources.
type WikiAnswer struct {
	DomainID      string            `json:"domain_id"`
	PageIDs       []string          `json:"page_ids"`
	Text          string            `json:"text"`
	Unverified    bool              `json:"unverified"`
	FlaggedClaims []WikiLintFinding `json:"flagged_claims,omitempty"`
	Sources       []WikiSource      `json:"sources,omitempty"`
	Lint          []WikiLintResult  `json:"lint,omitempty"`
}
