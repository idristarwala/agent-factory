package investigate

import (
	"context"

	"github.com/idristarwala/agent-factory/internal/obs"
)

// tracedCall runs a tool that the investigating model asked for in its own
// span. A tool that a case calls already has one from the runtime.
func (s *Session) tracedCall(ctx context.Context, name string, args map[string]any) (any, error) {
	ctx, span := obs.Start(ctx, "execute_tool "+name, obs.WithAttrs("gen_ai.operation.name", "execute_tool", "gen_ai.tool.name", name))
	out, err := s.Call(ctx, name, args)
	span.FailErr(err)
	span.End()
	return out, err
}
