package investigate

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/codemode"
)

func (s *Session) runScript(ctx context.Context, script string, lim Limits) (any, error) {
	script = strings.TrimSpace(script)
	if script == "" || script == "<nil>" {
		return nil, fmt.Errorf("script is required")
	}
	if len(script) > lim.MaxScript {
		return nil, fmt.Errorf("script exceeds %d bytes", lim.MaxScript)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	host := func(tool string, args map[string]any) (any, error) {
		if tool == ToolRunScript {
			return nil, fmt.Errorf("run_script cannot nest another script")
		}
		got, err := s.Call(ctx, tool, args)
		if err != nil {
			return nil, err
		}
		return normalizeResult(got), nil
	}
	allowed := s.allowedTools()
	ctx, cancel := context.WithTimeout(ctx, time.Duration(lim.TimeoutMS)*time.Millisecond)
	defer cancel()
	return evalScript(ctx, script, allowed, host, schemaOf(s.Data), lim)
}

func evalScript(ctx context.Context, script string, allowed []string, host codemode.Host, schema []map[string]any, lim Limits) (codemode.Result, error) {
	prelude := "tables = " + starlarkLiteral(schemaAny(schema)) + "\n"
	limits := codemode.Limits{
		MaxSteps: lim.MaxSteps, MaxScript: lim.MaxScript + len(prelude), MemoryMB: lim.MemoryMB,
		Timeout: time.Duration(lim.TimeoutMS) * time.Millisecond, MaxRows: lim.MaxRows,
		GrantedModules: lim.GrantedModules, Embedder: lim.Embedder,
	}
	return codemode.EvalLimits(ctx, prelude+script, allowed, host, limits)
}

func schemaAny(schema []map[string]any) []any {
	out := make([]any, len(schema))
	for i, row := range schema {
		out[i] = row
	}
	return out
}

func starlarkLiteral(value any) string {
	switch v := value.(type) {
	case nil:
		return "None"
	case string:
		return strconvQuote(v)
	case bool:
		if v {
			return "True"
		}
		return "False"
	case int:
		return fmt.Sprintf("%d", v)
	case int64:
		return fmt.Sprintf("%d", v)
	case float64:
		return fmt.Sprintf("%v", v)
	case []any:
		parts := make([]string, len(v))
		for i, item := range v {
			parts[i] = starlarkLiteral(item)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case []string:
		parts := make([]string, len(v))
		for i, item := range v {
			parts[i] = starlarkLiteral(item)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case map[string]any:
		parts := make([]string, 0, len(v))
		for key, item := range v {
			parts = append(parts, strconvQuote(key)+": "+starlarkLiteral(item))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	default:
		return strconvQuote(fmt.Sprint(v))
	}
}

func strconvQuote(text string) string {
	return `"` + strings.ReplaceAll(strings.ReplaceAll(text, `\`, `\\`), `"`, `\"`) + `"`
}
