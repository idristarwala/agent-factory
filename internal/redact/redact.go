package redact

import (
	"encoding/json"
	"regexp"
	"strings"
)

var secretKeys = []string{
	"password", "secret", "token", "api_key", "apikey",
	"credential", "credentials", "authorization", "private_key",
}

var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`MARKED_SECRET_[A-Za-z0-9_]+`),
	regexp.MustCompile(`(?i)(api[_-]?key|secret|token|password)\s*[:=]\s*\S+`),
}

func looksSecretKey(key string) bool {
	lowered := strings.ReplaceAll(strings.ToLower(key), "-", "_")
	if strings.HasSuffix(lowered, "_tokens") || lowered == "usage" {
		return false
	}
	for _, part := range secretKeys {
		if lowered == part || strings.Contains(lowered, part) {
			return true
		}
	}
	return false
}

func Text(text string) string {
	out := text
	for _, p := range secretPatterns {
		out = p.ReplaceAllString(out, "[redacted]")
	}
	return out
}

func Value(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, item := range t {
			if looksSecretKey(k) {
				out[k] = "[redacted]"
			} else {
				out[k] = Value(item)
			}
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = Value(item)
		}
		return out
	case string:
		return Text(t)
	default:
		return v
	}
}

func ContainsSecret(v any, marker string) bool {
	blob := stringify(v)
	if marker != "" && strings.Contains(blob, marker) {
		return true
	}
	for _, p := range secretPatterns {
		if p.MatchString(blob) {
			return true
		}
	}
	return false
}

func stringify(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case nil:
		return ""
	default:
		b, err := json.Marshal(t)
		if err != nil {
			return ""
		}
		return string(b)
	}
}
