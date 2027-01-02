package providers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/idristarwala/agent-factory/internal/obs"
)

// ErrorType is the error.type that a trace records for a failed call.
func (e *ProviderError) ErrorType() string {
	if e == nil || e.Kind == "" {
		return "_OTHER"
	}
	return string(e.Kind)
}

// callTrace is the span of one model call, with what only the wire code knows.
type callTrace struct {
	ctx      context.Context
	span     *obs.Span
	model    string
	retries  atomic.Int64
	replied  atomic.Pointer[string]
	firstRaw atomic.Int64 // nanoseconds from the request to its first bytes
}

type callTraceKey struct{}

func callTraceFrom(ctx context.Context) *callTrace {
	call, _ := ctx.Value(callTraceKey{}).(*callTrace)
	return call
}

// purposeRoles says which agent makes a call when the caller did not say.
var purposeRoles = map[string]string{
	"": RoleWorker, "propose": RoleWorker, "turn": RoleWorker, "contest": RoleWorker, "revise": RoleWorker, "escalate": RoleWorker,
	"specialist": "specialist", PurposeFinding: "specialist", discoverySpecialist: "specialist",
	PurposeCoordinate: RoleSteward, "synthesize": RoleSteward, PurposeSteward: RoleSteward, PurposeStudyMistakes: RoleSteward,
	PurposeCheckAnswer: RoleSteward, PurposeReadRule: RoleSteward, PurposeReviewRule: RoleSteward, PurposeFindRules: RoleSteward,
	"interpret": RoleSteward, "diagnose": RoleSteward, "triage": RoleSteward,
	"verify": RoleVerifier, "cold_verify": "arbiter", "arbiter_destructive": "arbiter", "arbiter_answer": "arbiter",
	"discovery_critic": "critic", "asymmetric_review": "critic",
	"assess": RoleJudge, "evaluate": RoleJudge, "injection_judge": RoleJudge,
}

const discoverySpecialist = "discovery_specialist"

// RoleForPurpose names the agent role behind a request.
func RoleForPurpose(purpose string) string {
	if role := purposeRoles[purpose]; role != "" {
		return role
	}
	return RoleWorker
}

// genAIProvider maps a provider to its name in the GenAI conventions. A gateway
// that the conventions do not list keeps its own name.
func genAIProvider(name string) string {
	switch name {
	case "gemini":
		return "gcp.gemini"
	case "xai":
		return "x_ai"
	case "mistral":
		return "mistral_ai"
	case "azure", "azure-openai":
		return "azure.ai.openai"
	case "bedrock":
		return "aws.bedrock"
	}
	return name
}

func (p *httpProvider) startCall(ctx context.Context, req Request, stream bool) (context.Context, *callTrace) {
	ctx, span := obs.Start(ctx, strings.TrimSpace("chat "+p.model), obs.WithKind(obs.KindClient))
	span.Set("gen_ai.operation.name", "chat")
	span.Set("gen_ai.provider.name", genAIProvider(firstNonEmpty(p.name, p.kind)))
	span.Set("gen_ai.request.model", p.model)
	span.Set("gen_ai.request.max_tokens", p.tokenBudget(req))
	span.Set("gen_ai.output.type", map[bool]string{true: "json", false: "text"}[req.JSONSchema != nil])
	if stream {
		span.Set("gen_ai.request.stream", true)
	}
	if id := obs.CaseID(ctx); id != "" {
		span.Set("gen_ai.conversation.id", id)
	}
	span.Set("agent_factory.agent.role", RoleForPurpose(req.Purpose))
	span.Set("agent_factory.purpose", firstNonEmpty(req.Purpose, "propose"))
	if effort := p.effort(req); effort != "" {
		span.Set("agent_factory.reasoning_effort", effort)
	}
	if reason := callReason(ctx); reason != "" {
		span.Set("agent_factory.call_reason", reason)
	}
	call := &callTrace{ctx: ctx, span: span, model: p.model}
	if obs.CapturesContent(ctx) {
		span.Set("gen_ai.input.messages", obs.Content(inputMessages(req)))
	}
	return context.WithValue(ctx, callTraceKey{}, call), call
}

func (c *callTrace) finish(resp Response, err error) {
	span := c.span
	defer span.End()
	usage := resp.Usage
	if model := c.replied.Load(); model != nil {
		span.Set("gen_ai.response.model", *model)
	}
	if usage.PromptTokens+usage.CompletionTokens > 0 {
		span.Set("gen_ai.usage.input_tokens", usage.PromptTokens)
		span.Set("gen_ai.usage.output_tokens", usage.CompletionTokens)
	}
	for key, n := range map[string]int{
		"gen_ai.usage.cache_read.input_tokens":     usage.CacheReadInputTokens,
		"gen_ai.usage.cache_creation.input_tokens": usage.CacheCreationInputTokens,
		"gen_ai.usage.reasoning.output_tokens":     usage.ReasoningTokens,
	} {
		if n > 0 {
			span.Set(key, n)
		}
	}
	if cost, known := callCostUSD(c.model, usage); known {
		span.Set("agent_factory.cost_usd", cost)
		// Not part of the conventions, but backends read the cost from it.
		span.Set("gen_ai.usage.cost", cost)
	}
	if resp.FinishReason != "" {
		span.Set("gen_ai.response.finish_reasons", []string{resp.FinishReason})
	}
	if first := c.firstRaw.Load(); first > 0 {
		span.Set("gen_ai.response.time_to_first_chunk", time.Duration(first).Seconds())
	}
	span.Set("agent_factory.retries", int(c.retries.Load()))
	if err == nil && obs.CapturesContent(c.ctx) {
		span.Set("gen_ai.output.messages", obs.Content(outputMessages(resp)))
	}
	switch {
	case err != nil:
		span.FailErr(err)
	case resp.Failed:
		span.Fail("model_failed", resp.FailureReason)
	case resp.Truncated:
		span.Fail("truncated", "the reply was cut off at the token limit")
	}
}

// callCostUSD prices one call: what the provider charged, or else list price.
func callCostUSD(model string, u Usage) (float64, bool) {
	if u.CostUSD > 0 {
		return u.CostUSD + u.ToolUSD, true
	}
	prompt, completion, ok := TokenRatesUSD(model)
	if !ok || u.PromptTokens+u.CompletionTokens == 0 {
		return u.ToolUSD, u.ToolUSD > 0
	}
	return max(0, float64(u.PromptTokens)*prompt+float64(u.CompletionTokens)*completion+u.AdjustUSD) + u.ToolUSD, true
}

// noteRetry records that a call is about to be sent again, and why.
func noteRetry(ctx context.Context, err error) {
	call := callTraceFrom(ctx)
	if call == nil {
		return
	}
	kind := "_OTHER"
	var failed *ProviderError
	if errors.As(err, &failed) {
		kind = failed.ErrorType()
	}
	call.span.Event("retry", "attempt", int(call.retries.Add(1)), "error.type", kind)
}

var replyModel = regexp.MustCompile(`"(?:model|modelVersion)"\s*:\s*"([^"\\]{1,200})"`)

func noteReplyModel(ctx context.Context, raw []byte) {
	call := callTraceFrom(ctx)
	if call == nil || call.replied.Load() != nil {
		return
	}
	var doc struct {
		Model   string `json:"model"`
		Version string `json:"modelVersion"`
	}
	if json.Unmarshal(raw, &doc) == nil {
		if model := firstNonEmpty(doc.Model, doc.Version); model != "" {
			call.replied.Store(&model)
		}
		return
	}
	if found := replyModel.FindSubmatch(raw); found != nil {
		model := string(found[1])
		call.replied.Store(&model)
	}
}

// watchStream notes when the first bytes of a stream arrive and which model
// sends them.
func watchStream(ctx context.Context, body io.Reader, sent time.Time) io.Reader {
	if call := callTraceFrom(ctx); call != nil {
		return &streamWatch{Reader: body, ctx: ctx, call: call, sent: sent}
	}
	return body
}

type streamWatch struct {
	io.Reader
	ctx  context.Context
	call *callTrace
	sent time.Time
	seen []byte
}

func (w *streamWatch) Read(p []byte) (int, error) {
	n, err := w.Reader.Read(p)
	if n > 0 {
		if w.seen == nil {
			w.call.firstRaw.Store(int64(time.Since(w.sent)))
		}
		if w.call.replied.Load() == nil && len(w.seen) < 64*1024 {
			w.seen = append(w.seen, p[:n]...)
			noteReplyModel(w.ctx, w.seen)
		} else if w.seen == nil {
			w.seen = []byte{}
		}
	}
	return n, err
}

type callReasonKey struct{}

// WithCallReason says why a call goes to this model and not the usual one, such
// as a fallback after an outage or an escalation.
func WithCallReason(ctx context.Context, reason string) context.Context {
	return context.WithValue(ctx, callReasonKey{}, reason)
}

func callReason(ctx context.Context) string {
	reason, _ := ctx.Value(callReasonKey{}).(string)
	return reason
}

// inputMessages follows the GenAI input message schema.
func inputMessages(req Request) []any {
	text := func(role, content string) map[string]any {
		return map[string]any{"role": role, "parts": []any{map[string]any{"type": "text", "content": content}}}
	}
	if len(req.Messages) == 0 {
		return []any{text("user", buildPrompt(req))}
	}
	out := []any{}
	if req.Instructions != "" {
		out = append(out, text("system", req.Instructions))
	}
	for _, msg := range req.Messages {
		if msg.Role == "tool" {
			out = append(out, map[string]any{"role": "tool", "parts": []any{map[string]any{"type": "tool_call_response", "id": msg.ToolCallID, "response": msg.Content}}})
			continue
		}
		parts := []any{}
		if msg.Content != "" {
			parts = append(parts, map[string]any{"type": "text", "content": msg.Content})
		}
		out = append(out, map[string]any{"role": msg.Role, "parts": append(parts, toolCallParts(msg.ToolCalls)...)})
	}
	return out
}

func outputMessages(resp Response) []any {
	parts := []any{}
	if resp.Text != "" {
		parts = append(parts, map[string]any{"type": "text", "content": resp.Text})
	}
	return []any{map[string]any{"role": "assistant", "parts": append(parts, toolCallParts(resp.ToolCalls)...), "finish_reason": resp.FinishReason}}
}

func toolCallParts(calls []ToolCall) []any {
	out := []any{}
	for _, call := range calls {
		var args any
		if json.Unmarshal([]byte(call.Function.Arguments), &args) != nil {
			args = call.Function.Arguments
		}
		out = append(out, map[string]any{"type": "tool_call", "id": call.ID, "name": call.Function.Name, "arguments": args})
	}
	return out
}
