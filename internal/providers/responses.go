package providers

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// responsesKind selects the wire format of OpenAI's Responses API.
const responsesKind = "openai-responses"

// wire is the format one call is sent in. From GPT-5.4, OpenAI's Chat
// Completions accepts tools only without reasoning, and its Responses API
// takes both. xAI hands out Grok's reasoning only on its Responses API. OpenAI
// and xAI search the web only there.
func (p *httpProvider) wire(req Request) string {
	if req.WebSearch && (p.searcher() == "openai" || p.searcher() == "xai") {
		return responsesKind
	}
	if len(req.Tools) > 0 && (p.name == "openai" && gptFrom(p.model, 5, 4) || p.grokReasons()) {
		return responsesKind
	}
	return p.kind
}

func (p *httpProvider) grokReasons() bool {
	return p.name == "xai" && ofFamily(p.model, "grok-4.3", "grok-4.5", "grok-4.6", "grok-4.7", "grok-5")
}

// gptFrom reports whether a model is this GPT version or a later one, such as
// gpt-5.6-luna for 5.4.
func gptFrom(model string, major, minor int) bool {
	id := strings.ToLower(strings.TrimSpace(model))
	id, ok := strings.CutPrefix(id[strings.LastIndex(id, "/")+1:], "gpt-")
	if !ok {
		return false
	}
	version, _, _ := strings.Cut(id, "-")
	first, second, _ := strings.Cut(version, ".")
	a, err := strconv.Atoi(first)
	if err != nil {
		return false
	}
	b, _ := strconv.Atoi(second)
	return a > major || (a == major && b >= minor)
}

func (p *httpProvider) responsesPayload(req Request, prompt string) map[string]any {
	tools := make([]map[string]any, 0, len(req.Tools))
	for _, tool := range req.Tools {
		params := tool.Function.Parameters
		if params == nil {
			params = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		tools = append(tools, map[string]any{
			"type": "function", "name": tool.Function.Name, "description": tool.Function.Description,
			"parameters": params, "strict": false,
		})
	}
	payload := map[string]any{
		"model": p.model, "input": p.responsesInput(req, prompt), "tools": tools,
		"max_output_tokens": p.tokenBudget(req), "store": false,
	}
	if req.WebSearch {
		payload["tools"] = []map[string]any{{"type": "web_search"}}
		if p.name == "xai" {
			payload["max_turns"] = maxSearches
		} else {
			payload["max_tool_calls"] = maxSearches
		}
	}
	if p.formatWithTools(req) {
		format := nativeJSONSchema(req)
		format["type"] = "json_schema"
		payload["text"] = map[string]any{"format": format}
	}
	if system := providerSystemPrompt(req); system != "" && len(req.Messages) > 0 {
		if p.name == "xai" {
			// xAI documents a system message, not instructions.
			payload["input"] = append([]any{map[string]any{"role": "system", "content": system}}, p.responsesInput(req, prompt)...)
		} else {
			payload["instructions"] = system
		}
	}
	if p.grokReasons() {
		payload["include"] = []string{"reasoning.encrypted_content"}
	}
	if effort := p.effort(req); effort != "" {
		payload["reasoning"] = map[string]any{"effort": effort}
	}
	applySampling(payload, req, responsesKind, p.model)
	return payload
}

func (p *httpProvider) responsesInput(req Request, prompt string) []any {
	messages := req.Messages
	if len(messages) == 0 {
		messages = []Message{{Role: "user", Content: prompt}}
	}
	lastUser := -1
	for i, msg := range messages {
		if msg.Role == "user" {
			lastUser = i
		}
	}
	var out []any
	for i, msg := range messages {
		switch msg.Role {
		case "system":
		case "tool":
			out = append(out, map[string]any{"type": "function_call_output", "call_id": msg.ToolCallID, "output": msg.Content})
		case "assistant":
			out = append(out, p.responsesTurn(msg)...)
		default:
			parts := []any{map[string]any{"type": "input_text", "text": msg.Content}}
			if i == lastUser {
				for _, img := range req.Images {
					if strings.TrimSpace(img.URL) != "" {
						parts = append(parts, map[string]any{"type": "input_image", "image_url": img.URL})
					}
				}
			}
			out = append(out, map[string]any{"role": "user", "content": parts})
		}
	}
	return out
}

// responsesTurn rebuilds what the model returned, in the same order. Its
// encrypted reasoning comes from the tool calls, the rest from the message.
func (p *httpProvider) responsesTurn(msg Message) []any {
	var out []any
	said := msg.Content == ""
	say := func(phase any) {
		if said {
			return
		}
		said = true
		item := map[string]any{"role": "assistant", "content": msg.Content}
		if phase != nil {
			item["phase"] = phase
		}
		out = append(out, item)
	}
	for i, call := range msg.ToolCalls {
		for _, item := range thoughtsBefore(call, p.model) {
			if item["type"] == "message" {
				say(item["phase"])
			} else {
				out = append(out, item)
			}
		}
		if i == 0 {
			say(nil)
		}
		out = append(out, map[string]any{
			"type": "function_call", "call_id": call.ID, "name": call.Function.Name, "arguments": call.Function.Arguments,
		})
	}
	say(nil)
	return out
}

// openaiThoughts is what came before a tool call: reasoning items as OpenAI
// sent them, and the place and phase of a message without its text. Only the
// model that wrote the reasoning gets it back, or any Grok model for Grok's. Model is the dated id from the
// reply, such as gpt-6-luna-2026-10-01 for gpt-6-luna.
type openaiThoughts struct {
	Model string           `json:"model"`
	Items []map[string]any `json:"items"`
}

const openaiThoughtPrefix = "openai:"

func thoughtsBefore(call ToolCall, model string) []map[string]any {
	raw, ok := strings.CutPrefix(call.ThoughtSignature, openaiThoughtPrefix)
	if !ok {
		return nil
	}
	var thoughts openaiThoughts
	if json.Unmarshal([]byte(raw), &thoughts) != nil {
		return nil
	}
	// xAI ties reasoning to the team, not to the model.
	if !strings.HasPrefix(thoughts.Model, model) && !(ofFamily(model, "grok") && ofFamily(thoughts.Model, "grok")) {
		return nil
	}
	return thoughts.Items
}

// withoutForeignThoughts drops reasoning that only OpenAI, Grok or Claude can read,
// for a case that moved to another provider.
func withoutForeignThoughts(calls []ToolCall) []ToolCall {
	out := make([]ToolCall, len(calls))
	for i, call := range calls {
		if strings.HasPrefix(call.ThoughtSignature, openaiThoughtPrefix) || strings.HasPrefix(call.ThoughtSignature, claudeThoughtPrefix) {
			call.ThoughtSignature = ""
		}
		out[i] = call
	}
	return out
}

func extractResponses(doc map[string]any) (string, bool, []ToolCall, string, error) {
	status, _ := doc["status"].(string)
	if status == "failed" || status == "cancelled" {
		detail, _ := doc["error"].(map[string]any)
		return "", false, nil, "", fmt.Errorf("openai response %s: %s", status, firstNonEmpty(fmtString(detail["message"]), fmtString(detail["code"]), "no reason given"))
	}
	output, _ := doc["output"].([]any)
	if len(output) == 0 && status != "incomplete" {
		return "", false, nil, "", fmt.Errorf("empty openai response")
	}
	var texts []string
	var calls []ToolCall
	var before []map[string]any
	for _, raw := range output {
		item, _ := raw.(map[string]any)
		switch item["type"] {
		case "reasoning":
			before = append(before, item)
		case "message":
			place := map[string]any{"type": "message"}
			if phase := item["phase"]; phase != nil {
				place["phase"] = phase
			}
			before = append(before, place)
			if text := openaiMessageText(item["content"]); text != "" {
				texts = append(texts, text)
			}
		case "function_call":
			// A cut-off call has incomplete arguments.
			if item["status"] == "incomplete" {
				continue
			}
			call := ToolCall{ID: fmtString(item["call_id"]), Type: "function", Function: ToolCallFunction{Name: fmtString(item["name"]), Arguments: fmtString(item["arguments"])}}
			if len(before) > 0 {
				call.ThoughtSignature = openaiThoughtPrefix + string(mustJSON(openaiThoughts{Model: fmtString(doc["model"]), Items: before}))
				before = nil
			}
			calls = append(calls, call)
		}
	}
	finish := "stop"
	if len(calls) > 0 {
		finish = "tool_calls"
	}
	if status == "incomplete" {
		details, _ := doc["incomplete_details"].(map[string]any)
		finish = firstNonEmpty(fmtString(details["reason"]), status)
		if finish == "max_output_tokens" {
			finish = "length"
		}
	}
	return strings.Join(texts, "\n"), finish == "length", calls, finish, nil
}
