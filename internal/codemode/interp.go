package codemode

import (
	"encoding/json"
	"fmt"
	"strings"
)

const (
	DefaultMaxSteps     = 10000
	DefaultMaxScript    = 8192
	DefaultMaxCallCount = 32
)

// Host executes one registered read-only tool for the sandbox.
type Host func(tool string, args map[string]any) (any, error)

// Result is the sandbox return value plus the tool calls it made.
type Result struct {
	Value any              `json:"value"`
	Calls []map[string]any `json:"calls,omitempty"`
	Steps int              `json:"steps"`
}

// Eval runs a CodeMode script against a host. The interpreter exposes no
// filesystem, network, process, or eval APIs.
func Eval(script string, allowed []string, host Host, maxSteps int) (Result, error) {
	script = strings.TrimSpace(script)
	if script == "" {
		return Result{}, fmt.Errorf("code_mode script is required")
	}
	if len(script) > DefaultMaxScript {
		return Result{}, fmt.Errorf("code_mode script exceeds %d bytes", DefaultMaxScript)
	}
	if looksLikeJSONBatch(script) {
		return evalJSONBatch(script, allowed, host)
	}
	if maxSteps <= 0 {
		maxSteps = DefaultMaxSteps
	}
	allow := map[string]bool{}
	for _, name := range allowed {
		allow[name] = true
	}
	vars := map[string]any{}
	var calls []map[string]any
	steps := 0
	lines := splitStatements(script)
	for _, line := range lines {
		steps++
		if steps > maxSteps {
			return Result{}, fmt.Errorf("code_mode exceeded %d steps", maxSteps)
		}
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if err := rejectForbidden(line); err != nil {
			return Result{}, err
		}
		switch {
		case strings.HasPrefix(line, "return "):
			value, err := evalExpr(strings.TrimSpace(strings.TrimPrefix(line, "return ")), vars)
			if err != nil {
				return Result{}, err
			}
			return Result{Value: value, Calls: calls, Steps: steps}, nil
		case strings.HasPrefix(line, "let "):
			rest := strings.TrimSpace(strings.TrimPrefix(line, "let "))
			name, expr, ok := strings.Cut(rest, "=")
			if !ok {
				return Result{}, fmt.Errorf("code_mode let needs name = expr")
			}
			name = strings.TrimSpace(name)
			if !validIdent(name) {
				return Result{}, fmt.Errorf("code_mode invalid name %q", name)
			}
			value, call, err := evalCallOrExpr(strings.TrimSpace(expr), vars, allow, host)
			if err != nil {
				return Result{}, err
			}
			if call != nil {
				calls = append(calls, call)
				if len(calls) > DefaultMaxCallCount {
					return Result{}, fmt.Errorf("code_mode exceeded %d tool calls", DefaultMaxCallCount)
				}
			}
			vars[name] = value
		default:
			return Result{}, fmt.Errorf("code_mode unknown statement %q", line)
		}
	}
	return Result{Value: vars, Calls: calls, Steps: steps}, nil
}

func looksLikeJSONBatch(script string) bool {
	s := strings.TrimSpace(script)
	return strings.HasPrefix(s, "{") || strings.HasPrefix(s, "[")
}

func evalJSONBatch(script string, allowed []string, host Host) (Result, error) {
	allow := map[string]bool{}
	for _, name := range allowed {
		allow[name] = true
	}
	var callsIn []map[string]any
	if strings.HasPrefix(strings.TrimSpace(script), "[") {
		if err := json.Unmarshal([]byte(script), &callsIn); err != nil {
			return Result{}, fmt.Errorf("code_mode json: %w", err)
		}
	} else {
		var wrap struct {
			Calls []map[string]any `json:"calls"`
		}
		if err := json.Unmarshal([]byte(script), &wrap); err != nil {
			return Result{}, fmt.Errorf("code_mode json: %w", err)
		}
		callsIn = wrap.Calls
	}
	out := map[string]any{}
	var calls []map[string]any
	for i, item := range callsIn {
		tool := strings.TrimSpace(fmt.Sprint(item["tool"]))
		if tool == "" || tool == "<nil>" {
			return Result{}, fmt.Errorf("code_mode call %d needs a tool", i)
		}
		if !allow[tool] {
			return Result{}, fmt.Errorf("code_mode tool %s is not a registered read-only tool", tool)
		}
		args, _ := item["args"].(map[string]any)
		if args == nil {
			args = map[string]any{}
		}
		if host == nil {
			return Result{}, fmt.Errorf("code_mode host is required")
		}
		value, err := host(tool, args)
		if err != nil {
			return Result{}, err
		}
		id := strings.TrimSpace(fmt.Sprint(item["id"]))
		if id == "" || id == "<nil>" {
			id = fmt.Sprintf("call_%d", i)
		}
		out[id] = value
		calls = append(calls, map[string]any{"tool": tool, "args": args, "id": id})
	}
	return Result{Value: out, Calls: calls, Steps: len(callsIn)}, nil
}

func splitStatements(script string) []string {
	raw := strings.Split(script, "\n")
	out := make([]string, 0, len(raw))
	for _, line := range raw {
		out = append(out, strings.TrimSpace(line))
	}
	return out
}

func rejectForbidden(line string) error {
	lower := strings.ToLower(line)
	for _, bad := range []string{
		"open(", "readfile", "writefile", "fetch(", "http.", "https://", "http://",
		"socket", "exec(", "eval(", "import ", "require(", "os.", "fs.", "net.",
		"process.", "child_process", "syscall", "/etc/", "file://",
	} {
		if strings.Contains(lower, bad) {
			return fmt.Errorf("code_mode refuses %s: sandbox has zero network and filesystem access", strings.TrimSpace(bad))
		}
	}
	return nil
}

func evalCallOrExpr(expr string, vars map[string]any, allow map[string]bool, host Host) (any, map[string]any, error) {
	expr = strings.TrimSpace(expr)
	if strings.HasPrefix(expr, "call(") && strings.HasSuffix(expr, ")") {
		inner := strings.TrimSpace(expr[5 : len(expr)-1])
		tool, rest, ok := splitCall(inner)
		if !ok {
			return nil, nil, fmt.Errorf("code_mode call needs a tool name")
		}
		if !allow[tool] {
			return nil, nil, fmt.Errorf("code_mode tool %s is not a registered read-only tool", tool)
		}
		args := map[string]any{}
		if strings.TrimSpace(rest) != "" {
			parsed, err := evalExpr(rest, vars)
			if err != nil {
				return nil, nil, err
			}
			m, ok := parsed.(map[string]any)
			if !ok {
				return nil, nil, fmt.Errorf("code_mode call args must be an object")
			}
			args = m
		}
		if host == nil {
			return nil, nil, fmt.Errorf("code_mode host is required")
		}
		value, err := host(tool, args)
		if err != nil {
			return nil, nil, err
		}
		return value, map[string]any{"tool": tool, "args": args}, nil
	}
	value, err := evalExpr(expr, vars)
	return value, nil, err
}

func splitCall(inner string) (string, string, bool) {
	inner = strings.TrimSpace(inner)
	if inner == "" {
		return "", "", false
	}
	if strings.HasPrefix(inner, "\"") || strings.HasPrefix(inner, "'") {
		quote := inner[0]
		end := strings.IndexByte(inner[1:], quote)
		if end < 0 {
			return "", "", false
		}
		tool := inner[1 : end+1]
		rest := strings.TrimSpace(inner[end+2:])
		rest = strings.TrimPrefix(rest, ",")
		return tool, strings.TrimSpace(rest), tool != ""
	}
	tool, rest, ok := strings.Cut(inner, ",")
	if !ok {
		return strings.TrimSpace(inner), "", strings.TrimSpace(inner) != ""
	}
	return strings.TrimSpace(tool), strings.TrimSpace(rest), true
}

func evalExpr(expr string, vars map[string]any) (any, error) {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return nil, nil
	}
	if v, ok := vars[expr]; ok {
		return v, nil
	}
	if strings.Contains(expr, ".") {
		head, tail, _ := strings.Cut(expr, ".")
		cur, ok := vars[head]
		if !ok {
			return nil, fmt.Errorf("code_mode unknown name %s", head)
		}
		for _, part := range strings.Split(tail, ".") {
			m, ok := cur.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("code_mode cannot read %s", expr)
			}
			cur = m[part]
		}
		return cur, nil
	}
	var parsed any
	if err := json.Unmarshal([]byte(expr), &parsed); err == nil {
		return parsed, nil
	}
	if (strings.HasPrefix(expr, "\"") && strings.HasSuffix(expr, "\"")) || (strings.HasPrefix(expr, "'") && strings.HasSuffix(expr, "'")) {
		return expr[1 : len(expr)-1], nil
	}
	return nil, fmt.Errorf("code_mode cannot evaluate %q", expr)
}

func validIdent(name string) bool {
	if name == "" {
		return false
	}
	for i, r := range name {
		if r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (i > 0 && r >= '0' && r <= '9') {
			continue
		}
		return false
	}
	return true
}
