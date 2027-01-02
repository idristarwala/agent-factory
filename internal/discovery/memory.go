package discovery

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

const (
	// MemoryValidated is a finding that passed verification.
	MemoryValidated = "validated"
	// MemoryQuirk is a known benign pattern, such as a recurring holiday spike.
	MemoryQuirk = "quirk"
	// MemoryFailed is a hypothesis that verification rejected.
	MemoryFailed = "failed"
	// MemorySourceCode is a claim the engine verified from the records.
	MemorySourceCode = "code"
	// MemorySourceLLM is model synthesis that code has not verified.
	MemorySourceLLM = "llm"
)

// MemoryEntry is one cross-run discovery memory record.
// Holdout answers are never stored. Provenance names the run and evidence hash.
type MemoryEntry struct {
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

// HypothesisTrace is one structured per-hypothesis observability record,
// aligned with the run debugger fields: cost, tokens, latency, queries, verdict.
type HypothesisTrace struct {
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
	// CostUSD and Tokens are this turn's spend, divided across the ideas from that turn.
	CostUSD   float64  `json:"cost_usd"`
	Tokens    int      `json:"tokens"`
	LatencyMS int64    `json:"latency_ms"`
	Queries   []string `json:"queries,omitempty"`
	Verdict   string   `json:"verdict"`
	CreatedAt string   `json:"created_at,omitempty"`
}

// MemoryFingerprint identifies one remembered slice without storing answers.
func MemoryFingerprint(kind, mechanism, measure string, slice map[string]any) string {
	raw, _ := json.Marshal(map[string]any{
		"kind": kind, "mechanism": mechanism, "measure": measure, "slice": slice,
	})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// EvidenceHash is a provenance digest of the statement and slice. It does not
// include holdout rows or answers.
func EvidenceHash(statement string, slice map[string]any, mechanism, measure string) string {
	raw, _ := json.Marshal(map[string]any{
		"statement": statement, "slice": slice, "mechanism": mechanism, "measure": measure,
	})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// MemoryMaps is the prompt view of earlier-run memory. It omits holdout data.
func MemoryMaps(entries []MemoryEntry) []map[string]any {
	out := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		out = append(out, map[string]any{
			"kind": entry.Kind, "source": entry.Source, "statement": entry.Statement, "slice": entry.Slice,
			"mechanism": entry.Mechanism, "measure": entry.Measure,
			"investigation_id": entry.InvestigationID, "evidence_hash": entry.EvidenceHash,
		})
	}
	return out
}

// RefuseUnverifiedMemory reports why an agent write cannot be stored.
func RefuseUnverifiedMemory(entry MemoryEntry) error {
	kind := strings.TrimSpace(entry.Kind)
	switch kind {
	case MemoryValidated, MemoryQuirk, MemoryFailed:
	default:
		return fmt.Errorf("discovery memory kind must be validated, quirk, or failed")
	}
	if kind == MemoryValidated && !entry.Verified {
		return fmt.Errorf("validated discovery memory requires verification")
	}
	if kind == MemoryQuirk && !entry.Verified {
		return fmt.Errorf("quirk discovery memory requires verification")
	}
	if entry.Source == MemorySourceCode && !entry.Verified {
		return fmt.Errorf("code-verified discovery memory requires verification")
	}
	if kind == MemoryValidated && entry.Source == MemorySourceLLM {
		return fmt.Errorf("LLM synthesis cannot be stored as a validated finding")
	}
	return nil
}

// SplitMemory separates code-verified claims from LLM synthesis.
func SplitMemory(entries []MemoryEntry) (verified, synthesis []MemoryEntry) {
	for _, entry := range entries {
		if entry.Source == MemorySourceLLM || (!entry.Verified && entry.Kind != MemoryValidated) {
			synthesis = append(synthesis, entry)
			continue
		}
		verified = append(verified, entry)
	}
	return verified, synthesis
}

// ClassifyMemoryKind maps a verification verdict onto a memory bucket.
// A supported seasonal finding that the question treats as expected is a quirk.
func ClassifyMemoryKind(status, mechanism, question string) string {
	status = strings.ToLower(strings.TrimSpace(status))
	mechanism = strings.ToLower(strings.TrimSpace(mechanism))
	question = strings.ToLower(question)
	if status == "supported" || status == "validated" || status == "confirmed" {
		if isBenignQuirk(mechanism, question) {
			return MemoryQuirk
		}
		return MemoryValidated
	}
	return MemoryFailed
}

func isBenignQuirk(mechanism, question string) bool {
	if mechanism != "seasonality_break" && mechanism != "seasonality" && !strings.Contains(mechanism, "holiday") {
		return false
	}
	return strings.Contains(question, "holiday") || strings.Contains(question, "season") || strings.Contains(question, "quirk")
}
