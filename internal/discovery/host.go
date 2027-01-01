package discovery

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

// Request is the discovery-loop view of an investigation request.
type Request struct {
	Question    string
	GroupBy     []string
	Measures    []string
	PartitionBy []string
}

// Tool is one read-only scan tool the discovery loop may call.
type Tool struct {
	Name        string
	Description string
	InputSchema map[string]any
}

// Host is the narrow engine surface the discovery loop needs: a worker model,
// an optional steward critic, scan tools, active rule text, and event recording.
type Host interface {
	WorkerProvider() providers.Provider
	StewardProvider() providers.Provider
	DiscoveryTools(d model.Domain) []Tool
	CallDiscoveryTool(d model.Domain, name string, args map[string]any) (any, error)
	ActiveRuleStatements(domainID string) []string
	RecordEvent(kind string, payload map[string]any)
}

// Loop runs detectors, profiling, and the bounded hypothesis loop.
type Loop struct {
	Host Host
}

func (l *Loop) event(kind string, payload map[string]any) {
	if l == nil || l.Host == nil {
		return
	}
	l.Host.RecordEvent(kind, payload)
}

func (l *Loop) ruleStatements(domainID string) []string {
	if l == nil || l.Host == nil {
		return nil
	}
	return l.Host.ActiveRuleStatements(domainID)
}

func reqMeasure(req Request) string {
	if len(req.Measures) > 0 {
		return req.Measures[0]
	}
	return ""
}

func first(v, fallback string) string {
	if v == "" || v == "<nil>" {
		return fallback
	}
	return v
}

func stringSlice(v any) []string {
	switch t := v.(type) {
	case []string:
		return t
	case []any:
		out := make([]string, 0, len(t))
		for _, item := range t {
			out = append(out, fmt.Sprint(item))
		}
		return out
	default:
		return nil
	}
}

func safeSQLIdent(name string) bool {
	if name == "" {
		return false
	}
	for i, r := range name {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '_' || (i > 0 && r >= '0' && r <= '9') {
			continue
		}
		return false
	}
	return true
}

func recordsFromAny(v any) []Record {
	rows := rowsFromValue(v)
	out := make([]Record, 0, len(rows))
	for i, row := range rows {
		id := strings.TrimSpace(fmt.Sprint(row["id"]))
		if id == "" || id == "<nil>" {
			id = fmt.Sprintf("row-%d", i+1)
		}
		out = append(out, Record{ID: id, Fields: row})
	}
	return out
}

func rowsFromValue(v any) []map[string]any {
	switch t := v.(type) {
	case []map[string]any:
		return t
	case []any:
		var out []map[string]any
		for _, item := range t {
			if m, ok := item.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	case map[string]any:
		if rows, ok := t["rows"]; ok {
			return rowsFromValue(rows)
		}
		return []map[string]any{t}
	default:
		raw, err := json.Marshal(v)
		if err != nil {
			return nil
		}
		var rows []map[string]any
		if json.Unmarshal(raw, &rows) == nil {
			return rows
		}
		return nil
	}
}

func truncatedAnswer(resp providers.Response) bool {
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

// DetectRecords runs pack detectors, then comparison, then series shifts.
func DetectRecords(records []map[string]any, vocab model.PatternVocab) []Pattern {
	return detectRecords(records, vocab)
}
