package providers

import (
	"encoding/json"
	"strings"
)

// claudeThoughtPrefix marks Claude's reasoning in ToolCall.ThoughtSignature. It
// holds the blocks that came before the call as Claude sent them, and the place
// of its text without the text itself.
const claudeThoughtPrefix = "anthropic:"

func packClaudeThoughts(blocks []map[string]any) string {
	for _, block := range blocks {
		if block["type"] != "text" {
			return claudeThoughtPrefix + string(mustJSON(blocks))
		}
	}
	return ""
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

// keepClaudeThoughts reports whether Claude's reasoning goes back with the tool
// results. Claude ties its reasoning to everything sent before it, and the
// factory may shorten or change earlier turns. So the request asks the API to
// leave out reasoning that no longer fits instead of refusing the call. The API
// also leaves out what another Claude model wrote when this one can't read it.
func (p *httpProvider) keepClaudeThoughts(payload map[string]any, req Request, headers map[string]string) bool {
	thinking, _ := payload["thinking"].(map[string]any)
	if _, _, _, adaptive := claudeVersion(p.model); !adaptive || thinking["type"] == "disabled" {
		return false
	}
	for _, msg := range req.Messages {
		for _, call := range msg.ToolCalls {
			if len(claudeThoughtsBefore(call)) == 0 {
				continue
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
