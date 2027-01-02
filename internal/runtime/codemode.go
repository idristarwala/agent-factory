package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/idristarwala/agent-factory/internal/codemode"
	"github.com/idristarwala/agent-factory/internal/model"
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

// RunCodeMode runs one script over the offered read-only tools.
func (r *Runner) RunCodeMode(ctx context.Context, c model.Case, d model.Domain, tools []RegisteredTool, script string, turn int, lessons []model.Lesson, rt *CapabilityRuntime) (any, error) {
	result, _, err := r.runCodeMode(ctx, c, d, tools, script, turn, lessons, rt)
	return result, err
}

// runCodeMode also reports whether the script read from an outside tool.
func (r *Runner) runCodeMode(ctx context.Context, c model.Case, d model.Domain, tools []RegisteredTool, script string, turn int, lessons []model.Lesson, rt *CapabilityRuntime) (any, bool, error) {
	// A script that timed out can still be finishing a call.
	var outside atomic.Bool
	if !d.CodeMode.Enabled {
		return nil, false, fmt.Errorf("code_mode is not enabled for this domain")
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
		if trace.Untrusted {
			outside.Store(true)
		}
		r.refuseDeferred(c, &trace)
		if trace.IsError {
			return nil, fmt.Errorf("%v", trace.Result)
		}
		return trace.Result, nil
	}
	timeout := time.Duration(d.CodeMode.TimeoutMS) * time.Millisecond
	var granted []string
	if d.CodeMode.GrantedModules != nil {
		granted = d.CodeMode.GrantedModules
	} else if d.PatternVocab.Tools != nil {
		granted = []string{}
		for _, name := range d.PatternVocab.Tools {
			if codemode.IsKnownModule(name) {
				granted = append(granted, name)
			}
		}
	}
	var embedder codemode.TextEmbedder
	if eh, ok := r.host.(interface{ TextEmbedder() codemode.TextEmbedder }); ok {
		embedder = eh.TextEmbedder()
	}
	result, err := codemode.Run(ctx, script, allowed, host, codemode.Limits{
		Timeout: timeout, CPUSeconds: d.CodeMode.CPUSeconds, MemoryMB: d.CodeMode.MemoryMB,
		MaxSteps: d.CodeMode.MaxSteps, MaxRows: d.CodeMode.MaxRows, Analytics: d.CodeMode.Analytics,
		GrantedModules: granted, Embedder: embedder,
	})
	if err != nil {
		return nil, outside.Load(), err
	}
	r.host.Event("code_mode", map[string]any{"case_id": c.ID, "steps": result.Steps, "calls": len(result.Calls)})
	return result.Value, outside.Load(), nil
}
