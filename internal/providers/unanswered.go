package providers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptrace"
	"sync"
	"sync/atomic"
)

// A provider can bill a request that it received even when we never saw the
// answer: we stopped waiting, the connection broke, or a gateway gave up. Every
// such request is counted with the most it can have used, so that the money is
// in the books. A request that never left, or that the provider refused, is free.

type unansweredKey struct{}

// unansweredCalls collects the requests of one call that got no answer,
// whichever retry or adapted request they belong to.
type unansweredCalls struct {
	mu    sync.Mutex
	calls []Usage
}

func countUnanswered(ctx context.Context) (context.Context, *unansweredCalls) {
	calls := &unansweredCalls{}
	return context.WithValue(ctx, unansweredKey{}, calls), calls
}

// addTo puts the collected requests in the usage that is returned. A later try
// that was answered shows what the same request uses, which is closer than the
// most it could use.
func (u *unansweredCalls) addTo(usage *Usage) {
	u.mu.Lock()
	defer u.mu.Unlock()
	for _, call := range u.calls {
		prompt, completion := call.PromptTokens, call.CompletionTokens
		if usage.PromptTokens > 0 && usage.CompletionTokens > 0 {
			prompt, completion = min(prompt, usage.PromptTokens), min(completion, usage.CompletionTokens)
		}
		usage.UnansweredPromptTokens += prompt
		usage.UnansweredCompletionTokens += completion
	}
}

func (p *httpProvider) noteUnanswered(ctx context.Context, req Request) {
	p.noteUnreadable(ctx, req, Usage{})
}

// noteUnreadable counts a request whose answer could not be read. The tokens it
// reported are used when there are any.
func (p *httpProvider) noteUnreadable(ctx context.Context, req Request, reported Usage) {
	calls, _ := ctx.Value(unansweredKey{}).(*unansweredCalls)
	if calls == nil {
		return
	}
	if reported.PromptTokens == 0 && reported.CompletionTokens == 0 {
		reported = Usage{PromptTokens: EstimatePromptTokens(req), CompletionTokens: p.tokenBudget(req)}
	}
	calls.mu.Lock()
	defer calls.mu.Unlock()
	calls.calls = append(calls.calls, reported)
}

// noteSent returns the request with a flag that turns true once the whole
// request was written.
func noteSent(req *http.Request) (*http.Request, *atomic.Bool) {
	sent := &atomic.Bool{}
	trace := &httptrace.ClientTrace{WroteRequest: func(info httptrace.WroteRequestInfo) {
		if info.Err == nil {
			sent.Store(true)
		}
	}}
	return req.WithContext(httptrace.WithClientTrace(req.Context(), trace)), sent
}

// mayBeBilled says whether a reply with this status can stand for work that the
// provider did. A gateway that gives up with 504 or 524 had passed the request on.
func mayBeBilled(status int) bool {
	return status >= 200 && status < 300 || status == http.StatusGatewayTimeout || status == 524
}

// EstimatePromptTokens is a conservative token count for reservation.
// It includes instructions, snapshot, tools, schema, messages, and lessons.
// ASCII is counted at four bytes per token. Other bytes count as one token
// each, so Japanese and Chinese are not under-counted.
func EstimatePromptTokens(req Request) int {
	tokens := estimateTextTokens(req.Instructions)
	if req.Snapshot != nil {
		if raw, err := json.Marshal(req.Snapshot); err == nil {
			tokens += estimateTextTokens(string(raw))
		}
	}
	if len(req.Tools) > 0 {
		if raw, err := json.Marshal(req.Tools); err == nil {
			tokens += estimateTextTokens(string(raw))
		}
	}
	if req.JSONSchema != nil {
		if raw, err := json.Marshal(req.JSONSchema); err == nil {
			tokens += estimateTextTokens(string(raw))
		}
	}
	tokens += estimateTextTokens(req.JSONSchemaName)
	for _, msg := range req.Messages {
		tokens += estimateTextTokens(msg.Role) + estimateTextTokens(msg.Content) + estimateTextTokens(msg.Name)
	}
	for _, lesson := range req.Lessons {
		tokens += estimateTextTokens(lesson)
	}
	if tokens < 1 {
		tokens = 1
	}
	return tokens + 16
}

func estimateTextTokens(s string) int {
	ascii, other := 0, 0
	for i := 0; i < len(s); i++ {
		if s[i] < 0x80 {
			ascii++
		} else {
			other++
		}
	}
	return (ascii+3)/4 + other
}
