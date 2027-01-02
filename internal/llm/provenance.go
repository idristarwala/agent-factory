// Package llm holds typed context parts with source and authority provenance.
package llm

import (
	"fmt"
	"strings"
)

const (
	AuthorityOperator = "operator"
	AuthorityUser     = "user"
	AuthorityNone     = "none"
)

const (
	SourceDomainPolicy = "domain_policy"
	SourceSkill        = "skill"
	SourceUser         = "user"
	SourceOperator     = "operator"
	SourceMemory       = "memory"
	SourceEvidence     = "evidence"
	SourceAssistant    = "assistant"
	SourceTool         = "tool"
	SourcePeerAgent    = "peer_agent"
)

// Part is one prompt, message, or tool-result segment.
type Part struct {
	Role      string `json:"role,omitempty"`
	Content   string `json:"content,omitempty"`
	Source    string `json:"source"`
	Authority string `json:"authority"`
}

// Window is the run-level context assembled for one model call.
type Window struct {
	Parts        []Part   `json:"parts"`
	Tainted      bool     `json:"tainted"`
	TaintSources []string `json:"taint_sources,omitempty"`
}

// Canonical returns one of the three known authorities. Anything it does not
// recognize, including an empty string, is AuthorityNone.
func Canonical(authority string) string {
	authority = strings.ToLower(strings.TrimSpace(authority))
	if !ValidAuthority(authority) {
		return AuthorityNone
	}
	return authority
}

func Rank(authority string) int {
	switch Canonical(authority) {
	case AuthorityOperator:
		return 3
	case AuthorityUser:
		return 2
	default:
		return 1
	}
}

func Cap(authority, ceiling string) string {
	if Rank(authority) > Rank(ceiling) {
		return Canonical(ceiling)
	}
	return Canonical(authority)
}

func ValidAuthority(authority string) bool {
	switch authority {
	case AuthorityOperator, AuthorityUser, AuthorityNone:
		return true
	default:
		return false
	}
}

// PromoteToSystem refuses any segment whose authority is below operator.
func PromoteToSystem(part Part) (Part, error) {
	if Rank(part.Authority) < Rank(AuthorityOperator) {
		return Part{}, fmt.Errorf("authority %s cannot enter system instructions", part.Authority)
	}
	part.Role = "system"
	part.Authority = AuthorityOperator
	return part, nil
}

func (w *Window) Add(part Part) {
	part.Authority = Canonical(part.Authority)
	if part.Source == "" {
		part.Source = SourceEvidence
	}
	w.Parts = append(w.Parts, part)
	if part.Authority == AuthorityNone {
		w.Tainted = true
		if !contains(w.TaintSources, part.Source) {
			w.TaintSources = append(w.TaintSources, part.Source)
		}
	}
}

func (w Window) SystemText() (string, error) {
	var parts []string
	for _, part := range w.Parts {
		if part.Role != "system" {
			continue
		}
		promoted, err := PromoteToSystem(part)
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(promoted.Content) != "" {
			parts = append(parts, promoted.Content)
		}
	}
	return strings.Join(parts, "\n\n"), nil
}

func (w Window) Provenance() []map[string]any {
	out := make([]map[string]any, 0, len(w.Parts))
	for _, part := range w.Parts {
		authority := Canonical(part.Authority)
		out = append(out, map[string]any{
			"role": part.Role, "source": part.Source, "authority": authority,
			"tainted": authority == AuthorityNone,
		})
	}
	return out
}

func SkillAuthority(operatorLoaded bool) string {
	if operatorLoaded {
		return AuthorityOperator
	}
	return AuthorityUser
}

func EvidenceAuthority(source string) string {
	if source == "inline" || source == "operator" {
		return AuthorityUser
	}
	return AuthorityNone
}

func contains(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}
