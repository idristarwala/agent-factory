package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

const toolAwaitApproval = "await_approval"

// DeferredPause is returned when a tool loop parks for a person, quorum, or webhook.
type DeferredPause struct {
	Request model.DeferredToolRequest
}

func (p DeferredPause) Error() string {
	return "deferred tool " + p.Request.ID
}

func IsDeferredPause(err error) (DeferredPause, bool) {
	if err == nil {
		return DeferredPause{}, false
	}
	pause, ok := err.(DeferredPause)
	return pause, ok
}

func parseDeferredResult(result any) (map[string]any, bool) {
	switch v := result.(type) {
	case map[string]any:
		if deferred, _ := v["deferred"].(bool); deferred {
			return v, true
		}
		if _, ok := v["deferred_kind"]; ok {
			return v, true
		}
	case string:
		var parsed map[string]any
		if json.Unmarshal([]byte(v), &parsed) == nil {
			return parseDeferredResult(parsed)
		}
	}
	return nil, false
}

func deferredKind(payload map[string]any) string {
	kind := strings.TrimSpace(fmt.Sprint(payload["kind"]))
	if kind == "" {
		kind = strings.TrimSpace(fmt.Sprint(payload["deferred_kind"]))
	}
	switch kind {
	case model.DeferredKindQuorum, model.DeferredKindAsyncWebhook, model.DeferredKindHumanApproval:
		return kind
	default:
		return model.DeferredKindHumanApproval
	}
}

func (f *Factory) builtinAwaitApproval() registeredTool {
	return builtinTool(toolAwaitApproval, "Pause the run until a person, quorum, or webhook resumes this tool call.", map[string]any{
		"type": "object",
		"properties": map[string]any{
			"kind":   map[string]any{"type": "string"},
			"reason": map[string]any{"type": "string"},
			"prompt": map[string]any{"type": "string"},
		},
	})
}

func (f *Factory) pauseForDeferred(c model.Case, runID string, turn int, call providers.ToolCall, payload map[string]any) (model.DeferredToolRequest, error) {
	req := model.DeferredToolRequest{
		ID: ids.New("def"), CaseID: c.ID, RunID: runID, Turn: turn,
		ToolName: call.Function.Name, ToolCallID: call.ID, Kind: deferredKind(payload),
		Status: model.DeferredPending, Request: payload, CreatedAt: f.Clock.NowISO(),
	}
	if err := f.Store.PutDeferred(req); err != nil {
		return req, err
	}
	cond := model.CaseWaitingForPerson
	if req.Kind == model.DeferredKindAsyncWebhook {
		cond = model.CaseWaitingForOutside
	}
	if _, err := f.setCondition(c, cond, "deferred tool "+req.Kind); err != nil {
		return req, err
	}
	f.event("deferred_pause", map[string]any{
		"case_id": c.ID, "run_id": runID, "deferred_id": req.ID, "kind": req.Kind, "tool_name": req.ToolName,
	})
	return req, nil
}

func (f *Factory) ListDeferred(status, caseID string) ([]model.DeferredToolRequest, error) {
	return f.Store.ListDeferred(status, caseID)
}

func (f *Factory) GetDeferred(id string) (model.DeferredToolRequest, error) {
	got, err := f.Store.GetDeferred(id)
	if err != nil {
		return model.DeferredToolRequest{}, err
	}
	if got == nil {
		return model.DeferredToolRequest{}, errs.Refuse("unknown deferred request " + id)
	}
	return *got, nil
}

// ResolveDeferred records a DeferredToolResult and resumes the paused run.
func (f *Factory) ResolveDeferred(id, actorID string, result model.DeferredToolResult) (TurnResult, error) {
	req, err := f.GetDeferred(id)
	if err != nil {
		return TurnResult{}, err
	}
	if req.Status != model.DeferredPending {
		return TurnResult{}, f.refuse("Deferred", "deferred request is already "+req.Status)
	}
	if err := f.requireDecideAuthority(actorID, "Deferred"); err != nil {
		return TurnResult{}, err
	}
	if result.Output == nil {
		result.Output = map[string]any{}
	}
	result.Output["approved"] = result.Approved
	if req.Kind == "quorum" && result.Approved {
		approvals := deferredApprovals(req)
		for _, existing := range approvals {
			if existing == actorID {
				return TurnResult{}, f.refuse("Deferred", "quorum needs a second distinct actor")
			}
		}
		approvals = append(approvals, actorID)
		if req.Request == nil {
			req.Request = map[string]any{}
		}
		req.Request["approvals"] = approvals
		if len(approvals) < 2 {
			if err := f.Store.PutDeferred(req); err != nil {
				return TurnResult{}, err
			}
			f.event("deferred_quorum", map[string]any{"deferred_id": req.ID, "actor_id": actorID, "approvals": len(approvals)})
			return TurnResult{CaseID: req.CaseID, Stopped: "deferred", Deferred: &req, Reply: "pending_second_approval"}, nil
		}
	}
	req.Status = model.DeferredResolved
	req.Result = result.Output
	req.ResolvedAt = f.Clock.NowISO()
	req.ResolvedBy = actorID
	if err := f.Store.PutDeferred(req); err != nil {
		return TurnResult{}, err
	}
	f.event("deferred_resume", map[string]any{
		"case_id": req.CaseID, "run_id": req.RunID, "deferred_id": req.ID, "approved": result.Approved, "actor_id": actorID,
	})
	c, err := f.getCase(req.CaseID)
	if err != nil {
		return TurnResult{}, err
	}
	if c.Condition == model.CaseWaitingForPerson || c.Condition == model.CaseWaitingForOutside {
		if _, err := f.setCondition(c, model.CaseInProgress, "deferred tool resumed"); err != nil {
			return TurnResult{}, err
		}
	}
	return f.resumeDeferredTurn(req, result)
}

func deferredApprovals(req model.DeferredToolRequest) []string {
	if req.Request == nil {
		return nil
	}
	switch typed := req.Request["approvals"].(type) {
	case []string:
		return append([]string{}, typed...)
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func (f *Factory) resumeDeferredTurn(req model.DeferredToolRequest, result model.DeferredToolResult) (TurnResult, error) {
	c, err := f.getCase(req.CaseID)
	if err != nil {
		return TurnResult{}, err
	}
	d, err := f.getDomain(c.DomainID)
	if err != nil {
		return TurnResult{}, err
	}
	output := result.Output
	if output == nil {
		output = map[string]any{"approved": result.Approved}
	}
	messages := append([]model.ChatMessage{}, c.Messages...)
	messages = append(messages, model.ChatMessage{
		Role: "tool", Name: req.ToolName, ToolCallID: req.ToolCallID, Content: jsonString(output),
	})
	trace := model.ToolTrace{Turn: req.Turn, ToolName: req.ToolName, ToolCallID: req.ToolCallID, Result: output}
	traces := append(append([]model.ToolTrace{}, c.ToolTraces...), trace)
	if err := f.persistConversation(c.ID, messages, traces, c.Turns, c.TurnCount, c.TokenUsage); err != nil {
		return TurnResult{}, err
	}
	_ = f.saveCheckpoint(c.ID, req.RunID, req.Turn, 0, "deferred_result", map[string]any{"deferred_id": req.ID, "result": output})
	loop, err := f.runToolLoopResume(liveContext(), c.ID, d, req.RunID, req.Turn, messages)
	if err != nil {
		if pause, ok := IsDeferredPause(err); ok {
			c, _ = f.getCase(req.CaseID)
			return TurnResult{CaseID: c.ID, Status: c.Condition, Turn: req.Turn, Messages: c.Messages, Stopped: "deferred", Deferred: &pause.Request}, nil
		}
		return TurnResult{}, err
	}
	c, _ = f.getCase(req.CaseID)
	return TurnResult{
		CaseID: c.ID, Reply: loop.Reply, ToolCalls: loop.Traces, TokenUsage: c.TokenUsage,
		TurnUsage: loop.Usage, Status: c.Condition, Turn: c.TurnCount, Messages: c.Messages, Stopped: loop.Stopped,
	}, nil
}

func (f *Factory) saveCheckpoint(caseID, runID string, turn, step int, kind string, payload map[string]any) error {
	id := fmt.Sprintf("%s:%s:%d:%d:%s", caseID, runID, turn, step, kind)
	return f.Store.PutCheckpoint(model.StepCheckpoint{
		ID: id, CaseID: caseID, RunID: runID, Turn: turn, Step: step, Kind: kind,
		Status: "completed", Payload: payload, CreatedAt: f.Clock.NowISO(),
	})
}

func (f *Factory) loadCheckpoint(caseID, runID string, turn, step int, kind string) *model.StepCheckpoint {
	got, err := f.Store.GetCheckpoint(caseID, runID, turn, step, kind)
	if err != nil {
		return nil
	}
	return got
}

func checkpointFromResponse(resp providers.Response) map[string]any {
	return map[string]any{
		"text": resp.Text, "parsed": resp.Parsed, "failed": resp.Failed, "failure_reason": resp.FailureReason,
		"truncated": resp.Truncated, "finish_reason": resp.FinishReason, "tool_calls": resp.ToolCalls, "usage": resp.Usage,
	}
}

func responseFromCheckpoint(payload map[string]any) providers.Response {
	raw, _ := json.Marshal(payload)
	var resp providers.Response
	_ = json.Unmarshal(raw, &resp)
	if parsed, ok := payload["parsed"].(map[string]any); ok {
		resp.Parsed = parsed
	}
	return resp
}

func checkpointFromTrace(trace model.ToolTrace) map[string]any {
	return map[string]any{
		"turn": trace.Turn, "tool_name": trace.ToolName, "tool_call_id": trace.ToolCallID,
		"arguments": trace.Arguments, "result": trace.Result, "is_error": trace.IsError, "duration_ms": trace.DurationMS, "usage": trace.Usage,
	}
}

func traceFromCheckpoint(payload map[string]any, turn int, call providers.ToolCall) model.ToolTrace {
	trace := model.ToolTrace{Turn: turn, ToolName: call.Function.Name, ToolCallID: call.ID}
	if payload == nil {
		return trace
	}
	if name, _ := payload["tool_name"].(string); name != "" {
		trace.ToolName = name
	}
	if id, _ := payload["tool_call_id"].(string); id != "" {
		trace.ToolCallID = id
	}
	trace.Result = payload["result"]
	trace.IsError, _ = payload["is_error"].(bool)
	if raw, ok := payload["usage"].(map[string]any); ok {
		if spent, err := decode[model.TokenUsage](raw); err == nil {
			trace.Usage = &spent
		}
	}
	if args, ok := payload["arguments"].(map[string]any); ok {
		trace.Arguments = args
	}
	return trace
}

func (f *Factory) runToolLoopResume(ctx context.Context, caseID string, d model.Domain, runID string, turn int, messages []model.ChatMessage) (loopOutcome, error) {
	c, err := f.getCase(caseID)
	if err != nil {
		return loopOutcome{}, err
	}
	rt := newCapabilityRuntime(d, c)
	tools, err := f.loopTools(d, rt)
	if err != nil {
		return loopOutcome{}, err
	}
	tools = append(tools, f.approvalTools(d)...)
	cfg, err := f.getConfig(first(c.ConfigurationID, d.CurrentConfigurationID))
	if err != nil {
		return loopOutcome{}, err
	}
	facts := []model.Evidence{}
	if c.SnapshotID != "" {
		facts, _ = f.snapshotFacts(ctx, c.SnapshotID)
	}
	applicable := f.applicableLessons(ctx, cfg, c.ID, facts)
	cfg.Instructions = withRules(cfg.Instructions, applicable)
	lessons := f.activeLessonStatements(ctx, cfg, c.ID, facts)
	_, memorySnippets := f.retrieveDecisionMemory(ctx, c, d, facts)
	retryReasons := retryReasonsFrom(c)
	snapshotDoc := map[string]any{
		"facts": factDocs(facts), "images": f.caseImages(c), "input": c.Input,
		"configuration_id": cfg.ID, "decision_memory": memorySnippets, "check_retry_reasons": retryReasons,
	}
	maxSteps := maxToolSteps(d, f.loadedDomain(d.ID))
	var traces []model.ToolTrace
	var usage model.TokenUsage
	steps := 0
	llmStep := 0
	reply := ""
	parsed := map[string]any{}
	replyRetries := 0
	for {
		req := providers.Request{
			Purpose: "turn", Instructions: cfg.Instructions, Snapshot: snapshotDoc, Lessons: lessons,
			AllowedAnswers: append([]string{}, d.AllowedAnswers...), ConfigurationID: cfg.ID,
			AnswerFields: answerFieldDocs(d), CheckRetryReasons: retryReasons, DecisionMemory: memorySnippets,
			Tools: f.advertiseTools(tools), Messages: toProviderMessages(repairChatToolPairing(messages)),
			Images: providerImages(f.caseImages(c)), MaxTokens: f.completionTokenBudget(d, providers.Usage{}),
		}
		var resp providers.Response
		if cp := f.loadCheckpoint(c.ID, runID, turn, 1000+llmStep, "llm"); cp != nil {
			resp = responseFromCheckpoint(cp.Payload)
		} else {
			resp, err = f.completeTurnWithFallback(c, d, req)
			if err != nil {
				return loopOutcome{Usage: usage, Traces: traces}, err
			}
			_ = f.saveCheckpoint(c.ID, runID, turn, 1000+llmStep, "llm", checkpointFromResponse(resp))
		}
		llmStep++
		usage = addProviderUsage(usage, resp.Usage)
		resolved, toolsOnly, ready := customerReplyFromModel(resp)
		resp.ToolCalls = toolsOnly
		if len(resp.ToolCalls) == 0 {
			if !ready {
				if replyRetries < maxCustomerReplyRetries {
					replyRetries++
					messages = append(messages, model.ChatMessage{Role: "assistant", Content: first(strings.TrimSpace(resp.Text), resolved)})
					messages = append(messages, customerReplyRepairMessage())
					f.event("reply_repair", map[string]any{"case_id": c.ID, "turn": turn, "attempt": replyRetries, "rejected": first(strings.TrimSpace(resp.Text), resolved)})
					continue
				}
				resolved = customerReplyFallback
			}
			reply = resolved
			parsed = resp.Parsed
			if parsed == nil {
				parsed = providers.ExtractJSONObject(resp.Text)
			}
			messages = append(messages, model.ChatMessage{Role: "assistant", Content: reply})
			break
		}
		messages = append(messages, model.ChatMessage{Role: "assistant", Content: resp.Text, ToolCalls: toChatToolCalls(resp.ToolCalls)})
		var pendingPause *DeferredPause
		for i, call := range resp.ToolCalls {
			steps++
			var trace model.ToolTrace
			if cp := f.loadCheckpoint(c.ID, runID, turn, 1000+steps, "tool"); cp != nil {
				trace = traceFromCheckpoint(cp.Payload, turn, call)
			} else {
				trace = f.executeToolCall(ctx, c, d, tools, call, turn, applicable, rt)
			}
			if trace.Usage != nil {
				usage = addUsage(usage, *trace.Usage)
			}
			if payload, ok := parseDeferredResult(trace.Result); ok {
				_ = f.persistConversation(c.ID, messages, append(c.ToolTraces, traces...), c.Turns, c.TurnCount, addUsage(c.TokenUsage, usage))
				reqDef, auto, resumed, pauseErr := f.handleDeferredPause(c, d, runID, turn, call, payload)
				if pauseErr != nil {
					return loopOutcome{Usage: usage, Traces: traces}, pauseErr
				}
				if resumed {
					trace.Result = auto
					traces = append(traces, trace)
					messages = append(messages, model.ChatMessage{Role: "tool", Name: call.Function.Name, ToolCallID: call.ID, Content: fmt.Sprint(auto)})
					f.noteToolObservation(c, trace)
					continue
				}
				pause := DeferredPause{Request: reqDef}
				pendingPause = &pause
				continue
			}
			_ = f.saveCheckpoint(c.ID, runID, turn, 1000+steps, "tool", checkpointFromTrace(trace))
			traces = append(traces, trace)
			messages = append(messages, model.ChatMessage{Role: "tool", Name: call.Function.Name, ToolCallID: call.ID, Content: fmt.Sprint(trace.Result)})
			f.noteToolObservation(c, trace)
			if steps >= maxSteps {
				messages, traces = appendSkippedToolCalls(messages, traces, turn, resp.ToolCalls[i+1:], formatSkippedReason("max_tool_steps"))
				reply = "stopped after max_tool_steps"
				messages = repairChatToolPairing(messages)
				messages = append(messages, model.ChatMessage{Role: "assistant", Content: reply})
				break
			}
		}
		if pendingPause != nil {
			_ = f.persistConversation(c.ID, messages, append(c.ToolTraces, traces...), c.Turns, c.TurnCount, addUsage(c.TokenUsage, usage))
			return loopOutcome{Usage: usage, Traces: traces, Stopped: "deferred"}, *pendingPause
		}
		if reply != "" {
			break
		}
		tools, _ = f.loopTools(d, rt)
	}
	if isBareCustomerLabel(reply) {
		reply = customerReplyFallback
	}
	turnRec := model.TurnRecord{Index: turn, Assistant: reply, ToolCalls: traces, TokenUsage: usage, CreatedAt: f.Clock.NowISO()}
	turns := append(append([]model.TurnRecord{}, c.Turns...), turnRec)
	allTraces := append(append([]model.ToolTrace{}, c.ToolTraces...), traces...)
	if err := f.persistConversation(c.ID, messages, allTraces, turns, turn, addUsage(c.TokenUsage, usage)); err != nil {
		return loopOutcome{}, err
	}
	_ = f.saveCheckpoint(c.ID, runID, turn, llmStep, "turn_complete", map[string]any{"reply": reply})
	return loopOutcome{Reply: reply, Parsed: parsed, Traces: traces, Usage: usage}, nil
}

func (f *Factory) currentRunID(c model.Case) string {
	if pending, _ := f.Store.PendingDeferredForCase(c.ID); pending != nil {
		return pending.RunID
	}
	if runID, _ := f.Store.LatestRunID(c.ID); runID != "" {
		cps, _ := f.Store.ListCheckpoints(c.ID, runID)
		if len(cps) > 0 {
			last := cps[len(cps)-1]
			if last.Kind != "turn_complete" {
				return runID
			}
		}
	}
	return ids.New("run")
}
