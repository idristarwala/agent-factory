package governance

import (
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
)

// DomainGovernanceMode reads the mode of a saved domain. Domains saved before
// autonomous became the default may have none, and they stay hybrid.
func DomainGovernanceMode(d model.Domain) string {
	if mode := strings.TrimSpace(d.GovernanceMode); mode != "" {
		return mode
	}
	if mode := strings.TrimSpace(d.Memory.GovernanceMode); mode != "" {
		return mode
	}
	return model.GovernanceHybrid
}

// NoAnswerCondition is where a case goes when its attempts ended without an
// answer. An autonomous domain has nobody to hand it to, so the case fails.
func NoAnswerCondition(d model.Domain) model.CaseCondition {
	if DomainGovernanceMode(d) == model.GovernanceAutonomous {
		return model.CaseFailed
	}
	return model.CaseWaitingForPerson
}

// NewDomainMode is the mode to save for a domain that is being defined. prev is
// the saved version of the domain, or nil for a new one.
//
// A new domain that sets no mode is autonomous, and a saved one keeps the mode it
// has. Neither is autonomous by default once the definition says when a person
// has to act: person_required and deferred_policy mean nothing without a person.
func NewDomainMode(d model.Domain, prev *model.Domain) string {
	if mode := strings.TrimSpace(d.GovernanceMode); mode != "" {
		return mode
	}
	if strings.TrimSpace(d.Memory.GovernanceMode) != "" {
		return ""
	}
	needsPerson := d.PersonRequired != nil || d.DeferredPolicy != (model.DeferredPolicy{})
	if needsPerson && (prev == nil || DomainGovernanceMode(*prev) == model.GovernanceAutonomous) {
		return model.GovernanceHybrid
	}
	if prev != nil {
		return prev.GovernanceMode
	}
	return model.GovernanceAutonomous
}

func DeferredFallback(d model.Domain) string {
	switch strings.TrimSpace(d.DeferredPolicy.Fallback) {
	case model.DeferredFallbackEscalate, model.DeferredFallbackAutoArbitrate:
		return strings.TrimSpace(d.DeferredPolicy.Fallback)
	default:
		return model.DeferredFallbackDeny
	}
}

func DeferredTimeout(d model.Domain) time.Duration {
	if d.DeferredPolicy.TimeoutSeconds > 0 {
		return time.Duration(d.DeferredPolicy.TimeoutSeconds) * time.Second
	}
	return 15 * time.Minute
}
