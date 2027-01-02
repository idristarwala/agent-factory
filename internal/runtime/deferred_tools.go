package runtime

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
func parseDeferredResult(result any) (map[string]any, bool) {
	return ParseDeferredResult(result)
}

// refuseDeferred turns a pause into a refusal for callers that cannot wait: a
// specialist or a code_mode script has no saved turn to resume.
func (r *Runner) refuseDeferred(c model.Case, trace *model.ToolTrace) {
	if _, paused := parseDeferredResult(trace.Result); !paused {
		return
	}
	trace.IsError = true
	trace.Result = "tool " + trace.ToolName + " needs approval and was not run; report what needs approval instead of waiting for it"
	r.host.Event("tool_refused", map[string]any{"case_id": c.ID, "tool_name": trace.ToolName, "reason": "needs approval"})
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

func (r *Runner) BuiltinAwaitApproval() RegisteredTool {
	return builtinTool(toolAwaitApproval, "Pause the run until a person, quorum, or webhook resumes this tool call.", map[string]any{
		"type": "object",
		"properties": map[string]any{
			"kind":   map[string]any{"type": "string"},
			"reason": map[string]any{"type": "string"},
			"prompt": map[string]any{"type": "string"},
		},
	})
}

func (r *Runner) PauseForDeferred(c model.Case, runID string, turn int, call providers.ToolCall, payload map[string]any) (model.DeferredToolRequest, error) {
	req := model.DeferredToolRequest{
		ID: ids.New("def"), CaseID: c.ID, RunID: runID, Turn: turn,
		ToolName: call.Function.Name, ToolCallID: call.ID, Kind: deferredKind(payload),
		Status: model.DeferredPending, Request: payload, CreatedAt: r.host.Clock().NowISO(),
	}
	if err := r.host.Store().PutDeferred(req); err != nil {
		return req, err
	}
	cond := model.CaseWaitingForPerson
	if req.Kind == model.DeferredKindAsyncWebhook {
		cond = model.CaseWaitingForOutside
	}
	if _, err := r.host.SetCondition(c, cond, "deferred tool "+req.Kind); err != nil {
		return req, err
	}
	r.host.Event("deferred_pause", map[string]any{
		"case_id": c.ID, "run_id": runID, "deferred_id": req.ID, "kind": req.Kind, "tool_name": req.ToolName,
	})
	return req, nil
}

func (r *Runner) ListDeferred(status, caseID string) ([]model.DeferredToolRequest, error) {
	return r.host.Store().ListDeferred(status, caseID)
}

func (r *Runner) GetDeferred(id string) (model.DeferredToolRequest, error) {
	got, err := r.host.Store().GetDeferred(id)
	if err != nil {
		return model.DeferredToolRequest{}, err
	}
	if got == nil {
		return model.DeferredToolRequest{}, errs.Refuse("unknown deferred request " + id)
	}
	return *got, nil
}

// resolveDeferred records a DeferredToolResult and resumes the paused run.
func (r *Runner) resolveDeferred(id, actorID string, result model.DeferredToolResult) (TurnResult, error) {
	req, err := r.GetDeferred(id)
	if err != nil {
		return TurnResult{}, err
	}
	if req.Status != model.DeferredPending {
		return TurnResult{}, r.host.Refuse("Deferred", "deferred request is already "+req.Status)
	}
	if err := r.host.RequireDecideAuthority(actorID, "Deferred"); err != nil {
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
				return TurnResult{}, r.host.Refuse("Deferred", "quorum needs a second distinct actor")
			}
		}
		approvals = append(approvals, actorID)
		if req.Request == nil {
			req.Request = map[string]any{}
		}
		req.Request["approvals"] = approvals
		if len(approvals) < 2 {
			if err := r.host.Store().PutDeferred(req); err != nil {
				return TurnResult{}, err
			}
			r.host.Event("deferred_quorum", map[string]any{"deferred_id": req.ID, "actor_id": actorID, "approvals": len(approvals)})
			return TurnResult{CaseID: req.CaseID, Stopped: "deferred", Deferred: &req, Reply: "pending_second_approval"}, nil
		}
	}
	req.Status = model.DeferredResolved
	req.Result = result.Output
	req.ResolvedAt = r.host.Clock().NowISO()
	req.ResolvedBy = actorID
	if err := r.host.Store().PutDeferred(req); err != nil {
		return TurnResult{}, err
	}
	r.host.Event("deferred_resume", map[string]any{
		"case_id": req.CaseID, "run_id": req.RunID, "deferred_id": req.ID, "approved": result.Approved, "actor_id": actorID,
	})
	c, err := r.host.GetCase(req.CaseID)
	if err != nil {
		return TurnResult{}, err
	}
	if c.Condition == model.CaseWaitingForPerson || c.Condition == model.CaseWaitingForOutside {
		if _, err := r.host.SetCondition(c, model.CaseInProgress, "deferred tool resumed"); err != nil {
			return TurnResult{}, err
		}
	}
	return r.ResumeDeferredTurn(req, result)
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

func (r *Runner) ResumeDeferredTurn(req model.DeferredToolRequest, result model.DeferredToolResult) (TurnResult, error) {
	c, err := r.host.GetCase(req.CaseID)
	if err != nil {
		return TurnResult{}, err
	}
	d, err := r.host.GetDomain(c.DomainID)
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
	if err := r.PersistConversation(c.ID, messages, traces, c.Turns, c.TurnCount, c.TokenUsage); err != nil {
		return TurnResult{}, err
	}
	_ = r.SaveCheckpoint(c.ID, req.RunID, req.Turn, 0, "deferred_result", map[string]any{"deferred_id": req.ID, "result": output})
	loop, err := r.RunToolLoopResume(r.live(c.ID), c.ID, d, req.RunID, req.Turn, messages)
	if err != nil {
		if pause, ok := IsDeferredPause(err); ok {
			c, _ = r.host.GetCase(req.CaseID)
			return TurnResult{CaseID: c.ID, Status: c.Condition, Turn: req.Turn, Messages: c.Messages, Stopped: "deferred", Deferred: &pause.Request}, nil
		}
		return TurnResult{}, err
	}
	c, _ = r.host.GetCase(req.CaseID)
	return TurnResult{
		CaseID: c.ID, Reply: loop.Reply, ToolCalls: loop.Traces, TokenUsage: c.TokenUsage,
		TurnUsage: loop.Usage, Status: c.Condition, Turn: c.TurnCount, Messages: c.Messages, Stopped: loop.Stopped,
	}, nil
}

func (r *Runner) SaveCheckpoint(caseID, runID string, turn, step int, kind string, payload map[string]any) error {
	id := fmt.Sprintf("%s:%s:%d:%d:%s", caseID, runID, turn, step, kind)
	return r.host.Store().PutCheckpoint(model.StepCheckpoint{
		ID: id, CaseID: caseID, RunID: runID, Turn: turn, Step: step, Kind: kind,
		Status: "completed", Payload: payload, CreatedAt: r.host.Clock().NowISO(),
	})
}

func (r *Runner) LoadCheckpoint(caseID, runID string, turn, step int, kind string) *model.StepCheckpoint {
	got, err := r.host.Store().GetCheckpoint(caseID, runID, turn, step, kind)
	if err != nil {
		return nil
	}
	return got
}

func CheckpointFromResponse(resp providers.Response) map[string]any {
	return map[string]any{
		"text": resp.Text, "parsed": resp.Parsed, "failed": resp.Failed, "failure_reason": resp.FailureReason,
		"truncated": resp.Truncated, "finish_reason": resp.FinishReason, "tool_calls": resp.ToolCalls, "usage": resp.Usage,
	}
}

func ResponseFromCheckpoint(payload map[string]any) providers.Response {
	raw, _ := json.Marshal(payload)
	var resp providers.Response
	_ = json.Unmarshal(raw, &resp)
	if parsed, ok := payload["parsed"].(map[string]any); ok {
		resp.Parsed = parsed
	}
	return resp
}

func CheckpointFromTrace(trace model.ToolTrace) map[string]any {
	return map[string]any{
		"turn": trace.Turn, "tool_name": trace.ToolName, "tool_call_id": trace.ToolCallID,
		"arguments": trace.Arguments, "result": trace.Result, "is_error": trace.IsError, "duration_ms": trace.DurationMS, "usage": trace.Usage, "untrusted": trace.Untrusted,
	}
}

func TraceFromCheckpoint(payload map[string]any, turn int, call providers.ToolCall) model.ToolTrace {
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
	trace.Untrusted, _ = payload["untrusted"].(bool)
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

func (r *Runner) runToolLoopResume(ctx context.Context, caseID string, d model.Domain, runID string, turn int, messages []model.ChatMessage) (LoopOutcome, error) {
	c, err := r.host.GetCase(caseID)
	if err != nil {
		return LoopOutcome{}, err
	}
	rt := NewCapabilityRuntime(d, c)
	tools, err := r.TurnTools(d, rt)
	if err != nil {
		return LoopOutcome{}, err
	}
	cfg, err := r.host.GetConfig(first(c.ConfigurationID, d.CurrentConfigurationID))
	if err != nil {
		return LoopOutcome{}, err
	}
	facts := []model.Evidence{}
	if c.SnapshotID != "" {
		facts, _ = r.host.SnapshotFacts(ctx, c.SnapshotID)
	}
	applicable := r.host.ApplicableLessons(ctx, cfg, c.ID, facts)
	cfg.Instructions = withRules(cfg.Instructions, applicable)
	lessons := r.host.ActiveLessonStatements(ctx, cfg, c.ID, facts)
	_, memorySnippets := r.host.RetrieveDecisionMemory(ctx, c, d, facts)
	retryReasons := retryReasonsFrom(c)
	snapshotDoc := map[string]any{
		"facts": factDocs(facts), "images": r.host.CaseImages(c), "input": c.Input,
		"configuration_id": cfg.ID, "decision_memory": memorySnippets, "check_retry_reasons": retryReasons,
	}
	maxSteps := maxToolSteps(d, r.host.LoadedDomain(d.ID))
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
			Tools: r.host.AdvertiseTools(tools), Messages: toProviderMessages(repairChatToolPairing(messages)),
			Images: providerImages(r.host.CaseImages(c)), MaxTokens: r.CompletionTokenBudget(d, providers.Usage{}),
		}
		var resp providers.Response
		if cp := r.LoadCheckpoint(c.ID, runID, turn, 1000+llmStep, "llm"); cp != nil {
			resp = ResponseFromCheckpoint(cp.Payload)
		} else {
			resp, err = r.CompleteTurnWithFallback(c, d, req)
			if err != nil {
				return LoopOutcome{Usage: addProviderUsage(usage, resp.Usage), Traces: traces, LastCall: resp.Usage}, err
			}
			_ = r.SaveCheckpoint(c.ID, runID, turn, 1000+llmStep, "llm", CheckpointFromResponse(resp))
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
					r.host.Event("reply_repair", map[string]any{"case_id": c.ID, "turn": turn, "attempt": replyRetries, "rejected": first(strings.TrimSpace(resp.Text), resolved)})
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
			if cp := r.LoadCheckpoint(c.ID, runID, turn, 1000+steps, "tool"); cp != nil {
				trace = TraceFromCheckpoint(cp.Payload, turn, call)
			} else {
				trace = r.ExecuteToolCall(ctx, c, d, tools, call, turn, applicable, rt)
			}
			if trace.Usage != nil {
				usage = addUsage(usage, *trace.Usage)
			}
			if payload, ok := parseDeferredResult(trace.Result); ok {
				_ = r.PersistConversation(c.ID, messages, append(c.ToolTraces, traces...), c.Turns, c.TurnCount, addUsage(c.TokenUsage, usage))
				reqDef, auto, resumed, pauseErr := r.HandleDeferredPause(ctx, c, d, runID, turn, call, payload)
				if pauseErr != nil {
					return LoopOutcome{Usage: usage, Traces: traces}, pauseErr
				}
				if resumed {
					trace.Result = auto
					traces = append(traces, trace)
					messages = append(messages, model.ChatMessage{Role: "tool", Name: call.Function.Name, ToolCallID: call.ID, Content: fmt.Sprint(auto)})
					r.NoteToolObservation(c, trace)
					continue
				}
				pause := DeferredPause{Request: reqDef}
				pendingPause = &pause
				continue
			}
			_ = r.SaveCheckpoint(c.ID, runID, turn, 1000+steps, "tool", CheckpointFromTrace(trace))
			traces = append(traces, trace)
			messages = append(messages, model.ChatMessage{Role: "tool", Name: call.Function.Name, ToolCallID: call.ID, Content: fmt.Sprint(trace.Result), Untrusted: trace.Untrusted})
			r.NoteToolObservation(c, trace)
			if steps >= maxSteps {
				messages, traces = appendSkippedToolCalls(messages, traces, turn, resp.ToolCalls[i+1:], formatSkippedReason("max_tool_steps"))
				reply = "stopped after max_tool_steps"
				messages = repairChatToolPairing(messages)
				messages = append(messages, model.ChatMessage{Role: "assistant", Content: reply})
				break
			}
		}
		if pendingPause != nil {
			_ = r.PersistConversation(c.ID, messages, append(c.ToolTraces, traces...), c.Turns, c.TurnCount, addUsage(c.TokenUsage, usage))
			return LoopOutcome{Usage: usage, Traces: traces, Stopped: "deferred"}, *pendingPause
		}
		if reply != "" {
			break
		}
		tools = r.refreshTurnTools(d, rt, tools)
	}
	if isBareCustomerLabel(reply) {
		reply = customerReplyFallback
	}
	turnRec := model.TurnRecord{Index: turn, Assistant: reply, ToolCalls: traces, TokenUsage: usage, CreatedAt: r.host.Clock().NowISO()}
	turns := append(append([]model.TurnRecord{}, c.Turns...), turnRec)
	allTraces := append(append([]model.ToolTrace{}, c.ToolTraces...), traces...)
	if err := r.PersistConversation(c.ID, messages, allTraces, turns, turn, addUsage(c.TokenUsage, usage)); err != nil {
		return LoopOutcome{}, err
	}
	_ = r.SaveCheckpoint(c.ID, runID, turn, llmStep, "turn_complete", map[string]any{"reply": reply})
	return LoopOutcome{Reply: reply, Parsed: parsed, Traces: traces, Usage: usage}, nil
}

func (r *Runner) CurrentRunID(c model.Case) string {
	if pending, _ := r.host.Store().PendingDeferredForCase(c.ID); pending != nil {
		return pending.RunID
	}
	if runID, _ := r.host.Store().LatestRunID(c.ID); runID != "" {
		cps, _ := r.host.Store().ListCheckpoints(c.ID, runID)
		if len(cps) > 0 {
			last := cps[len(cps)-1]
			if last.Kind != "turn_complete" {
				return runID
			}
		}
	}
	return ids.New("run")
}
