package runtime

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode/utf8"
)

var (
	ansiPattern    = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)
	exactReadTools = map[string]bool{"read_artifact": true, "recall_observation": true, "read_mcp_resource": true}
	exemptJSONKeys = map[string]bool{"error": true, "path": true, "diagnostics": true}
)

// PruneStats records byte savings from one prune pass.
type PruneStats struct {
	Before int `json:"before"`
	After  int `json:"after"`
}

// PruneToolOutput strips noise from designated tool responses.
func PruneToolOutput(toolName, content string, maxBytes int) (string, PruneStats) {
	stats := PruneStats{Before: len(content)}
	if exactReadTools[toolName] {
		stats.After = len(content)
		return content, stats
	}
	cleaned := stripANSI(content)
	cleaned = resolveCRLFRedraw(cleaned)
	cleaned = collapseNoiseLines(cleaned)
	cleaned = preserveExemptJSON(content, cleaned)
	if maxBytes > 0 && len(cleaned) > maxBytes {
		cleaned = headTailTruncate(cleaned, maxBytes)
	}
	stats.After = len(cleaned)
	return cleaned, stats
}

func stripANSI(s string) string {
	return ansiPattern.ReplaceAllString(s, "")
}

func resolveCRLFRedraw(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		if !strings.Contains(line, "\r") {
			continue
		}
		parts := strings.Split(line, "\r")
		lines[i] = parts[len(parts)-1]
	}
	return strings.Join(lines, "\n")
}

func collapseNoiseLines(s string) string {
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	blank := 0
	var prev string
	dup := 0
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			blank++
			if blank > 1 {
				continue
			}
			out = append(out, "")
			continue
		}
		blank = 0
		if line == prev {
			dup++
			if dup >= 1 {
				continue
			}
		} else {
			dup = 0
			prev = line
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

func preserveExemptJSON(original, cleaned string) string {
	var raw map[string]any
	if json.Unmarshal([]byte(original), &raw) != nil {
		return cleaned
	}
	var next map[string]any
	if json.Unmarshal([]byte(cleaned), &next) != nil {
		next = map[string]any{}
	}
	changed := false
	for key, value := range raw {
		if exemptJSONKeys[strings.ToLower(key)] {
			next[key] = value
			changed = true
		}
	}
	if !changed {
		return cleaned
	}
	encoded, err := json.Marshal(next)
	if err != nil {
		return cleaned
	}
	return string(encoded)
}

func headTailTruncate(s string, maxBytes int) string {
	if maxBytes < 32 || len(s) <= maxBytes {
		return s
	}
	marker := "\n… omitted middle …\n"
	budget := maxBytes - len(marker)
	if budget < 16 {
		return s[:maxBytes]
	}
	head := budget * 30 / 100
	tail := budget - head
	if head > len(s) {
		head = len(s)
	}
	for head > 0 && !utf8.RuneStart(s[head]) {
		head--
	}
	startTail := len(s) - tail
	if startTail < head {
		startTail = head
	}
	for startTail < len(s) && !utf8.RuneStart(s[startTail]) {
		startTail++
	}
	return s[:head] + marker + s[startTail:]
}
