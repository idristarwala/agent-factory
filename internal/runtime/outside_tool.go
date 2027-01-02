package runtime

import (
	"context"
	"encoding/json"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

// RunOutsideTool runs one MCP tool for work that has no case, such as an
// investigation. The call passes the same gates as in a case: point-in-time
// limits, trust tiers, secret scans, the read-only rule, rules that forbid a
// tool, and the approved tool digest. Nobody can be asked during such work, so a
// call that would wait for approval is refused. The caller traces the call.
func (r *Runner) RunOutsideTool(ctx context.Context, subjectID string, d model.Domain, tool RegisteredTool, args map[string]any, lessons []model.Lesson) model.ToolTrace {
	if args == nil {
		args = map[string]any{}
	}
	trace := model.ToolTrace{ToolName: tool.Name}
	raw, err := json.Marshal(args)
	if err != nil {
		trace.IsError, trace.Result = true, err.Error()
		return trace
	}
	call := providers.ToolCall{ID: subjectID, Type: "function"}
	call.Function.Name, call.Function.Arguments = tool.Name, string(raw)
	c := model.Case{ID: subjectID, DomainID: d.ID}
	trace = r.executeToolCall(ctx, c, d, []RegisteredTool{tool}, call, 0, lessons, nil)
	r.refuseDeferred(c, &trace)
	return trace
}
