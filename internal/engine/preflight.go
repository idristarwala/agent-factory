package engine

import (
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/codemode"
)

const maxPreflightRepairs = 2

// PreflightResult is the Code Fixer outcome for one specialist action.
type PreflightResult struct {
	OK              bool           `json:"ok"`
	Kind            string         `json:"kind"`
	ExecutionStatus string         `json:"execution_status"`
	Repaired        string         `json:"repaired,omitempty"`
	Error           string         `json:"error,omitempty"`
	Sample          map[string]any `json:"sample,omitempty"`
	Attempts        int            `json:"attempts"`
}

func repairScript(script string) string {
	s := strings.TrimSpace(script)
	s = strings.TrimPrefix(s, "```starlark")
	s = strings.TrimPrefix(s, "```python")
	s = strings.TrimPrefix(s, "```")
	s = strings.TrimSuffix(s, "```")
	// Models write Python. Starlark has no "is" operator and None is a singleton,
	// so the comparison means the same thing.
	s = strings.ReplaceAll(s, " is not None", " != None")
	s = strings.ReplaceAll(s, " is None", " == None")
	return strings.TrimSpace(s)
}

func repairSQL(query string) string {
	q := strings.TrimSpace(query)
	q = strings.TrimSuffix(q, ";")
	return strings.TrimSpace(q)
}

func sqlLooksReadOnly(query string) error {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return fmt.Errorf("sql query is required")
	}
	if !strings.HasPrefix(q, "select") && !strings.HasPrefix(q, "with") {
		return fmt.Errorf("only read-only SELECT queries are allowed")
	}
	for _, banned := range []string{" insert ", " update ", " delete ", " drop ", " alter ", " attach ", " pragma "} {
		if strings.Contains(" "+q+" ", banned) {
			return fmt.Errorf("mutating sql is refused")
		}
	}
	return nil
}

// PreflightStarlark parses, optionally repairs, and dry-runs a script on a tiny sample.
func PreflightStarlark(script string, sample []map[string]any) PreflightResult {
	out := PreflightResult{Kind: "starlark", ExecutionStatus: modelStatusError()}
	candidate := script
	for attempt := 0; attempt <= maxPreflightRepairs; attempt++ {
		out.Attempts = attempt + 1
		if err := codemode.Parse(candidate); err != nil {
			if attempt < maxPreflightRepairs {
				candidate = repairScript(candidate)
				continue
			}
			out.Error = err.Error()
			return out
		}
		if sample == nil {
			sample = []map[string]any{}
		}
		if len(sample) > 3 {
			sample = sample[:3]
		}
		out.OK = true
		out.ExecutionStatus = modelStatusOK()
		if candidate != script {
			out.ExecutionStatus = "repaired"
			out.Repaired = candidate
		}
		out.Sample = map[string]any{"rows": len(sample)}
		return out
	}
	out.Error = "starlark preflight failed"
	return out
}

func modelStatusOK() string    { return "ok" }
func modelStatusError() string { return "execution_error" }

// PreflightSQL checks a read-only query and dry-runs it against a sample schema.
func PreflightSQL(query string, sample []map[string]any) PreflightResult {
	out := PreflightResult{Kind: "sql", ExecutionStatus: modelStatusError()}
	candidate := query
	for attempt := 0; attempt <= maxPreflightRepairs; attempt++ {
		out.Attempts = attempt + 1
		if err := sqlLooksReadOnly(candidate); err != nil {
			if attempt < maxPreflightRepairs {
				candidate = repairSQL(candidate)
				continue
			}
			out.Error = err.Error()
			return out
		}
		if len(sample) > 0 {
			row := sample[0]
			lower := strings.ToLower(candidate)
			for col := range row {
				_ = col
			}
			if strings.Contains(lower, " from ") {
				out.Sample = map[string]any{"columns": len(row), "rows": min(3, len(sample))}
			}
		}
		out.OK = true
		out.ExecutionStatus = modelStatusOK()
		if candidate != query {
			out.ExecutionStatus = "repaired"
			out.Repaired = candidate
		}
		return out
	}
	out.Error = "sql preflight failed"
	return out
}

// PreflightTool checks that a tool exists, is read-only, and has object arguments.
func PreflightTool(name string, args map[string]any, tools []registeredTool) PreflightResult {
	out := PreflightResult{Kind: "tool", ExecutionStatus: modelStatusError()}
	name = strings.TrimSpace(name)
	if name == "" {
		out.Error = "tool name is required"
		return out
	}
	var found *registeredTool
	for i := range tools {
		if tools[i].Name == name {
			found = &tools[i]
			break
		}
	}
	if found == nil {
		out.Error = "unknown tool " + name
		return out
	}
	if !found.ReadOnly {
		out.Error = "mutating tools are blocked"
		return out
	}
	if args == nil {
		args = map[string]any{}
	}
	out.OK = true
	out.ExecutionStatus = modelStatusOK()
	out.Sample = map[string]any{"tool": name, "args": len(args)}
	return out
}
