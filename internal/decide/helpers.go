package decide

import (
	"fmt"

	"github.com/idristarwala/agent-factory/internal/governance"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

func decode[T any](raw map[string]any) (T, error) { return store.Decode[T](raw) }

func first(v, fallback string) string {
	if v == "" || v == "<nil>" {
		return fallback
	}
	return v
}

func contains(list []string, item string) bool {
	for _, s := range list {
		if s == item {
			return true
		}
	}
	return false
}

func asFloat(v any) float64 {
	switch t := v.(type) {
	case float64:
		return t
	case float32:
		return float64(t)
	case int:
		return float64(t)
	case int64:
		return float64(t)
	default:
		return 0
	}
}

func stringSlice(v any) []string {
	switch t := v.(type) {
	case []string:
		return t
	case []any:
		out := make([]string, 0, len(t))
		for _, item := range t {
			out = append(out, fmt.Sprint(item))
		}
		return out
	default:
		return nil
	}
}

func hasAuthority(person model.Person, domain model.Domain, action string) bool {
	return governance.HasAuthority(person, domain, action)
}

func speakerAuthority(person model.Person) string {
	best := ""
	bestRank := -1
	for _, authority := range person.Authorities {
		rank := authorityRank(authority)
		if rank > bestRank {
			best = authority
			bestRank = rank
		}
	}
	if best == "" && len(person.Authorities) > 0 {
		return person.Authorities[0]
	}
	return best
}

func authorityRank(authority string) int {
	switch authority {
	case "owner", "policy":
		return 3
	case "expert":
		return 2
	case "clerk":
		return 1
	default:
		return 0
	}
}
