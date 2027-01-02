package mcp

import (
	"context"
	"testing"

	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/obs/obstest"
)

func TestWorkRequestsCarryTheTraceInMeta(t *testing.T) {
	obstest.Record(t)
	ctx, span := obs.Start(obs.WithCaseID(context.Background(), "case-1"), "step")
	defer span.End()
	params := map[string]any{"name": "lookup", "_meta": map[string]any{"progressToken": 7}}
	for _, method := range []string{"tools/call", "resources/read", "prompts/get"} {
		got := withTraceMeta(ctx, method, params)
		meta, _ := got["_meta"].(map[string]any)
		if meta["traceparent"] != span.Traceparent() || meta["baggage"] == nil || meta["progressToken"] != 7 {
			t.Errorf("%s sends _meta %v", method, meta)
		}
	}
	if meta := params["_meta"].(map[string]any); len(meta) != 1 {
		t.Errorf("the caller's params changed: %v", meta)
	}
	if got := withTraceMeta(ctx, "tools/list", map[string]any{}); got["_meta"] != nil {
		t.Errorf("tools/list sends %v", got)
	}
	if got := withTraceMeta(context.Background(), "tools/call", map[string]any{}); got["_meta"] != nil {
		t.Errorf("a call outside a trace sends %v", got)
	}
}
