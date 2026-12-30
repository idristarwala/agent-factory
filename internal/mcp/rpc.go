package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

const jsonRPCMethodNotFound = -32601

// RPCError is a JSON-RPC error returned by an MCP server.
type RPCError struct {
	Code    int
	Message string
	Data    any
}

func (e *RPCError) Error() string {
	if e == nil {
		return "mcp error"
	}
	if e.Message != "" {
		return fmt.Sprintf("mcp error: %s", e.Message)
	}
	return fmt.Sprintf("mcp error: code %d", e.Code)
}

// IsMethodNotFound reports whether err is a JSON-RPC method-not-found response.
func IsMethodNotFound(err error) bool {
	if err == nil {
		return false
	}
	var rpc *RPCError
	if errors.As(err, &rpc) && rpc != nil {
		if rpc.Code == jsonRPCMethodNotFound {
			return true
		}
		return looksLikeMethodNotFound(rpc.Message)
	}
	return looksLikeMethodNotFound(err.Error())
}

func looksLikeMethodNotFound(msg string) bool {
	lower := strings.ToLower(msg)
	return strings.Contains(lower, "method not found") || strings.Contains(lower, "method_not_found")
}

func rpcErrorFrom(raw any) error {
	if raw == nil {
		return nil
	}
	rpc := &RPCError{Message: fmt.Sprint(raw)}
	switch typed := raw.(type) {
	case map[string]any:
		rpc.Code = rpcCode(typed["code"])
		if msg := strings.TrimSpace(fmt.Sprint(typed["message"])); msg != "" && msg != "<nil>" {
			rpc.Message = msg
		}
		rpc.Data = typed["data"]
	case string:
		rpc.Message = typed
	}
	if rpc.Message == "" {
		rpc.Message = fmt.Sprint(raw)
	}
	return rpc
}

func rpcCode(v any) int {
	switch typed := v.(type) {
	case int:
		return typed
	case int64:
		return int(typed)
	case float64:
		return int(typed)
	case json.Number:
		n, _ := typed.Int64()
		return int(n)
	case string:
		var n int
		_, _ = fmt.Sscanf(typed, "%d", &n)
		return n
	default:
		return 0
	}
}

func methodNotFoundError(method string) error {
	return &RPCError{Code: jsonRPCMethodNotFound, Message: "Method not found: " + method}
}

func optionalCapabilityMethod(method string) bool {
	switch method {
	case "resources/list", "resources/read", "resources/subscribe", "resources/unsubscribe", "resources/templates/list",
		"prompts/list", "prompts/get", "logging/setLevel", "completion/complete", "ping":
		return true
	default:
		return strings.HasPrefix(method, "resources/") || strings.HasPrefix(method, "prompts/")
	}
}
