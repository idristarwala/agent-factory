package investigate

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/idristarwala/agent-factory/internal/redact"
)

const promptRowLimit = 50

var personalKeys = []string{"email", "phone", "ssn", "address", "customer_name", "full_name"}

// PromptResult shortens a tool result for the model and the stored transcript.
// At most 50 rows are kept, with the original row count and a note when more
// were left out. Secrets and personal fields are masked.
func PromptResult(value any) any {
	return maskPersonal(redact.Value(shorten(normalizeResult(value))))
}

func normalizeResult(value any) any {
	raw, err := json.Marshal(value)
	if err != nil {
		return value
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var decoded any
	if err := dec.Decode(&decoded); err != nil {
		return value
	}
	return exactNumbers(decoded)
}

func exactNumbers(value any) any {
	switch v := value.(type) {
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return n
		}
		f, err := v.Float64()
		if err != nil {
			return v.String()
		}
		return f
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			out[key] = exactNumbers(item)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = exactNumbers(item)
		}
		return out
	default:
		return value
	}
}

func shorten(value any) any {
	switch v := value.(type) {
	case map[string]any:
		out := map[string]any{}
		for key, item := range v {
			out[key] = shorten(item)
		}
		if rows, ok := v["rows"].([]any); ok && len(rows) > promptRowLimit {
			kept := make([]any, promptRowLimit)
			for i := 0; i < promptRowLimit; i++ {
				kept[i] = shorten(rows[i])
			}
			out["rows"] = kept
			out["row_count"] = len(rows)
			out["truncated"] = true
			out["warning"] = "only the first 50 rows are shown; the rest were left out"
		}
		return out
	case []any:
		if len(v) > promptRowLimit {
			kept := make([]any, promptRowLimit)
			for i := 0; i < promptRowLimit; i++ {
				kept[i] = shorten(v[i])
			}
			return map[string]any{
				"rows": kept, "row_count": len(v), "truncated": true,
				"warning": "only the first 50 rows are shown; the rest were left out",
			}
		}
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = shorten(item)
		}
		return out
	default:
		return value
	}
}

func maskPersonal(value any) any {
	switch v := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			if personalKey(key) && item != nil && strings.TrimSpace(fmtSprint(item)) != "" {
				out[key] = "[masked]"
				continue
			}
			out[key] = maskPersonal(item)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = maskPersonal(item)
		}
		return out
	default:
		return value
	}
}

func personalKey(key string) bool {
	lowered := strings.ToLower(strings.ReplaceAll(key, "-", "_"))
	for _, part := range personalKeys {
		if lowered == part || strings.Contains(lowered, part) {
			return true
		}
	}
	return false
}

func fmtSprint(value any) string {
	raw, err := json.Marshal(value)
	if err != nil {
		return ""
	}
	return string(raw)
}
