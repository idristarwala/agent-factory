package mcp

import (
	"context"

	"github.com/idristarwala/agent-factory/internal/obs"
)

// startCall starts the client span of one MCP request, named after the method
// and its tool, prompt or resource as the OpenTelemetry MCP conventions ask.
func (c *Client) startCall(ctx context.Context, method string, params map[string]any) (context.Context, *obs.Span) {
	name, attrs := "mcp."+method, []any{"mcp.method.name", method, "network.transport", c.networkTransport()}
	switch method {
	case "tools/call":
		tool, _ := params["name"].(string)
		attrs = append(attrs, "gen_ai.operation.name", "execute_tool", "gen_ai.tool.name", tool)
	case "prompts/get":
		prompt, _ := params["name"].(string)
		attrs = append(attrs, "gen_ai.prompt.name", prompt)
	}
	return obs.Start(ctx, name, obs.WithKind(obs.KindClient), obs.WithAttrs(attrs...))
}

func (c *Client) networkTransport() string {
	if c.Transport == "http" || c.Transport == "streamable-http" {
		return "tcp"
	}
	return "pipe"
}

func endCall(span *obs.Span, out any, err error) {
	if err != nil {
		span.FailErr(err)
	} else if result, ok := out.(map[string]any); ok {
		if failed, _ := result["isError"].(bool); failed {
			span.Fail("tool_error", "the MCP tool reported an error")
		}
	}
	span.End()
}

// withTraceMeta adds the trace to params._meta, where an MCP server on any
// transport can read it. Only requests that do work for a case carry it.
func withTraceMeta(ctx context.Context, method string, params map[string]any) map[string]any {
	switch method {
	case "tools/call", "resources/read", "prompts/get":
	default:
		return params
	}
	carrier := obs.Carrier(ctx)
	if len(carrier) == 0 {
		return params
	}
	out := make(map[string]any, len(params)+1)
	for key, value := range params {
		out[key] = value
	}
	meta := map[string]any{}
	if existing, ok := params["_meta"].(map[string]any); ok {
		for key, value := range existing {
			meta[key] = value
		}
	}
	for key, value := range carrier {
		meta[key] = value
	}
	out["_meta"] = meta
	return out
}
