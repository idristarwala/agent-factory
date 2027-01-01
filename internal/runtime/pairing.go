package runtime

import (
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/llm"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

const skippedToolResult = `{"error":"tool call cancelled or skipped without a result"}`

func skippedToolTrace(turn int, call providers.ToolCall, reason string) model.ToolTrace {
	return model.ToolTrace{
		Turn: turn, ToolName: call.Function.Name, ToolCallID: call.ID,
		IsError: true, Result: reason,
	}
}

func skippedToolMessage(call providers.ToolCall, reason string) model.ChatMessage {
	return stampMessage(model.ChatMessage{
		Role: "tool", Name: call.Function.Name, ToolCallID: call.ID, Content: reason,
	}, "engine", llm.AuthorityNone)
}

func appendSkippedToolCalls(messages []model.ChatMessage, traces []model.ToolTrace, turn int, calls []providers.ToolCall, reason string) ([]model.ChatMessage, []model.ToolTrace) {
	for _, call := range calls {
		traces = append(traces, skippedToolTrace(turn, call, reason))
		messages = append(messages, skippedToolMessage(call, reason))
	}
	return messages, traces
}

func repairChatToolPairing(messages []model.ChatMessage) []model.ChatMessage {
	if len(messages) == 0 {
		return messages
	}
	results := map[string]model.ChatMessage{}
	for _, msg := range messages {
		if msg.Role != "tool" {
			continue
		}
		id := strings.TrimSpace(msg.ToolCallID)
		if id == "" {
			continue
		}
		if _, exists := results[id]; !exists {
			results[id] = msg
		}
	}
	out := make([]model.ChatMessage, 0, len(messages)+2)
	for _, msg := range messages {
		if msg.Role == "tool" {
			continue
		}
		out = append(out, msg)
		if msg.Role != "assistant" || len(msg.ToolCalls) == 0 {
			continue
		}
		for _, call := range msg.ToolCalls {
			id := strings.TrimSpace(call.ID)
			if id == "" {
				id = call.Function.Name
			}
			if res, ok := results[id]; ok {
				if res.ToolCallID == "" {
					res.ToolCallID = id
				}
				if res.Name == "" {
					res.Name = call.Function.Name
				}
				out = append(out, res)
				delete(results, id)
				continue
			}
			out = append(out, skippedToolMessage(providers.ToolCall{
				ID: id, Function: providers.ToolCallFunction{Name: call.Function.Name, Arguments: call.Function.Arguments},
			}, skippedToolResult))
		}
	}
	return out
}

func chatToolPairingError(messages []model.ChatMessage) error {
	return providers.ValidateToolPairing(toProviderMessages(messages))
}

func missingBatchResults(messages []model.ChatMessage, calls []providers.ToolCall) []providers.ToolCall {
	have := map[string]bool{}
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == "tool" {
			have[messages[i].ToolCallID] = true
			continue
		}
		break
	}
	var missing []providers.ToolCall
	for _, call := range calls {
		if !have[call.ID] {
			missing = append(missing, call)
		}
	}
	return missing
}

func formatSkippedReason(kind string) string {
	if strings.TrimSpace(kind) == "" {
		return skippedToolResult
	}
	return fmt.Sprintf(`{"error":"tool call cancelled or skipped without a result","reason":%q}`, kind)
}
