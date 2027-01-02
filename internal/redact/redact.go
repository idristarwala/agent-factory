package redact

import (
	"bytes"
	"encoding/json"
	"fmt"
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
	regexp.MustCompile(`(?i)([a-z0-9+.-]+://[^/\s:]*:)([^@/\s]+)(@)`),
	pemBlockPattern,
	// A private key whose END line is missing, such as one cut off by a size limit.
	regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----(?:\s*(?:Proc-Type|DEK-Info):[^\n]*)*(?:(?:\s|\\[nr])*[A-Za-z0-9+/=]{16,})*(?:(?:\s|\\[nr])*[A-Za-z0-9+/=]+)?`),
	awsSecretPattern,
	slackTokenPattern,
	githubPatPattern,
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
		return plainValue(reflect.ValueOf(v), 0)
	}
	decoded, err := DecodeJSON(raw)
	if err != nil {
		return v
	}
	return decoded
}

// maxPlainDepth stops plainValue on values that contain themselves.
const maxPlainDepth = 32

// plainValue copies a value that JSON cannot encode, such as one holding a
// function, a channel or NaN, into maps, slices and scalars. The result never
// holds a container that would need normalizing again.
func plainValue(rv reflect.Value, depth int) any {
	if !rv.IsValid() {
		return nil
	}
	if depth > maxPlainDepth {
		return "[truncated]"
	}
	switch rv.Kind() {
	case reflect.Pointer, reflect.Interface:
		if rv.IsNil() {
			return nil
		}
		return plainValue(rv.Elem(), depth+1)
	case reflect.Map:
		out := make(map[string]any, rv.Len())
		iter := rv.MapRange()
		for iter.Next() {
			key := iter.Key()
			for key.Kind() == reflect.Interface && !key.IsNil() {
				key = key.Elem()
			}
			name := key.String()
			if key.Kind() != reflect.String {
				name = fmt.Sprint(plainValue(key, depth+1))
			}
			out[name] = plainValue(iter.Value(), depth+1)
		}
		return out
	case reflect.Slice, reflect.Array:
		if rv.Kind() == reflect.Slice && rv.Type().Elem().Kind() == reflect.Uint8 {
			return string(rv.Bytes())
		}
		out := make([]any, rv.Len())
		for i := range out {
			out[i] = plainValue(rv.Index(i), depth+1)
		}
		return out
	case reflect.Struct:
		out := map[string]any{}
		for i := 0; i < rv.NumField(); i++ {
			field := rv.Type().Field(i)
			if !field.IsExported() {
				continue
			}
			name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
			if name == "-" {
				continue
			}
			if name == "" {
				name = field.Name
			}
			out[name] = plainValue(rv.Field(i), depth+1)
		}
		return out
	case reflect.String:
		return rv.String()
	case reflect.Func, reflect.Chan, reflect.UnsafePointer:
		return rv.Type().String()
	default:
		return rv.Interface()
	}
}

// isContainer reports whether v holds other values, so it must be normalized
// before its contents can be read.
func isContainer(v any) bool {
	switch reflect.ValueOf(v).Kind() {
	case reflect.Map, reflect.Slice, reflect.Array, reflect.Struct, reflect.Pointer:
		return true
	}
	return false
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
		if isContainer(v) {
			return redactValue(normalize(v))
		}
		if rv := reflect.ValueOf(v); rv.Kind() == reflect.String {
			if clean := Text(rv.String()); clean != rv.String() {
				return clean
			}
		}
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
		return textHasSecret(t)
	default:
		if v == nil {
			return false
		}
		if isContainer(v) {
			return containsSecret(normalize(v))
		}
		if rv := reflect.ValueOf(v); rv.Kind() == reflect.String {
			return textHasSecret(rv.String())
		}
		return textHasSecret(stringify(v))
	}
}

func textHasSecret(text string) bool {
	for _, p := range secretPatterns {
		if p.MatchString(text) {
			return true
		}
	}
	return hasRegistered(text)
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
