package runtime

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

const MaxCustomerReplyRetries = 2

const customerReplyRepairPrompt = "Your previous output was empty or only an internal action or decision label. Write the full customer-facing reply now. Do not output a bare action name, decision label, or empty content."

// CustomerReplyFallback is the last reply when the model still returns a bare label.
const CustomerReplyFallback = "I could not complete that reply. Please send the request again."

var customerActionLabels = map[string]bool{
	"respond":        true,
	"reply":          true,
	"response":       true,
	"tool_call":      true,
	"tool_calls":     true,
	"function_call":  true,
	"function_calls": true,
	"action":         true,
	"await_approval": true,
	"cannot_answer":  true,
	"answer_kind":    true,
}

func isRespondActionName(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "respond", "reply", "response":
		return true
	default:
		return false
	}
}

func contentFromRespondArgs(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(raw), &obj); err != nil {
		if !strings.HasPrefix(raw, "{") {
			return raw
		}
		return ""
	}
	return respondContentFromMap(obj)
}

func respondContentFromMap(obj map[string]any) string {
	if obj == nil {
		return ""
	}
	for _, key := range []string{"content", "message", "text", "reply", "response"} {
		if text := strings.TrimSpace(fmt.Sprint(obj[key])); text != "" && text != "<nil>" {
			return text
		}
	}
	if args, ok := obj["arguments"].(map[string]any); ok {
		return respondContentFromMap(args)
	}
	if args, ok := obj["kwargs"].(map[string]any); ok {
		return respondContentFromMap(args)
	}
	return ""
}

func extractRespondReply(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	obj := providers.ExtractJSONObject(text)
	if obj == nil {
		return ""
	}
	name := strings.ToLower(strings.TrimSpace(fmt.Sprint(obj["name"])))
	if name == "" || name == "<nil>" {
		name = strings.ToLower(strings.TrimSpace(fmt.Sprint(obj["action"])))
	}
	if !isRespondActionName(name) && !customerActionLabels[name] {
		return ""
	}
	return respondContentFromMap(obj)
}

func normalizeCustomerReply(text string) string {
	text = strings.TrimSpace(text)
	if extracted := extractRespondReply(text); extracted != "" {
		return extracted
	}
	return text
}

func IsBareCustomerLabel(text string) bool {
	text = strings.TrimSpace(text)
	if text == "" {
		return true
	}
	stripped := strings.Trim(text, "`\"'")
	if customerActionLabels[strings.ToLower(stripped)] {
		return true
	}
	if extracted := extractRespondReply(text); extracted != "" {
		return IsBareCustomerLabel(extracted)
	}
	if obj := providers.ExtractJSONObject(text); obj != nil {
		name := strings.ToLower(strings.TrimSpace(fmt.Sprint(obj["name"])))
		if name == "" || name == "<nil>" {
			name = strings.ToLower(strings.TrimSpace(fmt.Sprint(obj["action"])))
		}
		if customerActionLabels[name] || isRespondActionName(name) {
			return respondContentFromMap(obj) == ""
		}
	}
	return false
}

func splitRespondToolCalls(calls []providers.ToolCall) (reply string, tools []providers.ToolCall) {
	for _, call := range calls {
		if isRespondActionName(call.Function.Name) {
			if text := contentFromRespondArgs(call.Function.Arguments); text != "" && reply == "" {
				reply = text
			}
			continue
		}
		tools = append(tools, call)
	}
	return reply, tools
}

func CustomerReplyFromModel(resp providers.Response) (reply string, tools []providers.ToolCall, ready bool) {
	respondReply, tools := splitRespondToolCalls(resp.ToolCalls)
	if len(tools) > 0 {
		return "", tools, false
	}
	reply = strings.TrimSpace(resp.Text)
	if respondReply != "" {
		reply = respondReply
	} else {
		reply = normalizeCustomerReply(reply)
	}
	if IsBareCustomerLabel(reply) {
		return reply, nil, false
	}
	return reply, nil, true
}

func CustomerReplyRepairMessage() model.ChatMessage {
	return model.ChatMessage{Role: "user", Name: "reply_repair", Content: customerReplyRepairPrompt}
}

func (r *Runner) NoteToolObservation(c model.Case, trace model.ToolTrace) {
	r.host.Event("tool_call", map[string]any{
		"case_id": c.ID, "tool_name": trace.ToolName, "tool_call_id": trace.ToolCallID,
		"is_error": trace.IsError, "duration_ms": trace.DurationMS,
	})
	r.host.Event("tool_result", map[string]any{
		"case_id": c.ID, "tool_name": trace.ToolName, "tool_call_id": trace.ToolCallID,
		"source": toolObservationSource(trace.ToolName), "authority": "none", "tainted": true,
		"is_error": trace.IsError,
	})
}

func toolObservationSource(name string) string {
	if strings.TrimSpace(name) == "" {
		return "tool"
	}
	return "mcp:" + name
}
