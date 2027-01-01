package actions

import (
	"encoding/json"
	"fmt"

	"github.com/idristarwala/agent-factory/internal/governance"
	"github.com/idristarwala/agent-factory/internal/lessons"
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
func actionAmount(content map[string]any) float64 {
	if content == nil {
		return 0
	}
	for _, key := range []string{"amount", "value", "cost"} {
		if v, ok := content[key]; ok {
			if n := asFloat(v); n != 0 {
				return n
			}
			if s, ok := v.(string); ok {
				var n float64
				_, _ = fmt.Sscanf(s, "%f", &n)
				if n != 0 {
					return n
				}
			}
		}
	}
	return 0
}
func hasAuthority(person model.Person, domain model.Domain, action string) bool {
	return governance.HasAuthority(person, domain, action)
}
func numericValue(v any) (float64, bool) {
	switch t := v.(type) {
	case float64:
		return t, true
	case float32:
		return float64(t), true
	case int:
		return float64(t), true
	case int64:
		return float64(t), true
	case json.Number:
		f, err := t.Float64()
		return f, err == nil
	default:
		var f float64
		_, err := fmt.Sscan(fmt.Sprint(v), &f)
		return f, err == nil
	}
}
func scalarEqual(a, b any) bool {
	if af, aok := numericValue(a); aok {
		if bf, bok := numericValue(b); bok {
			return af == bf
		}
	}
	return fmt.Sprint(a) == fmt.Sprint(b)
}
func outcomeAutonomyOn(d model.Domain) bool { return lessons.OutcomeAutonomyOn(d) }

func cloneMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
