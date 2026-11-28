package agents

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// ValidateJSON ensures the model output is valid JSON object.
// Used by workers and judges to retry on parse failures.
// Recovers common model mistakes: markdown fences, surrounding prose, trailing commas,
// comments, single-quoted strings, unquoted keys, and Python-style True/False/None.
func ValidateJSON(raw string) (map[string]any, error) {
	raw = strings.TrimSpace(raw)
	// Strip common fences
	if strings.HasPrefix(raw, "```") {
		lines := strings.Split(raw, "\n")
		if len(lines) > 1 {
			raw = strings.Join(lines[1:], "\n")
		}
		if idx := strings.LastIndex(raw, "```"); idx >= 0 {
			raw = raw[:idx]
		}
		raw = strings.TrimSpace(raw)
	}

	// Prefer the first balanced object if the model wrapped the JSON in prose.
	if extracted := extractFirstJSONObject(raw); extracted != "" {
		raw = extracted
	}

	// Strip trailing commas before closing braces/brackets (common LLM mistake).
	raw = stripTrailingCommas(raw)

	// Strip // line comments and /* block comments */ that models sometimes insert.
	raw = stripJSONComments(raw)

	// Best-effort recovery of single-quoted strings (JS-style objects).
	raw = normalizeSingleQuotes(raw)

	// Best-effort recovery of unquoted keys ({title: "foo"} → {"title": "foo"}).
	raw = normalizeUnquotedKeys(raw)

	// Best-effort recovery of Python-style literals (True/False/None).
	raw = normalizePythonLiterals(raw)

	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return nil, fmt.Errorf("invalid JSON: %w", err)
	}
	return m, nil
}

// extractFirstJSONObject returns the first balanced {...} substring, or empty.
func extractFirstJSONObject(s string) string {
	start := strings.Index(s, "{")
	if start < 0 {
		return ""
	}
	depth := 0
	for i := start; i < len(s); i++ {
		switch s[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return s[start : i+1]
			}
		}
	}
	return ""
}

// stripTrailingCommas removes commas immediately before } or ].
func stripTrailingCommas(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == ',' {
			// Look ahead for optional whitespace then } or ].
			j := i + 1
			for j < len(s) && (s[j] == ' ' || s[j] == '\n' || s[j] == '\t' || s[j] == '\r') {
				j++
			}
			if j < len(s) && (s[j] == '}' || s[j] == ']') {
				continue // skip the comma
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// stripJSONComments removes // and /* */ comments while preserving string literals.
func stripJSONComments(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	inString := false
	escape := false
	i := 0
	for i < len(s) {
		c := s[i]
		if inString {
			b.WriteByte(c)
			if escape {
				escape = false
			} else if c == '\\' {
				escape = true
			} else if c == '"' {
				inString = false
			}
			i++
			continue
		}
		if c == '"' {
			inString = true
			b.WriteByte(c)
			i++
			continue
		}
		// line comment
		if c == '/' && i+1 < len(s) && s[i+1] == '/' {
			i += 2
			for i < len(s) && s[i] != '\n' {
				i++
			}
			continue
		}
		// block comment
		if c == '/' && i+1 < len(s) && s[i+1] == '*' {
			i += 2
			for i+1 < len(s) && !(s[i] == '*' && s[i+1] == '/') {
				i++
			}
			if i+1 < len(s) {
				i += 2
			}
			continue
		}
		b.WriteByte(c)
		i++
	}
	return b.String()
}

// normalizeSingleQuotes replaces single quotes with double quotes outside of existing double-quoted strings.
// Best-effort recovery for models that emit JavaScript-style object literals.
func normalizeSingleQuotes(s string) string {
	if !strings.Contains(s, "'") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	inDouble := false
	escape := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inDouble {
			b.WriteByte(c)
			if escape {
				escape = false
			} else if c == '\\' {
				escape = true
			} else if c == '"' {
				inDouble = false
			}
			continue
		}
		if c == '"' {
			inDouble = true
			b.WriteByte(c)
			continue
		}
		if c == '\'' {
			b.WriteByte('"')
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

// unquotedKeyRe matches a bare identifier used as a JSON key (after whitespace or { or ,).
var unquotedKeyRe = regexp.MustCompile(`([{,]\s*)([A-Za-z_][A-Za-z0-9_]*)(\s*:)`)

// normalizeUnquotedKeys quotes unquoted keys so models that emit {title: "x"} become valid JSON.
func normalizeUnquotedKeys(s string) string {
	return unquotedKeyRe.ReplaceAllString(s, `${1}"${2}"${3}`)
}

// normalizePythonLiterals converts common Python literals that models sometimes emit.
func normalizePythonLiterals(s string) string {
	// Only replace whole tokens outside of strings to avoid corrupting content.
	var b strings.Builder
	b.Grow(len(s))
	inString := false
	escape := false
	i := 0
	for i < len(s) {
		if inString {
			b.WriteByte(s[i])
			if escape {
				escape = false
			} else if s[i] == '\\' {
				escape = true
			} else if s[i] == '"' {
				inString = false
			}
			i++
			continue
		}
		if s[i] == '"' {
			inString = true
			b.WriteByte(s[i])
			i++
			continue
		}
		// Check for True / False / None as whole words
		if rest := s[i:]; strings.HasPrefix(rest, "True") && isWordBoundary(s, i, 4) {
			b.WriteString("true")
			i += 4
			continue
		}
		if rest := s[i:]; strings.HasPrefix(rest, "False") && isWordBoundary(s, i, 5) {
			b.WriteString("false")
			i += 5
			continue
		}
		if rest := s[i:]; strings.HasPrefix(rest, "None") && isWordBoundary(s, i, 4) {
			b.WriteString("null")
			i += 4
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

func isWordBoundary(s string, start, length int) bool {
	end := start + length
	beforeOK := start == 0 || !isIdentChar(s[start-1])
	afterOK := end >= len(s) || !isIdentChar(s[end])
	return beforeOK && afterOK
}

func isIdentChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_'
}
