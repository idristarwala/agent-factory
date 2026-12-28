package providers

import (
	"encoding/json"
	"strings"
)

// ExtractJSONObject pulls the first JSON object from model text, including
// fenced blocks and surrounding prose.
func ExtractJSONObject(text string) map[string]any {
	return parseJSONObject(text)
}

func parseJSONObject(text string) map[string]any {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	if obj := unmarshalObject(text); obj != nil {
		return obj
	}
	if fenced := extractFenced(text); fenced != "" {
		if obj := unmarshalObject(fenced); obj != nil {
			return obj
		}
		if obj := firstBalancedObject(fenced); obj != nil {
			return obj
		}
	}
	return firstBalancedObject(text)
}

func unmarshalObject(text string) map[string]any {
	var out map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(text)), &out); err != nil {
		return nil
	}
	return out
}

func extractFenced(text string) string {
	lower := strings.ToLower(text)
	start := strings.Index(lower, "```")
	if start < 0 {
		return ""
	}
	rest := text[start+3:]
	if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
		lang := strings.TrimSpace(rest[:nl])
		if lang == "" || strings.EqualFold(lang, "json") || strings.HasPrefix(strings.ToLower(lang), "json") {
			rest = rest[nl+1:]
		}
	}
	end := strings.Index(rest, "```")
	if end < 0 {
		return strings.TrimSpace(rest)
	}
	return strings.TrimSpace(rest[:end])
}

func firstBalancedObject(text string) map[string]any {
	for i := 0; i < len(text); i++ {
		if text[i] != '{' {
			continue
		}
		end, ok := scanBalancedObject(text, i)
		if !ok {
			continue
		}
		if obj := unmarshalObject(text[i : end+1]); obj != nil {
			return obj
		}
	}
	return nil
}

func scanBalancedObject(text string, start int) (int, bool) {
	depth := 0
	inString := false
	escape := false
	for i := start; i < len(text); i++ {
		c := text[i]
		if inString {
			if escape {
				escape = false
				continue
			}
			if c == '\\' {
				escape = true
				continue
			}
			if c == '"' {
				inString = false
			}
			continue
		}
		switch c {
		case '"':
			inString = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i, true
			}
			if depth < 0 {
				return 0, false
			}
		}
	}
	return 0, false
}
