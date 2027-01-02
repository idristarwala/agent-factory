package observe

import (
	"context"
	"sort"
	"unicode/utf8"

	"github.com/idristarwala/agent-factory/internal/governance"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/steward"
	"github.com/idristarwala/agent-factory/internal/store"
)

// InlineEvidence is one named fact attached to a past case.
type InlineEvidence = steward.Evidence

// LabeledCase is one past case with a known answer.
type LabeledCase = steward.Case

func decode[T any](raw map[string]any) (T, error) { return store.Decode[T](raw) }

func first(v, fallback string) string {
	if v == "" || v == "<nil>" {
		return fallback
	}
	return v
}

func stringFromMap(in map[string]any, key string) string {
	if in == nil {
		return ""
	}
	v, ok := in[key]
	if !ok || v == nil {
		return ""
	}
	s, _ := v.(string)
	return s
}

// caseContext is the running step of the case, without its cancellation.
func (s *Service) caseContext(caseID string) context.Context {
	return obs.Detach(s.Host.CallContext(caseID))
}

func domainGovernanceMode(d model.Domain) string { return governance.DomainGovernanceMode(d) }

func clipRunes(text string, n int) string {
	if utf8.RuneCountInString(text) <= n {
		return text
	}
	return string([]rune(text)[:n])
}

func sortedKeys(row map[string]any) []string {
	keys := make([]string, 0, len(row))
	for key := range row {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
