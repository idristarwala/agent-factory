package providers

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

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
	p = p.forRequest(req)
	if req.WebSearch {
		return p.Complete(ctx, req)
	}
	breaker := DefaultBreaker(p.kind + ":" + p.model)
	if err := breaker.Allow(); err != nil {
		return Response{}, &ProviderError{Kind: ErrProvider, Message: err.Error()}
	}
	ctx, lost := countUnanswered(ctx)
	resp, err := p.streamWithLearning(ctx, req, onToken, false)
	lost.addTo(&resp.Usage)
	if err != nil {
		breaker.Failure()
		return resp, err
	}
	breaker.Success()
	return resp, nil
}

func (p *httpProvider) streamWithLearning(ctx context.Context, req Request, onToken TokenHandler, adapted bool) (Response, error) {
	req = ApplyKnownFacts(p.kind, p.model, req)
	if DefaultModelFacts().Has(p.kind, p.model, CapStream) {
		return p.completeWithLearning(ctx, req, adapted)
	}
	resp, err := p.streamUnguarded(ctx, req, onToken)
	if err == nil || adapted {
		return resp, err
	}
	capability, detail, window := ClassifyRefusal(err)
	if capability == "" {
		return resp, err
	}
	first := DefaultModelFacts().Record(ModelFact{Provider: p.kind, Model: p.model, Capability: capability, Detail: detail, ContextWindow: window})
	if first {
		obs.Logger(ctx).Info("learned model capability constraint", "provider", p.kind, "model", p.model, "capability", capability)
	}
	if capability == CapStream {
		return p.completeWithLearning(ctx, req, true)
	}
	return p.streamWithLearning(ctx, AdaptRequest(req, capability, window), onToken, true)
}

func (p *httpProvider) streamUnguarded(ctx context.Context, req Request, onToken TokenHandler) (Response, error) {
	ctx, call := p.startCall(ctx, req, true)
	resp, err := p.streamCall(ctx, req, onToken)
	call.finish(resp, err)
	return resp, err
}

func (p *httpProvider) streamCall(ctx context.Context, req Request, onToken TokenHandler) (Response, error) {
	normalized, err := normalizeRequest(req, p.SupportsAssistantPrefill())
	if err != nil {
		return Response{}, err
	}
	req = normalized
	if req.Purpose == "" || req.Purpose == "propose" {
		AttachProposalSchema(&req)
	}
	prompt := buildPrompt(req)
	useJSON := p.jsonObject && (len(req.Tools) == 0 || p.formatWithTools(req))
	resp, err := p.streamWithRetry(ctx, req, prompt, useJSON, onToken)
	if err != nil && p.formatWithTools(req) && isResponseFormatReject(err) {
		req.JSONSchema, useJSON = nil, false
		return p.streamWithRetry(ctx, req, prompt, false, onToken)
	} else if err != nil && len(req.Tools) == 0 && req.JSONSchema != nil && isResponseFormatReject(err) {
		plain := req
		plain.JSONSchema = nil
		if p.jsonObject {
			resp, err = p.streamWithRetry(ctx, plain, prompt, true, onToken)
			if err != nil && isResponseFormatReject(err) {
				resp, err = p.streamWithRetry(ctx, req, prompt, false, onToken)
			}
		} else {
			resp, err = p.streamWithRetry(ctx, plain, prompt, false, onToken)
		}
	} else if err != nil && useJSON && isResponseFormatReject(err) {
		return p.streamWithRetry(ctx, req, prompt, false, onToken)
	}
	return resp, err
}

// maxStreamBody bounds one streamed reply. It is larger than maxProviderBody
// because each token arrives in its own event.
const maxStreamBody = 64 << 20

// streamRefusal is the status of a reply that was refused before it streamed.
type streamRefusal struct {
	status     int
	retryAfter string
}

func (p *httpProvider) streamWithRetry(ctx context.Context, req Request, prompt string, jsonObject bool, onToken TokenHandler) (Response, error) {
	attempts := max(p.retries+1, 1)
	emitted := false
	handler := onToken
	if onToken != nil {
		handler = func(delta string) {
			emitted = true
			onToken(delta)
		}
	}
	for attempt := 0; ; attempt++ {
		resp, refusal, err := p.streamOnce(ctx, req, prompt, jsonObject, handler)
		if err == nil {
			return resp, nil
		}
		// A retry after the caller has seen tokens would send them twice.
		if emitted || ctx.Err() != nil || attempt >= attempts-1 || !(retryableStatus(refusal.status) || transientReadError(err)) {
			return Response{}, err
		}
		noteRetry(ctx, err)
		if waitErr := p.sleep(ctx, backoffDuration(attempt, refusal.status, refusal.retryAfter)); waitErr != nil {
			return Response{}, &ProviderError{Kind: ErrTimeout, Message: waitErr.Error()}
		}
	}
}

func (p *httpProvider) streamOnce(ctx context.Context, req Request, prompt string, jsonObject bool, onToken TokenHandler) (Response, streamRefusal, error) {
	url, payload, headers := p.buildCall(req, prompt, jsonObject)
	payload = p.attachCacheKey(ctx, payload)
	enableStream(p.wire(req), payload, url)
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
		return Response{}, streamRefusal{}, &ProviderError{Kind: ErrProvider, Message: p.sanitize(err.Error())}
	}
	for k, v := range headers {
		httpReq.Header.Set(k, v)
	}
	obs.InjectRequest(httpReq)
	httpReq.Header.Set("Accept", "text/event-stream")
	httpReq, wrote := noteSent(httpReq)
	sent := time.Now()
	resp, err := p.clientFor(req).Do(httpReq)
	if err != nil {
		if wrote.Load() {
			p.noteUnanswered(ctx, req)
		}
		kind := ErrProvider
		if strings.Contains(err.Error(), "deadline") || ctx.Err() != nil {
			kind = ErrTimeout
		}
		obs.IncProviderError(p.kind)
		return Response{}, streamRefusal{}, &ProviderError{Kind: kind, Message: p.sanitize(err.Error())}
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if mayBeBilled(resp.StatusCode) {
			p.noteUnanswered(ctx, req)
		}
		raw, _ := readProviderBody(resp.Body, maxProviderBody)
		if resp.StatusCode == http.StatusTooManyRequests {
			obs.IncProvider429(p.kind)
		} else {
			obs.IncProviderError(p.kind)
		}
		return Response{}, streamRefusal{status: resp.StatusCode, retryAfter: resp.Header.Get("Retry-After")}, p.statusError(resp.StatusCode, raw)
	}
	text, usage, finish, toolCalls, err := readSSETokens(p.wire(req), watchStream(ctx, &cappedReader{r: resp.Body, left: maxStreamBody}, sent), onToken)
	if err != nil {
		// A stream that broke off has reported only part of its tokens.
		p.noteUnanswered(ctx, req)
		return Response{}, streamRefusal{}, &ProviderError{Kind: ErrInvalid, Message: err.Error()}
	}
	usage.AdjustUSD = priceAdjustment(p.model, usage)
	parsed := parseJSONObject(text)
	truncated := finish == "length" || finish == "max_tokens"
	return Response{Text: text, Parsed: parsed, Truncated: truncated, Usage: usage, FinishReason: finish, ToolCalls: toolCalls}, streamRefusal{}, nil
}

// cappedReader fails once more than left bytes have been read.
type cappedReader struct {
	r    io.Reader
	left int64
}

func (c *cappedReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.left -= int64(n)
	if c.left < 0 {
		return 0, fmt.Errorf("provider stream exceeded %d bytes", int64(maxStreamBody))
	}
	return n, err
}

func enableStream(kind string, payload any, _ string) {
	m, ok := payload.(map[string]any)
	if !ok {
		return
	}
	switch kind {
	case "gemini":
		// stream is selected by the URL
	case "anthropic", responsesKind:
		m["stream"] = true
	default:
		m["stream"] = true
		m["stream_options"] = map[string]any{"include_usage": true}
	}
}

type streamToolAcc struct {
	calls     []ToolCall
	index     map[int]int
	geminiSeq int
	// wrote is Claude's reply in order, and blocks finds its open reasoning and
	// text blocks by index.
	wrote  []map[string]any
	blocks map[int]map[string]any
	// done and err are set by the last event of an OpenAI response.
	done bool
	err  error
}

func (a *streamToolAcc) openaiDelta(raw any) {
	items, _ := raw.([]any)
	for _, item := range items {
		m, _ := item.(map[string]any)
		if m == nil {
			continue
		}
		idx := int(asFloat(m["index"]))
		pos, ok := a.index[idx]
		if !ok {
			call := ToolCall{Type: "function"}
			a.calls = append(a.calls, call)
			pos = len(a.calls) - 1
			if a.index == nil {
				a.index = map[int]int{}
			}
			a.index[idx] = pos
		}
		call := a.calls[pos]
		if id, _ := m["id"].(string); id != "" {
			call.ID = id
		}
		if typ, _ := m["type"].(string); typ != "" {
			call.Type = typ
		}
		if fn, _ := m["function"].(map[string]any); fn != nil {
			if name, _ := fn["name"].(string); name != "" {
				call.Function.Name = name
			}
			switch v := fn["arguments"].(type) {
			case string:
				call.Function.Arguments += v
			default:
				if v != nil {
					b, _ := json.Marshal(v)
					call.Function.Arguments += string(b)
				}
			}
		}
		if call.ID == "" {
			call.ID = fmt.Sprintf("call_%d", idx)
		}
		if call.Type == "" {
			call.Type = "function"
		}
		a.calls[pos] = call
	}
}

func (a *streamToolAcc) anthropicEvent(payload map[string]any) {
	switch fmt.Sprint(payload["type"]) {
	case "content_block_start":
		block, _ := payload["content_block"].(map[string]any)
		idx := int(asFloat(payload["index"]))
		switch block["type"] {
		case "tool_use":
		case "text", "thinking", "redacted_thinking":
			if block["type"] == "text" {
				block = map[string]any{"type": "text", "text": fmtString(block["text"])}
			}
			if a.blocks == nil {
				a.blocks = map[int]map[string]any{}
			}
			a.blocks[idx] = block
			a.wrote = append(a.wrote, block)
			return
		default:
			return
		}
		args, _ := json.Marshal(block["input"])
		if string(args) == "null" || string(args) == "{}" {
			args = []byte("")
		}
		call := ToolCall{
			ID: fmt.Sprint(block["id"]), Type: "function",
			Function: ToolCallFunction{Name: fmt.Sprint(block["name"]), Arguments: string(args)},
		}
		a.wrote = append(a.wrote, map[string]any{"type": "tool_use"})
		a.calls = append(a.calls, call)
		if a.index == nil {
			a.index = map[int]int{}
		}
		a.index[idx] = len(a.calls) - 1
	case "content_block_delta":
		delta, _ := payload["delta"].(map[string]any)
		idx := int(asFloat(payload["index"]))
		if field := map[string]string{"thinking_delta": "thinking", "signature_delta": "signature", "text_delta": "text"}[fmtString(delta["type"])]; field != "" {
			if block := a.blocks[idx]; block != nil {
				block[field] = fmtString(block[field]) + fmtString(delta[field])
			}
			return
		}
		if fmt.Sprint(delta["type"]) != "input_json_delta" {
			return
		}
		pos, ok := a.index[idx]
		if !ok || pos < 0 || pos >= len(a.calls) {
			return
		}
		a.calls[pos].Function.Arguments += fmt.Sprint(delta["partial_json"])
	}
}

func (a *streamToolAcc) geminiParts(parts []any) {
	for i, part := range parts {
		m, _ := part.(map[string]any)
		fc, ok := m["functionCall"].(map[string]any)
		if !ok {
			continue
		}
		args, _ := json.Marshal(fc["args"])
		call := ToolCall{
			ID: fmt.Sprintf("gemini_%d", a.geminiSeq), Type: "function",
			Function: ToolCallFunction{Name: fmt.Sprint(fc["name"]), Arguments: string(args)},
		}
		a.geminiSeq++
		_ = i
		if sig, ok := m["thoughtSignature"].(string); ok {
			call.ThoughtSignature = sig
		}
		a.calls = append(a.calls, call)
	}
}

// responsesEvent passes text on as it comes. The last event repeats the whole
// response, so the tool calls and the usage are read from there.
func (a *streamToolAcc) responsesEvent(payload map[string]any) (string, Usage, string) {
	switch payload["type"] {
	case "response.output_text.delta", "response.refusal.delta":
		return fmtString(payload["delta"]), Usage{}, ""
	case "error":
		a.err = fmt.Errorf("openai stream failed: %s", firstNonEmpty(fmtString(payload["message"]), fmtString(payload["code"])))
	case "response.completed", "response.incomplete", "response.failed":
		doc, _ := payload["response"].(map[string]any)
		_, _, calls, finish, err := extractResponses(doc)
		a.calls, a.err, a.done = calls, err, true
		return "", extractUsage(mustJSON(doc)), finish
	}
	return "", Usage{}, ""
}

func readSSETokens(kind string, r io.Reader, onToken TokenHandler) (string, Usage, string, []ToolCall, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 2<<20)
	var text strings.Builder
	var usage Usage
	finish := ""
	acc := &streamToolAcc{}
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
		delta, u, fin := extractStreamDelta(kind, []byte(data), acc)
		if delta != "" {
			text.WriteString(delta)
			if onToken != nil {
				onToken(delta)
			}
		}
		usage = mergeStreamUsage(usage, u)
		if fin != "" {
			finish = fin
		}
	}
	if err := scanner.Err(); err != nil {
		return text.String(), usage, finish, acc.calls, err
	}
	if acc.err != nil {
		return text.String(), usage, finish, acc.calls, acc.err
	}
	if kind == responsesKind && !acc.done {
		return text.String(), usage, finish, nil, io.ErrUnexpectedEOF
	}
	packClaudeThoughts(acc.calls, acc.wrote)
	return text.String(), usage, finish, acc.calls, nil
}

func mergeStreamUsage(dst, src Usage) Usage {
	if src.PromptTokens == 0 && src.CompletionTokens == 0 && src.TotalTokens == 0 && src.ReasoningTokens == 0 &&
		src.CacheCreationInputTokens == 0 && src.CacheReadInputTokens == 0 && src.CostUSD == 0 {
		return dst
	}
	out := dst
	if src.PromptTokens > out.PromptTokens {
		out.PromptTokens = src.PromptTokens
	}
	if src.CompletionTokens > out.CompletionTokens {
		out.CompletionTokens = src.CompletionTokens
	}
	if src.ReasoningTokens > 0 {
		out.ReasoningTokens = src.ReasoningTokens
	}
	if src.CacheCreationInputTokens > 0 {
		out.CacheCreationInputTokens = src.CacheCreationInputTokens
	}
	if src.CacheReadInputTokens > 0 {
		out.CacheReadInputTokens = src.CacheReadInputTokens
	}
	if src.CostUSD > 0 {
		out.CostUSD = src.CostUSD
	}
	if src.TotalTokens > 0 {
		out.TotalTokens = src.TotalTokens
	} else {
		out.TotalTokens = out.PromptTokens + out.CompletionTokens
	}
	return out
}

func extractStreamDelta(kind string, raw []byte, acc *streamToolAcc) (string, Usage, string) {
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		return "", Usage{}, ""
	}
	usage := extractUsage(raw)
	switch kind {
	case responsesKind:
		return acc.responsesEvent(payload)
	case "anthropic":
		if acc != nil {
			acc.anthropicEvent(payload)
		}
		delta, _ := payload["delta"].(map[string]any)
		text, _ := delta["text"].(string)
		finish, _ := delta["stop_reason"].(string)
		if msg, ok := payload["message"].(map[string]any); ok {
			if u := extractUsage(mustJSON(msg)); u.TotalTokens > 0 || u.PromptTokens > 0 || u.CompletionTokens > 0 || u.CostUSD > 0 {
				usage = mergeStreamUsage(usage, u)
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
		if acc != nil {
			acc.geminiParts(parts)
		}
		var b strings.Builder
		for _, part := range parts {
			m, _ := part.(map[string]any)
			if thought, _ := m["thought"].(bool); thought {
				continue
			}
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
		text := openaiMessageText(delta["content"])
		if acc != nil && delta != nil {
			acc.openaiDelta(delta["tool_calls"])
		}
		return text, usage, finish
	}
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}
