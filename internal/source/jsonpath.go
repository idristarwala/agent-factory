package source

import (
	"fmt"
	"strconv"
	"strings"
)

// ExtractJSONPath reads a small JSONPath subset: $, $.a.b, $.a[0], $.a[*].
func ExtractJSONPath(doc any, path string) (any, bool) {
	path = strings.TrimSpace(path)
	if path == "" || path == "$" {
		return doc, doc != nil
	}
	if !strings.HasPrefix(path, "$") {
		path = "$." + strings.TrimPrefix(path, ".")
	}
	rest := strings.TrimPrefix(path, "$")
	rest = strings.TrimPrefix(rest, ".")
	if rest == "" {
		return doc, doc != nil
	}
	tokens, err := tokenizeJSONPath(rest)
	if err != nil {
		return nil, false
	}
	current := doc
	for _, token := range tokens {
		next, ok := walkJSON(current, token)
		if !ok {
			return nil, false
		}
		current = next
	}
	return current, true
}

func tokenizeJSONPath(path string) ([]string, error) {
	var tokens []string
	var buf strings.Builder
	for i := 0; i < len(path); i++ {
		switch path[i] {
		case '.':
			if buf.Len() > 0 {
				tokens = append(tokens, buf.String())
				buf.Reset()
			}
		case '[':
			if buf.Len() > 0 {
				tokens = append(tokens, buf.String())
				buf.Reset()
			}
			end := strings.IndexByte(path[i:], ']')
			if end < 0 {
				return nil, fmt.Errorf("unclosed jsonpath index")
			}
			tokens = append(tokens, path[i:i+end+1])
			i += end
		default:
			buf.WriteByte(path[i])
		}
	}
	if buf.Len() > 0 {
		tokens = append(tokens, buf.String())
	}
	return tokens, nil
}

func walkJSON(current any, token string) (any, bool) {
	if strings.HasPrefix(token, "[") && strings.HasSuffix(token, "]") {
		inner := strings.TrimSuffix(strings.TrimPrefix(token, "["), "]")
		if inner == "*" {
			items, ok := current.([]any)
			if !ok {
				return nil, false
			}
			return items, true
		}
		idx, err := strconv.Atoi(inner)
		if err != nil {
			return nil, false
		}
		items, ok := current.([]any)
		if !ok || idx < 0 || idx >= len(items) {
			return nil, false
		}
		return items[idx], true
	}
	switch node := current.(type) {
	case map[string]any:
		v, ok := node[token]
		return v, ok
	case []any:
		if idx, err := strconv.Atoi(token); err == nil {
			if idx < 0 || idx >= len(node) {
				return nil, false
			}
			return node[idx], true
		}
	}
	return nil, false
}

func matchesSchema(value any, schema map[string]any) bool {
	if len(schema) == 0 {
		return true
	}
	want, _ := schema["type"].(string)
	if want == "" {
		return true
	}
	switch want {
	case "object":
		_, ok := value.(map[string]any)
		return ok
	case "array":
		_, ok := value.([]any)
		return ok
	case "string":
		_, ok := value.(string)
		return ok
	case "number":
		switch value.(type) {
		case float64, float32, int, int64:
			return true
		default:
			return false
		}
	case "boolean":
		_, ok := value.(bool)
		return ok
	default:
		return true
	}
}
