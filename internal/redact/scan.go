package redact

import (
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"unicode"
)

// Finding is one secret detected in a tool input or output.
type Finding struct {
	Kind    string
	Path    string
	Excerpt string
}

var (
	privateKeyPattern = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`)
	connStringPattern = regexp.MustCompile(`(?i)\b(?:postgres(?:ql)?|mysql|mongodb(?:\+srv)?|redis|amqp|smtp)://[^\s]+`)
	awsSecretPattern  = regexp.MustCompile(`(?i)(?:aws_secret_access_key|secret_access_key)\s*[:=]\s*['"]?[A-Za-z0-9/+=]{16,}`)
	slackTokenPattern = regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}`)
	githubPatPattern  = regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}`)
	ordinaryWords     = map[string]bool{
		"password": true, "passwords": true, "secret": true, "secrets": true,
		"token": true, "tokens": true, "credential": true, "credentials": true,
		"authorization": true, "apikey": true, "api_key": true, "private_key": true,
		"santa": true, "policy": true, "count": true, "usage": true,
	}
)

// Scan walks a value and returns secret findings. Ordinary English words are ignored.
func Scan(v any) []Finding {
	var out []Finding
	scanValue(normalize(v), "", &out)
	return out
}

// ScanFound reports whether Scan found at least one secret.
func ScanFound(v any) bool {
	return len(Scan(v)) > 0
}

func scanValue(v any, path string, out *[]Finding) {
	switch t := v.(type) {
	case map[string]any:
		for k, item := range t {
			child := k
			if path != "" {
				child = path + "." + k
			}
			if looksSecretKey(k) && secretValueLooksReal(item) {
				*out = append(*out, Finding{Kind: "named_secret", Path: child, Excerpt: "[redacted]"})
				continue
			}
			scanValue(item, child, out)
		}
	case []any:
		for i, item := range t {
			scanValue(item, fmt.Sprintf("%s[%d]", path, i), out)
		}
	case string:
		scanText(t, path, out)
	default:
		if isContainer(v) {
			scanValue(normalize(v), path, out)
		} else if rv := reflect.ValueOf(v); rv.Kind() == reflect.String {
			scanText(rv.String(), path, out)
		}
	}
}

func scanText(text, path string, out *[]Finding) {
	if strings.TrimSpace(text) == "" {
		return
	}
	if privateKeyPattern.MatchString(text) {
		*out = append(*out, Finding{Kind: "private_key", Path: path, Excerpt: "[redacted]"})
	}
	if connStringPattern.MatchString(text) && strings.Contains(text, "@") {
		*out = append(*out, Finding{Kind: "connection_string", Path: path, Excerpt: "[redacted]"})
	}
	if hasRegistered(text) {
		*out = append(*out, Finding{Kind: "registered_secret", Path: path, Excerpt: "[redacted]"})
	}
	for _, p := range secretPatterns {
		if p.NumSubexp() == 3 {
			if p.MatchString(text) {
				*out = append(*out, Finding{Kind: "connection_string", Path: path, Excerpt: "[redacted]"})
			}
			continue
		}
		if p == awsSecretPattern {
			if p.MatchString(text) {
				*out = append(*out, Finding{Kind: "aws_secret", Path: path, Excerpt: "[redacted]"})
			}
			continue
		}
		if match := p.FindString(text); match != "" && !ordinarySecretPhrase(match) {
			*out = append(*out, Finding{Kind: "token", Path: path, Excerpt: "[redacted]"})
		}
	}
}

func secretValueLooksReal(v any) bool {
	if emptyValue(v) {
		return false
	}
	s, ok := v.(string)
	if !ok {
		return true
	}
	trimmed := strings.TrimSpace(s)
	if ordinaryWords[strings.ToLower(trimmed)] {
		return false
	}
	if len(trimmed) < 8 {
		return false
	}
	if isOrdinaryPhrase(trimmed) {
		return false
	}
	return true
}

func ordinarySecretPhrase(match string) bool {
	lowered := strings.ToLower(match)
	if strings.Contains(lowered, "token count") || strings.Contains(lowered, "password policy") {
		return true
	}
	fields := strings.FieldsFunc(lowered, func(r rune) bool {
		return !unicode.IsLetter(r) && r != '_' && r != '-'
	})
	if len(fields) == 0 {
		return false
	}
	allOrdinary := true
	for _, field := range fields {
		if !ordinaryWords[field] && field != "api" && field != "key" && field != "the" && field != "a" {
			allOrdinary = false
			break
		}
	}
	return allOrdinary
}

func isOrdinaryPhrase(text string) bool {
	lowered := strings.ToLower(strings.TrimSpace(text))
	switch lowered {
	case "password policy", "secret santa", "token count", "api key required", "authorization required":
		return true
	}
	letters := 0
	digits := 0
	for _, r := range text {
		if unicode.IsLetter(r) {
			letters++
		}
		if unicode.IsDigit(r) {
			digits++
		}
	}
	return digits == 0 && letters > 0 && !strings.ContainsAny(text, "-_./+=")
}
