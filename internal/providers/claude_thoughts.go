package providers

import (
	"encoding/json"
	"strings"
)

// claudeThoughtPrefix marks Claude's reasoning in ToolCall.ThoughtSignature. It
// holds the reasoning and text that came before the call as Claude sent them. On
// the last call, a tool_use block stands for the call and Claude's closing text
// follows it.
const claudeThoughtPrefix = "anthropic:"

// packClaudeThoughts stores a reply's blocks on its calls when Claude reasoned
// in it. Each tool_use block stands for the next call.
func packClaudeThoughts(calls []ToolCall, blocks []map[string]any) {
	// A turn can't end with reasoning.
	for n := len(blocks); n > 0 && blocks[n-1]["type"] != "text" && blocks[n-1]["type"] != "tool_use"; n-- {
		blocks = blocks[:n-1]
	}
	reasoned := false
	for _, block := range blocks {
		reasoned = reasoned || block["type"] == "thinking" || block["type"] == "redacted_thinking"
	}
	if !reasoned {
		return
	}
	start, next := 0, 0
	for i, block := range blocks {
		if block["type"] != "tool_use" || next >= len(calls) {
			continue
		}
		part := blocks[start:i]
		if next == len(calls)-1 && i < len(blocks)-1 {
			part = blocks[start:]
		}
		if len(part) > 0 {
			calls[next].ThoughtSignature = claudeThoughtPrefix + string(mustJSON(part))
		}
		start = i + 1
		next++
	}
}

func claudeThoughtsBefore(call ToolCall) []map[string]any {
	raw, ok := strings.CutPrefix(call.ThoughtSignature, claudeThoughtPrefix)
	if !ok {
		return nil
	}
	var blocks []map[string]any
	_ = json.Unmarshal([]byte(raw), &blocks)
	return blocks
}

// claudeTurn rebuilds a reply that called tools. With thoughts it has the blocks
// and the order Claude wrote. If the message's text is no longer what Claude
// wrote, the reasoning does not fit it, so the text goes first without it.
func claudeTurn(msg Message, thoughts bool) []map[string]any {
	use := func(call ToolCall) map[string]any {
		var args any
		_ = json.Unmarshal([]byte(call.Function.Arguments), &args)
		if args == nil {
			args = map[string]any{}
		}
		return map[string]any{"type": "tool_use", "id": call.ID, "name": call.Function.Name, "input": args}
	}
	if thoughts {
		var content []map[string]any
		var said strings.Builder
		kept := false
		for _, call := range msg.ToolCalls {
			placed := false
			for _, block := range claudeThoughtsBefore(call) {
				switch block["type"] {
				case "tool_use":
					placed = true
					content = append(content, use(call))
				case "text":
					text := fmtString(block["text"])
					said.WriteString(text)
					// The API refuses blank text.
					if strings.TrimSpace(text) != "" {
						content = append(content, block)
					}
				default:
					kept = true
					content = append(content, block)
				}
			}
			if !placed {
				content = append(content, use(call))
			}
		}
		// Replies join text blocks with or without a line break.
		if kept && strings.Join(strings.Fields(said.String()), "") == strings.Join(strings.Fields(msg.Content), "") {
			return content
		}
	}
	var content []map[string]any
	if msg.Content != "" {
		content = append(content, map[string]any{"type": "text", "text": msg.Content})
	}
	for _, call := range msg.ToolCalls {
		content = append(content, use(call))
	}
	return content
}

// keepClaudeThoughts reports whether Claude's reasoning goes back with the tool
// results. Claude ties its reasoning to everything sent before it, and the
// factory may shorten or change earlier turns. So the request asks the API to
// leave out reasoning that no longer fits instead of refusing the call. The API
// also leaves out what another Claude model wrote when this one can't read it.
func (p *httpProvider) keepClaudeThoughts(payload map[string]any, req Request, headers map[string]string) bool {
	thinking, _ := payload["thinking"].(map[string]any)
	_, major, minor, adaptive := claudeVersion(p.model)
	if !adaptive || thinking["type"] == "disabled" {
		return false
	}
	for _, msg := range req.Messages {
		for _, call := range msg.ToolCalls {
			if len(claudeThoughtsBefore(call)) == 0 {
				continue
			}
			// Models before 5.1 do not check, and may not know the setting.
			if major < 5 || (major == 5 && minor == 0) {
				return true
			}
			payload["thinking"] = map[string]any{"type": "adaptive", "block_binding": map[string]any{"prefix_mismatch_behavior": "drop_block"}}
			addBeta(headers, "thinking-binding-controls-2026-08-01")
			return true
		}
	}
	return false
}

func addBeta(headers map[string]string, name string) {
	if on := headers["anthropic-beta"]; on != "" {
		name = on + "," + name
	}
	headers["anthropic-beta"] = name
}
