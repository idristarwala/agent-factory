package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/idristarwala/agent-factory/internal/codemode"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/providers"
)

const toolCodeMode = "code_mode"

func normalizeCodeMode(cfg model.CodeModeConfig) model.CodeModeConfig {
	if cfg.TimeoutMS < 0 {
		cfg.TimeoutMS = 0
	}
	if cfg.CPUSeconds < 0 {
		cfg.CPUSeconds = 0
	}
	if cfg.MemoryMB < 0 {
		cfg.MemoryMB = 0
	}
	return cfg
}

func (r *Runner) CodeModeTool(d model.Domain) RegisteredTool {
	return builtinTool(toolCodeMode, "Run a short Starlark script that batches registered read-only tools. The evaluator is gas- and allocation-capped with no network or filesystem APIs.", map[string]any{
		"type": "object",
		"properties": map[string]any{
			"script": map[string]any{"type": "string", "description": "Starlark CodeMode script or JSON batch of tool calls"},
		},
		"required": []any{"script"},
	})
}

func (r *Runner) RunCodeMode(ctx context.Context, c model.Case, d model.Domain, tools []RegisteredTool, script string, turn int, lessons []model.Lesson, rt *CapabilityRuntime) (any, error) {
	if !d.CodeMode.Enabled {
		return nil, fmt.Errorf("code_mode is not enabled for this domain")
	}
	allowed := make([]string, 0, len(tools))
	for _, tool := range tools {
		if tool.Name == toolCodeMode || tool.Name == toolWebSearch {
			// A script must not run paid searches in a loop.
			continue
		}
		if isMutatingTool(tool, d, r.host.LoadedDomain(d.ID)) {
			continue
		}
		allowed = append(allowed, tool.Name)
	}
	host := func(name string, args map[string]any) (any, error) {
		raw, _ := json.Marshal(args)
		trace := r.ExecuteToolCall(ctx, c, d, tools, providers.ToolCall{
			ID: "codemode-" + name, Type: "function",
			Function: providers.ToolCallFunction{Name: name, Arguments: string(raw)},
		}, turn, lessons, rt)
		if trace.IsError {
			return nil, fmt.Errorf("%v", trace.Result)
		}
		return trace.Result, nil
	}
	timeout := time.Duration(d.CodeMode.TimeoutMS) * time.Millisecond
	result, err := codemode.Run(obs.Detach(ctx), script, allowed, host, codemode.Limits{
		Timeout: timeout, CPUSeconds: d.CodeMode.CPUSeconds, MemoryMB: d.CodeMode.MemoryMB,
		MaxSteps: d.CodeMode.MaxSteps, MaxRows: d.CodeMode.MaxRows, Analytics: d.CodeMode.Analytics,
	})
	if err != nil {
		return nil, err
	}
	r.host.Event("code_mode", map[string]any{"case_id": c.ID, "steps": result.Steps, "calls": len(result.Calls)})
	return result.Value, nil
}
