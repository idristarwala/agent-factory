package governance

import (
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
)

func DomainGovernanceMode(d model.Domain) string {
	if mode := strings.TrimSpace(d.GovernanceMode); mode != "" {
		return mode
	}
	if mode := strings.TrimSpace(d.Memory.GovernanceMode); mode != "" {
		return mode
	}
	return model.GovernanceHybrid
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
