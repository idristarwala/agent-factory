package providers

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/idristarwala/agent-factory/internal/obs"
)

// TokenHandler receives one streamed token or text delta.
type TokenHandler func(delta string)

// Streamer is implemented by providers that can emit tokens as they arrive.
type Streamer interface {
	Stream(ctx context.Context, req Request, onToken TokenHandler) (Response, error)
}

func completeMaybeStream(ctx context.Context, p Provider, req Request, onToken TokenHandler) (Response, error) {
	if onToken != nil {
		if s, ok := p.(Streamer); ok {
			return s.Stream(ctx, req, onToken)
		}
	}
	resp, err := p.Complete(ctx, req)
	if err == nil && onToken != nil && resp.Text != "" {
		onToken(resp.Text)
	}
	return resp, err
}

// CompleteStreaming uses Stream when the provider supports it.
func CompleteStreaming(ctx context.Context, p Provider, req Request, onToken TokenHandler) (Response, error) {
	return completeMaybeStream(ctx, p, req, onToken)
}

func (o *Offline) Stream(ctx context.Context, req Request, onToken TokenHandler) (Response, error) {
	resp, err := o.Complete(ctx, req)
	if err == nil && onToken != nil && resp.Text != "" {
		onToken(resp.Text)
	}
	return resp, err
}

func (c *configErrorProvider) Stream(ctx context.Context, req Request, onToken TokenHandler) (Response, error) {
	return c.Complete(ctx, req)
}

func (p *httpProvider) Stream(ctx context.Context, req Request, onToken TokenHandler) (Response, error) {
	ctx, span := obs.Start(ctx, "llm.stream")
	span.Set("llm.provider", p.kind)
	span.Set("llm.model", p.model)
	defer span.End()
	if req.Purpose == "" || req.Purpose == "propose" {
		AttachProposalSchema(&req)
	}
	prompt := buildPrompt(req)
	useJSON := p.jsonObject && len(req.Tools) == 0
	resp, err := p.streamOnce(ctx, req, prompt, useJSON, onToken)
	if err != nil && useJSON && isResponseFormatReject(err) {
		return p.streamOnce(ctx, req, prompt, false, onToken)
	}
	return resp, err
}

func (p *httpProvider) streamOnce(ctx context.Context, req Request, prompt string, jsonObject bool, onToken TokenHandler) (Response, error) {
	url, payload, headers := p.buildCall(req, prompt, jsonObject)
	enableStream(p.kind, payload, url)
	if p.kind == "gemini" {
		url = strings.Replace(url, ":generateContent", ":streamGenerateContent", 1)
		if !strings.Contains(url, "alt=sse") {
			if strings.Contains(url, "?") {
				url += "&alt=sse"
			} else {
				url += "?alt=sse"
			}
		}
	}
	body, _ := json.Marshal(payload)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return Response{}, &ProviderError{Kind: ErrProvider, Message: p.sanitize(err.Error())}
	}
	for k, v := range headers {
		httpReq.Header.Set(k, v)
	}
	obs.InjectRequest(httpReq)
	httpReq.Header.Set("Accept", "text/event-stream")
	resp, err := p.client.Do(httpReq)
	if err != nil {
		kind := ErrProvider
		if strings.Contains(err.Error(), "deadline") || ctx.Err() != nil {
			kind = ErrTimeout
		}
		return Response{}, &ProviderError{Kind: kind, Message: p.sanitize(err.Error())}
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, _ := readProviderBody(resp.Body, maxProviderBody)
		return Response{}, p.statusError(resp.StatusCode, raw)
	}
	text, usage, finish, err := readSSETokens(p.kind, resp.Body, onToken)
	if err != nil {
		return Response{}, &ProviderError{Kind: ErrInvalid, Message: err.Error()}
	}
	parsed := parseJSONObject(text)
	truncated := finish == "length"
	return Response{Text: text, Parsed: parsed, Truncated: truncated, Usage: usage, FinishReason: finish}, nil
}

func enableStream(kind string, payload any, _ string) {
	m, ok := payload.(map[string]any)
	if !ok {
		return
	}
	switch kind {
	case "gemini":
		// stream is selected by the URL
	default:
		m["stream"] = true
	}
}

func readSSETokens(kind string, r io.Reader, onToken TokenHandler) (string, Usage, string, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 2<<20)
	var text strings.Builder
	var usage Usage
	finish := ""
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, ":") || strings.HasPrefix(line, "event:") {
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			break
		}
		delta, u, fin := extractStreamDelta(kind, []byte(data))
		if delta != "" {
			text.WriteString(delta)
			if onToken != nil {
				onToken(delta)
			}
		}
		if u.TotalTokens > 0 || u.PromptTokens > 0 || u.CompletionTokens > 0 {
			usage = u
		}
		if fin != "" {
			finish = fin
		}
	}
	if err := scanner.Err(); err != nil {
		return text.String(), usage, finish, err
	}
	return text.String(), usage, finish, nil
}

func extractStreamDelta(kind string, raw []byte) (string, Usage, string) {
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		return "", Usage{}, ""
	}
	usage := extractUsage(raw)
	switch kind {
	case "anthropic":
		delta, _ := payload["delta"].(map[string]any)
		text, _ := delta["text"].(string)
		finish, _ := payload["stop_reason"].(string)
		if msg, ok := payload["message"].(map[string]any); ok {
			if u := extractUsage(mustJSON(msg)); u.TotalTokens > 0 {
				usage = u
			}
		}
		return text, usage, finish
	case "gemini":
		cands, _ := payload["candidates"].([]any)
		if len(cands) == 0 {
			return "", usage, ""
		}
		cand, _ := cands[0].(map[string]any)
		finish, _ := cand["finishReason"].(string)
		content, _ := cand["content"].(map[string]any)
		parts, _ := content["parts"].([]any)
		var b strings.Builder
		for _, part := range parts {
			m, _ := part.(map[string]any)
			if t, _ := m["text"].(string); t != "" {
				b.WriteString(t)
			}
		}
		return b.String(), usage, strings.ToLower(finish)
	default:
		choices, _ := payload["choices"].([]any)
		if len(choices) == 0 {
			return "", usage, ""
		}
		choice, _ := choices[0].(map[string]any)
		finish, _ := choice["finish_reason"].(string)
		delta, _ := choice["delta"].(map[string]any)
		text, _ := delta["content"].(string)
		return text, usage, finish
	}
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}
