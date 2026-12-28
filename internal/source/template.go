package source

import (
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strings"
)

var templatePattern = regexp.MustCompile(`\{\{\s*([a-zA-Z0-9_.]+)\s*\}\}`)
var envPattern = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

func Render(text string, req Request) string {
	return render(text, req, false)
}

// RenderURL substitutes {{...}} values and URL-escapes each replacement so case
// input cannot break out of a path segment or query value.
func RenderURL(text string, req Request) string {
	return render(text, req, true)
}

func render(text string, req Request, escapeURL bool) string {
	if text == "" {
		return ""
	}
	return templatePattern.ReplaceAllStringFunc(text, func(match string) string {
		parts := templatePattern.FindStringSubmatch(match)
		if len(parts) < 2 {
			return ""
		}
		value, ok := lookupTemplate(parts[1], req)
		if !ok || value == nil {
			return ""
		}
		out := fmt.Sprint(value)
		if escapeURL {
			return url.QueryEscape(out)
		}
		return out
	})
}

func RenderMap(in map[string]any, req Request) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = renderValue(v, req)
	}
	return out
}

func renderValue(v any, req Request) any {
	switch t := v.(type) {
	case string:
		return Render(t, req)
	case map[string]any:
		return RenderMap(t, req)
	case []any:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = renderValue(item, req)
		}
		return out
	default:
		return v
	}
}

func lookupTemplate(path string, req Request) (any, bool) {
	path = strings.TrimSpace(path)
	switch {
	case path == "case.id" || path == "case_id":
		return req.CaseID, req.CaseID != ""
	case path == "fact":
		return req.Fact, req.Fact != ""
	case strings.HasPrefix(path, "members."):
		idx := strings.TrimPrefix(path, "members.")
		for i, member := range req.Members {
			if fmt.Sprint(i) == idx {
				return member, true
			}
		}
		return nil, false
	case path == "members":
		return strings.Join(req.Members, ","), true
	case strings.HasPrefix(path, "input."):
		return mapPath(req.Input, strings.TrimPrefix(path, "input."))
	case strings.HasPrefix(path, "metadata."):
		return mapPath(req.Metadata, strings.TrimPrefix(path, "metadata."))
	case strings.HasPrefix(path, "case.input."):
		return mapPath(req.Input, strings.TrimPrefix(path, "case.input."))
	default:
		if v, ok := mapPath(req.Input, path); ok {
			return v, true
		}
		return mapPath(req.Metadata, path)
	}
}

func mapPath(m map[string]any, path string) (any, bool) {
	if m == nil || path == "" {
		return nil, false
	}
	if v, ok := m[path]; ok {
		return v, true
	}
	parts := strings.Split(path, ".")
	var current any = m
	for _, part := range parts {
		as, ok := current.(map[string]any)
		if !ok {
			return nil, false
		}
		current, ok = as[part]
		if !ok {
			return nil, false
		}
	}
	return current, true
}

// ExpandEnv replaces ${NAME} with the process environment. Missing names become empty.
// Callers that interpolate untrusted input must use ExpandAllowedEnv instead.
func ExpandEnv(text string) string {
	if text == "" {
		return ""
	}
	return envPattern.ReplaceAllStringFunc(text, func(match string) string {
		parts := envPattern.FindStringSubmatch(match)
		if len(parts) < 2 {
			return ""
		}
		return os.Getenv(parts[1])
	})
}

func ExpandHeaders(headers map[string]string, req Request) map[string]string {
	if len(headers) == 0 {
		return nil
	}
	out := make(map[string]string, len(headers))
	for k, v := range headers {
		// Expand only static config, and only allowlisted prefixes. Never expand
		// Render output: case input such as ${OPENAI_API_KEY} must stay inert.
		out[k] = Render(ExpandAllowedEnv(v), req)
	}
	return out
}
