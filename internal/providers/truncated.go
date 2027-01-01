package providers

import (
	"encoding/json"
	"strings"
)

// TruncatedAnswer reports a model reply that stopped before a complete answer.
func TruncatedAnswer(resp Response) bool {
	if resp.Truncated {
		return true
	}
	finish := strings.ToLower(strings.TrimSpace(resp.FinishReason))
	switch finish {
	case "length", "max_tokens", "max_tokens_reached":
		return true
	}
	if resp.Parsed == nil && looksLikeTruncatedJSON(resp.Text) {
		return true
	}
	return false
}

func looksLikeTruncatedJSON(text string) bool {
	text = strings.TrimSpace(text)
	if text == "" {
		return false
	}
	start := strings.Index(text, "{")
	if start < 0 {
		return false
	}
	var obj map[string]any
	return json.Unmarshal([]byte(text[start:]), &obj) != nil
}
