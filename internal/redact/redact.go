package redact

import (
	"bytes"
	"encoding/json"
	"reflect"
	"regexp"
	"strings"
	"sync/atomic"
)

var onRedaction atomic.Pointer[func()]

// OnRedaction sets what runs each time a secret is removed. internal/obs counts
// them with it. This package stays free of that import, because obs redacts its
// own spans.
func OnRedaction(fn func()) { onRedaction.Store(&fn) }

func count() {
	if fn := onRedaction.Load(); fn != nil {
		(*fn)()
	}
}

var secretKeys = []string{
	"password", "secret", "token", "api_key", "apikey",
	"credential", "credentials", "authorization", "private_key",
}

var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`MARKED_SECRET_[A-Za-z0-9_]+`),
	regexp.MustCompile(`(?i)["']?(api[_-]?key|secret|token|password|authorization|private[_-]?key)["']?\s*[:=]\s*["']?[^\s"',}]+`),
	regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._\-+=/]+`),
	regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_\-]+`),
	regexp.MustCompile(`\bsk-[A-Za-z0-9_\-]{8,}`),
	regexp.MustCompile(`\bAIza[0-9A-Za-z_\-]{8,}`),
	regexp.MustCompile(`\bghp_[A-Za-z0-9]{8,}`),
	regexp.MustCompile(`\bAKIA[0-9A-Z]{8,}`),
	regexp.MustCompile(`(?i)([a-z0-9+.-]+://[^/\s:]+:)([^@/\s]+)(@)`),
	regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]+-----.*?-----END [A-Z0-9 ]+-----`),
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
		if p.NumSubexp() == 3 {
			out = p.ReplaceAllString(out, `${1}[redacted]${3}`)
			continue
		}
		out = p.ReplaceAllString(out, "[redacted]")
	}
	out = redactRegistered(out)
	if out != text {
		count()
	}
	return out
}

func Value(v any) any {
	return redactValue(normalize(v))
}

func normalize(v any) any {
	switch v.(type) {
	case nil, string, map[string]any, []any:
		return restoreNumbers(v)
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return v
	}
	decoded, err := DecodeJSON(raw)
	if err != nil {
		return v
	}
	return decoded
}

// DecodeJSON unmarshals JSON while keeping whole numbers exact.
func DecodeJSON(raw []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var decoded any
	if err := dec.Decode(&decoded); err != nil {
		return nil, err
	}
	return restoreNumbers(decoded), nil
}

func restoreNumbers(v any) any {
	switch t := v.(type) {
	case json.Number:
		if i, err := t.Int64(); err == nil {
			return i
		}
		if f, err := t.Float64(); err == nil {
			return f
		}
		return t.String()
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, item := range t {
			out[k] = restoreNumbers(item)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = restoreNumbers(item)
		}
		return out
	default:
		return v
	}
}

func redactValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, item := range t {
			if looksSecretKey(k) && !emptyValue(item) {
				if item != any("[redacted]") {
					count()
				}
				out[k] = "[redacted]"
			} else {
				out[k] = redactValue(item)
			}
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = redactValue(item)
		}
		return out
	case string:
		return Text(t)
	default:
		return v
	}
}

func emptyValue(v any) bool {
	if v == nil {
		return true
	}
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t) == ""
	case []any:
		return len(t) == 0
	case map[string]any:
		return len(t) == 0
	}
	return false
}

func ContainsSecret(v any, marker string) bool {
	if marker != "" && strings.Contains(stringify(v), marker) {
		return true
	}
	return containsSecret(normalize(v))
}

func containsSecret(v any) bool {
	switch t := v.(type) {
	case map[string]any:
		for k, item := range t {
			if looksSecretKey(k) && !emptyValue(item) {
				return true
			}
			if containsSecret(item) {
				return true
			}
		}
		return false
	case []any:
		for _, item := range t {
			if containsSecret(item) {
				return true
			}
		}
		return false
	case string:
		for _, p := range secretPatterns {
			if p.MatchString(t) {
				return true
			}
		}
		return false
	default:
		if v == nil {
			return false
		}
		rv := reflect.ValueOf(v)
		switch rv.Kind() {
		case reflect.Map, reflect.Slice, reflect.Array, reflect.Struct, reflect.Pointer:
			return containsSecret(normalize(v))
		case reflect.String:
			return containsSecret(rv.String())
		}
		blob := stringify(v)
		for _, p := range secretPatterns {
			if p.MatchString(blob) {
				return true
			}
		}
		return false
	}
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
