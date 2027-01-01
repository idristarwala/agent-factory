package runtime

import (
	"encoding/json"

	"github.com/idristarwala/agent-factory/internal/model"
)

// DeferredPause is returned when a tool loop parks for a person, quorum, or webhook.
type DeferredPause struct {
	Request model.DeferredToolRequest
}

func (p DeferredPause) Error() string {
	return "deferred tool " + p.Request.ID
}

func IsDeferredPause(err error) (DeferredPause, bool) {
	if err == nil {
		return DeferredPause{}, false
	}
	pause, ok := err.(DeferredPause)
	return pause, ok
}

// ParseDeferredResult reports a deferred tool payload.
func ParseDeferredResult(result any) (map[string]any, bool) {
	switch v := result.(type) {
	case map[string]any:
		if deferred, _ := v["deferred"].(bool); deferred {
			return v, true
		}
		if _, ok := v["deferred_kind"]; ok {
			return v, true
		}
	case string:
		var parsed map[string]any
		if json.Unmarshal([]byte(v), &parsed) == nil {
			return ParseDeferredResult(parsed)
		}
	}
	return nil, false
}
