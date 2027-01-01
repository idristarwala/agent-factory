package engine

import (
	"strings"

	"github.com/idristarwala/agent-factory/internal/discovery"
)

// PreflightResult is the Code Fixer outcome for one specialist action.
type PreflightResult = discovery.PreflightResult

// PreflightStarlark parses, optionally repairs, and dry-runs a script on a tiny sample.
func PreflightStarlark(script string, sample []map[string]any) PreflightResult {
	return discovery.PreflightStarlark(script, sample)
}

// PreflightSQL checks a read-only query and dry-runs it against a sample schema.
func PreflightSQL(query string, sample []map[string]any) PreflightResult {
	return discovery.PreflightSQL(query, sample)
}

// PreflightTool checks that a tool exists, is read-only, and has object arguments.
func PreflightTool(name string, args map[string]any, tools []registeredTool) PreflightResult {
	out := PreflightResult{Kind: "tool", ExecutionStatus: "execution_error"}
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
	out.ExecutionStatus = "ok"
	out.Sample = map[string]any{"tool": name, "args": len(args)}
	return out
}
