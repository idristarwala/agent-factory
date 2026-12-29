package providers

import (
	"fmt"
	"strings"
)

const skippedToolResult = `{"error":"tool call cancelled or skipped without a result"}`

// ValidateToolPairing reports whether every assistant tool call is followed by
// exactly one matching tool result before the next assistant or user message.
func ValidateToolPairing(messages []Message) error {
	i := 0
	for i < len(messages) {
		msg := messages[i]
		if msg.Role == "tool" {
			return fmt.Errorf("tool result %q has no preceding assistant tool call", firstNonEmpty(msg.ToolCallID, msg.Name))
		}
		if msg.Role != "assistant" || len(msg.ToolCalls) == 0 {
			i++
			continue
		}
		want := make([]string, 0, len(msg.ToolCalls))
		seen := map[string]int{}
		for _, call := range msg.ToolCalls {
			id := toolCallKey(call)
			if id == "" {
				return fmt.Errorf("assistant tool call is missing an id")
			}
			seen[id]++
			if seen[id] > 1 {
				return fmt.Errorf("duplicate assistant tool call id %q", id)
			}
			want = append(want, id)
		}
		i++
		got := map[string]int{}
		unnamed := 0
		toolCount := 0
		for i < len(messages) && messages[i].Role == "tool" {
			toolCount++
			id := strings.TrimSpace(messages[i].ToolCallID)
			if id == "" {
				unnamed++
				i++
				continue
			}
			got[id]++
			i++
		}
		missing := missingCallIDs(want, got)
		if unnamed > 0 && len(missing) > 0 {
			fill := unnamed
			if fill > len(missing) {
				fill = len(missing)
			}
			missing = missing[fill:]
		}
		if len(missing) > 0 || toolCount < len(want) {
			ids := missing
			if len(ids) == 0 {
				ids = want
			}
			return fmt.Errorf("tool call(s) %s got no result before the next assistant message", strings.Join(ids, ", "))
		}
	}
	return nil
}

// RepairToolPairing rewrites history so every assistant tool call has exactly
// one matching result immediately after that assistant turn. Missing results
// become explicit error stubs. Tool results that arrived early, late, or after
// a later assistant turn are moved back beside their call.
func RepairToolPairing(messages []Message) []Message {
	if len(messages) == 0 {
		return messages
	}
	messages = assignUniqueToolCallIDs(messages)
	results := map[string]Message{}
	var unnamed []Message
	for _, msg := range messages {
		if msg.Role != "tool" {
			continue
		}
		id := strings.TrimSpace(msg.ToolCallID)
		if id == "" {
			unnamed = append(unnamed, msg)
			continue
		}
		if _, exists := results[id]; !exists {
			results[id] = msg
		}
	}
	unnamedIdx := 0
	out := make([]Message, 0, len(messages)+4)
	for _, msg := range messages {
		if msg.Role == "tool" {
			continue
		}
		out = append(out, msg)
		if msg.Role != "assistant" || len(msg.ToolCalls) == 0 {
			continue
		}
		for _, call := range msg.ToolCalls {
			id := toolCallKey(call)
			if res, ok := results[id]; ok {
				if res.Name == "" {
					res.Name = call.Function.Name
				}
				if res.ToolCallID == "" {
					res.ToolCallID = id
				}
				out = append(out, res)
				delete(results, id)
				continue
			}
			if unnamedIdx < len(unnamed) {
				res := unnamed[unnamedIdx]
				unnamedIdx++
				res.ToolCallID = id
				if res.Name == "" {
					res.Name = call.Function.Name
				}
				out = append(out, res)
				continue
			}
			out = append(out, Message{
				Role: "tool", Name: call.Function.Name, ToolCallID: id, Content: skippedToolResult,
			})
		}
	}
	if unnamedIdx < len(unnamed) {
		insertAt := len(out)
		for j := len(out) - 1; j >= 0; j-- {
			if out[j].Role == "tool" {
				insertAt = j + 1
				break
			}
			if out[j].Role == "assistant" && len(out[j].ToolCalls) > 0 {
				break
			}
		}
		rest := append([]Message{}, unnamed[unnamedIdx:]...)
		out = append(out[:insertAt], append(rest, out[insertAt:]...)...)
	}
	return out
}

func assignUniqueToolCallIDs(messages []Message) []Message {
	out := make([]Message, len(messages))
	copy(out, messages)
	seen := map[string]int{}
	seq := 0
	for i, msg := range out {
		if msg.Role != "assistant" || len(msg.ToolCalls) == 0 {
			continue
		}
		calls := append([]ToolCall{}, msg.ToolCalls...)
		for j, call := range calls {
			id := strings.TrimSpace(call.ID)
			if id == "" || seen[id] > 0 {
				seq++
				id = fmt.Sprintf("call_%d", seq)
				for seen[id] > 0 {
					seq++
					id = fmt.Sprintf("call_%d", seq)
				}
				call.ID = id
				calls[j] = call
			}
			seen[id]++
		}
		msg.ToolCalls = calls
		out[i] = msg
	}
	return out
}

func toolCallKey(call ToolCall) string {
	if id := strings.TrimSpace(call.ID); id != "" {
		return id
	}
	return strings.TrimSpace(call.Function.Name)
}

func missingCallIDs(want []string, got map[string]int) []string {
	var missing []string
	for _, id := range want {
		if got[id] == 0 {
			missing = append(missing, id)
		}
	}
	return missing
}
