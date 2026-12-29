package providers

import "strings"

const assistantContinuePrompt = "Continue from the previous assistant response."

// SupportsAssistantPrefill reports whether a provider adapter may end a request
// on an assistant message. The default is false for OpenRouter-routed Gemini,
// Anthropic Haiku, and every other current adapter.
func SupportsAssistantPrefill(kind, model string) bool {
	_ = kind
	_ = model
	return false
}

func (p *httpProvider) SupportsAssistantPrefill() bool {
	if p == nil {
		return false
	}
	return SupportsAssistantPrefill(p.kind, p.model)
}

func (o *Offline) SupportsAssistantPrefill() bool { return false }

// NormalizeMessages rewrites a conversation so it never ends on an assistant
// message unless the provider supports prefill. Consecutive assistant messages
// are merged, empty trailing assistant messages are dropped, every assistant
// tool call is paired with exactly one tool result, and a non-empty trailing
// assistant turn is followed by a user continuation when prefill is unsupported.
func NormalizeMessages(messages []Message, supportsPrefill bool) []Message {
	if len(messages) == 0 {
		return messages
	}
	merged := make([]Message, 0, len(messages))
	for _, msg := range messages {
		msg.Role = strings.TrimSpace(msg.Role)
		if msg.Role == "" {
			msg.Role = "user"
		}
		if n := len(merged); n > 0 && merged[n-1].Role == "assistant" && msg.Role == "assistant" && len(merged[n-1].ToolCalls) == 0 && len(msg.ToolCalls) == 0 {
			if merged[n-1].Content == "" {
				merged[n-1].Content = msg.Content
			} else if msg.Content != "" {
				merged[n-1].Content = strings.TrimSpace(merged[n-1].Content + "\n" + msg.Content)
			}
			continue
		}
		merged = append(merged, msg)
	}
	merged = RepairToolPairing(merged)
	if supportsPrefill || len(merged) == 0 {
		return merged
	}
	last := merged[len(merged)-1]
	if last.Role != "assistant" {
		return merged
	}
	if strings.TrimSpace(last.Content) == "" && len(last.ToolCalls) == 0 {
		trimmed := merged[:len(merged)-1]
		if err := ValidateToolPairing(trimmed); err != nil {
			return RepairToolPairing(trimmed)
		}
		return trimmed
	}
	return append(merged, Message{Role: "user", Content: assistantContinuePrompt})
}

func normalizeRequest(req Request, supportsPrefill bool) (Request, error) {
	req.Messages = NormalizeMessages(req.Messages, supportsPrefill)
	if err := ValidateToolPairing(req.Messages); err != nil {
		req.Messages = RepairToolPairing(req.Messages)
		if err = ValidateToolPairing(req.Messages); err != nil {
			return req, &ProviderError{Kind: ErrInvalid, Message: "tool call pairing: " + err.Error()}
		}
	}
	if !supportsPrefill && len(req.Messages) > 0 && req.Messages[len(req.Messages)-1].Role == "assistant" {
		return req, &ProviderError{Kind: ErrInvalid, Message: "request ends on an assistant message"}
	}
	return req, nil
}
