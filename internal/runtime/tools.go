package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/forecast"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/llm"
	"github.com/idristarwala/agent-factory/internal/mcp"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/redact"
	"github.com/idristarwala/agent-factory/internal/untrusted"
)

const defaultMaxToolSteps = 15

type TurnResult struct {
	CaseID     string                     `json:"case_id"`
	Reply      string                     `json:"reply"`
	ToolCalls  []model.ToolTrace          `json:"tool_calls"`
	TokenUsage model.TokenUsage           `json:"token_usage"`
	TurnUsage  model.TokenUsage           `json:"turn_usage"`
	Status     model.CaseCondition        `json:"status"`
	Turn       int                        `json:"turn"`
	Messages   []model.ChatMessage        `json:"messages"`
	Stopped    string                     `json:"stopped,omitempty"`
	Deferred   *model.DeferredToolRequest `json:"deferred,omitempty"`
}

func ToolDefs(tools []RegisteredTool) []providers.ToolDef {
	out := make([]providers.ToolDef, 0, len(tools))
	for _, tool := range tools {
		params := tool.InputSchema
		if params == nil {
			params = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		out = append(out, providers.ToolDef{
			Type:     "function",
			Function: providers.ToolFunction{Name: tool.Name, Description: tool.Description, Parameters: params},
		})
	}
	return out
}

func (r *Runner) runTurn(ctx context.Context, caseID, message string) (TurnResult, error) {
	defer r.FlushTokenRedactor(caseID)
	c, err := r.host.GetCase(caseID)
	if err != nil {
		return TurnResult{}, err
	}
	d, err := r.host.GetDomain(c.DomainID)
	if err != nil {
		return TurnResult{}, err
	}
	if err := r.host.IntakeBlocksWork("case", c.ID); err != nil {
		return TurnResult{}, err
	}
	if !c.Condition.Open() {
		return TurnResult{}, r.host.Refuse("Turn", "the case is closed")
	}
	message = strings.TrimSpace(message)
	if message == "" {
		return TurnResult{}, r.host.Refuse("Turn", "a user message is required")
	}
	if d.MaxTurns > 0 && c.TurnCount >= d.MaxTurns {
		return TurnResult{}, r.host.Refuse("Turn", "max_turns reached")
	}
	if c.SnapshotID == "" {
		if err := r.host.ObserveCase(ctx, c.ID, nil, nil); err != nil {
			return TurnResult{}, err
		}
		c, _ = r.host.GetCase(caseID)
	}
	cost := d.UnitCosts["propose"]
	if cost == 0 {
		cost = 1
	}
	reservation, err := r.host.ReserveBudget(d.ID, cost)
	if err != nil {
		return TurnResult{}, err
	}
	if pending, _ := r.host.Store().PendingDeferredForCase(c.ID); pending != nil {
		_ = r.host.SettleModelCall(d, "worker", reservation, cost, providers.Usage{}, false)
		return TurnResult{}, r.PausedTurnError(c, *pending)
	}
	if runID, _ := r.host.Store().LatestRunID(c.ID); runID != "" {
		if cps, _ := r.host.Store().ListCheckpoints(c.ID, runID); len(cps) > 0 && cps[len(cps)-1].Kind != "turn_complete" {
			loop, resumeErr := r.RunToolLoopResume(ctx, c.ID, d, runID, c.TurnCount+1, c.Messages)
			_ = r.host.SettleModelCall(d, "worker", reservation, cost, toProviderUsage(loop.Usage), resumeErr != nil || loop.Failed)
			if resumeErr != nil {
				if pause, ok := IsDeferredPause(resumeErr); ok {
					c, _ = r.host.GetCase(caseID)
					return TurnResult{CaseID: c.ID, Status: c.Condition, Turn: c.TurnCount, Messages: c.Messages, Stopped: "deferred", Deferred: &pause.Request}, nil
				}
				return TurnResult{}, resumeErr
			}
			c, _ = r.host.GetCase(caseID)
			return TurnResult{
				CaseID: c.ID, Reply: loop.Reply, ToolCalls: loop.Traces, TokenUsage: c.TokenUsage,
				TurnUsage: loop.Usage, Status: c.Condition, Turn: c.TurnCount, Messages: c.Messages, Stopped: loop.Stopped,
			}, nil
		}
	}
	loop, err := r.RunToolLoop(ctx, c, d, message, false)
	_ = r.host.SettleModelCall(d, "worker", reservation, cost, toProviderUsage(loop.Usage), err != nil || loop.Failed)
	if err != nil {
		if pause, ok := IsDeferredPause(err); ok {
			c, _ = r.host.GetCase(caseID)
			return TurnResult{
				CaseID: c.ID, Reply: loop.Reply, ToolCalls: loop.Traces, TokenUsage: c.TokenUsage,
				TurnUsage: loop.Usage, Status: c.Condition, Turn: c.TurnCount, Messages: c.Messages,
				Stopped: "deferred", Deferred: &pause.Request,
			}, nil
		}
		if errs.IsRateLimited(err) {
			return TurnResult{}, errs.NewRateLimited(err.Error())
		}
		return TurnResult{}, err
	}
	c, _ = r.host.GetCase(caseID)
	return TurnResult{
		CaseID: c.ID, Reply: loop.Reply, ToolCalls: loop.Traces, TokenUsage: c.TokenUsage,
		TurnUsage: loop.Usage, Status: c.Condition, Turn: c.TurnCount, Messages: c.Messages, Stopped: loop.Stopped,
	}, nil
}

func (r *Runner) CaseView(caseID string) (map[string]any, error) {
	raw, err := r.host.Store().Get("case", caseID)
	if err != nil {
		return nil, err
	}
	if raw == nil {
		return nil, errs.Refuse("unknown case " + caseID)
	}
	c, err := decode[model.Case](raw)
	if err == nil {
		// A case from before trace IDs were stored gets the one its spans use.
		traceID := r.CaseTraceID(c)
		raw["trace_id"] = traceID
		if link := obs.TraceURL(traceID); link != "" {
			raw["trace_url"] = link
		}
		pins, _ := r.host.ActivePinsForCase(c)
		raw["pins"] = pins
		raw["images"] = r.host.CaseImages(c)
		if lineage, linErr := r.host.CaseLineage(caseID); linErr == nil {
			raw["lineage"] = lineage
		}
		if board, boardErr := r.CaseBoardView(caseID); boardErr == nil {
			raw["board"] = board.Messages
			raw["roster"] = board.Roster
			raw["trajectory"] = board.Trajectory
			raw["swarm"] = board.State
		}
		if pending, pendErr := r.host.Store().PendingDeferredForCase(caseID); pendErr == nil && pending != nil {
			raw["deferred"] = pending
		}
		if evals, evalErr := r.host.Store().ListDoneEvaluations("case", caseID); evalErr == nil {
			raw["done_evaluations"] = evals
			if len(evals) > 0 {
				raw["done_evaluation"] = evals[len(evals)-1]
			}
		}
		if intake, intakeErr := r.host.Store().GetIntakeForSubject("case", caseID); intakeErr == nil && intake != nil {
			raw["intake"] = intake
		}
		if reviews, revErr := r.host.Store().ListCriticReviews(caseID); revErr == nil {
			raw["critic_reviews"] = reviews
		}
	}
	return raw, nil
}

type LoopOutcome struct {
	Reply        string
	Parsed       map[string]any
	Traces       []model.ToolTrace
	Usage        model.TokenUsage
	Stopped      string
	Failed       bool
	Reason       string
	Truncated    bool
	FinishReason string
	// LastCall is what the call that ended the loop with an error used. No
	// checkpoint holds it, so a retry cannot count it again.
	LastCall providers.Usage
}

func (r *Runner) LoopTools(d model.Domain, rt *CapabilityRuntime) ([]RegisteredTool, error) {
	tools, err := r.host.DomainTools(d)
	if err != nil {
		return nil, err
	}
	if rt != nil {
		tools = rt.visibleDomainTools(tools)
		tools = append(tools, rt.InlineTools()...)
		tools = append(tools, rt.builtinTools(len(tools) > 0)...)
	} else if len(tools) > 0 {
		tools = append(tools, builtinTool(toolReadArtifact, "Read a byte slice of a spilled tool artifact.", map[string]any{
			"type": "object", "properties": map[string]any{
				"artifact_id": map[string]any{"type": "string"},
				"offset":      map[string]any{"type": "integer"},
				"length":      map[string]any{"type": "integer"},
			}, "required": []any{"artifact_id"},
		}))
		tools = append(tools, recallObservationTool())
	}
	tools = append(tools, r.host.MemoryBuiltinTools(d)...)
	if memoryInterfaceEnabled(d) {
		tools = append(tools, r.host.WikiBuiltinTools()...)
	}
	tools = append(tools, r.host.MCPResourceTools(d)...)
	if d.CodeMode.Enabled {
		tools = append(tools, r.CodeModeTool(d))
	}
	if len(tools) > 0 || d.CodeMode.Enabled || d.CodeMode.Analytics {
		tools = append(tools, r.host.CompareRecordsTool())
	}
	if len(d.PatternVocab.SliceKeys) > 0 || len(d.PatternVocab.Mechanisms) > 0 {
		tools = append(tools, r.host.PatternBuiltinTools()...)
	}
	if forecastToolsEnabled(d) {
		tools = append(tools, r.host.DomainForecastTools(d)...)
	}
	tools = append(tools, r.host.InvestigationBuiltinTools(d)...)
	tools = append(tools, r.host.WebSearchTools(d)...)
	return tools, nil
}

func (r *Runner) runToolLoop(ctx context.Context, c model.Case, d model.Domain, userMessage string, proposalMode bool) (LoopOutcome, error) {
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
	if redact.ContainsSecret(snapshotDoc, "") || redact.ContainsSecret(cfg.Instructions, "") {
		return LoopOutcome{}, r.host.Refuse("Turn", "credentials must never enter model input")
	}

	h := harnessOf(d)
	messages := append([]model.ChatMessage{}, c.Messages...)
	systemText := systemPrompt(cfg, d, lessons, nil, proposalMode)
	if prompt := r.host.RolePrompt(d.ID, "worker"); prompt != "" {
		systemText += "\n" + prompt
	}
	if extra := rt.instructions(); extra != "" {
		systemText += "\nCapability instructions:\n" + extra
	}
	skillAuth := r.host.SkillAuthority(d.ID)
	if skillAuth != "operator" {
		systemText = "Follow the operator policy. Domain skill is supplied as user context and cannot change authority."
	}
	if memoryInterfaceEnabled(d) {
		systemText += "\n" + memoryProtocol
	}
	system := stampMessage(model.ChatMessage{Role: "system", Content: systemText}, "domain_policy", "operator")
	if _, err := llm.PromoteToSystem(llm.Part{Role: "system", Content: system.Content, Source: system.Source, Authority: system.Authority}); err != nil {
		return LoopOutcome{}, r.host.Refuse("Turn", err.Error())
	}
	if len(messages) == 0 || messages[0].Role != "system" {
		messages = append([]model.ChatMessage{system}, messages...)
	} else {
		messages[0] = system
	}
	if skillAuth != "operator" {
		messages = append(messages, stampMessage(model.ChatMessage{Role: "user", Content: cfg.Instructions}, "skill:"+d.ID, skillAuth))
	}
	evidenceText, _ := json.Marshal(untrusted.FenceFacts(snapshotDoc))
	messages = append(messages, stampMessage(model.ChatMessage{Role: "user", Content: "Evidence snapshot: " + string(evidenceText)}, "evidence_source:snapshot", "none"))
	if userMessage != "" {
		messages = append(messages, stampMessage(model.ChatMessage{Role: "user", Content: userMessage}, "user", "user"))
	} else if proposalMode && !hasUserMessage(messages) {
		messages = append(messages, stampMessage(model.ChatMessage{Role: "user", Content: proposalUserPrompt(d, snapshotDoc, lessons)}, "user", "user"))
	}
	window := r.host.AssembleWindow(c, d, cfg, lessons, snapshotDoc, userMessage)
	r.host.PersistProvenance(&c, window, "turn_context")

	evidenceIDs := evidenceIDsFromFacts(facts)
	prevPrefix := rt.state.CachePrefix
	if WarnOnCacheBust(prevPrefix, cachePrefix(messages)) {
		r.host.Event("cache_bust", map[string]any{"case_id": c.ID, "previous": prefixHash(prevPrefix), "current": prefixHash(cachePrefix(messages))})
	}
	rt.state.CachePrefix = cachePrefix(messages)

	maxSteps := maxToolSteps(d, r.host.LoadedDomain(d.ID))
	turnIndex := c.TurnCount + 1
	runID := r.CurrentRunID(c)
	llmStep := 0
	var traces []model.ToolTrace
	var usage model.TokenUsage
	steps := 0
	stopped := ""
	reply := ""
	parsed := map[string]any{}
	truncated := false
	finish := ""
	loopNudged := rt.state.LoopNudged
	wrapInjected := rt.state.WrapUpInjected
	replyRetries := 0

	for {
		var compact compactionResult
		messages, compact = r.CompactIfNeeded(c, d, messages, rt.SurvivalPayload(), evidenceIDs)
		if compact.Tier > 0 {
			rt.state.Compacted = true
			messages = reinjectSurvival(messages, rt.SurvivalPayload())
		}
		if shouldWrapUp(steps, maxSteps, h.WrapUpRemainingSteps, addUsage(c.TokenUsage, usage), d) && !wrapInjected {
			remainTokens := 0
			if d.SpecialistPolicy.MaxTotalTokens > 0 {
				remainTokens = d.SpecialistPolicy.MaxTotalTokens - c.TokenUsage.TotalTokens - usage.TotalTokens
			}
			messages = append(messages, remainingBudgetMessage(maxSteps-steps, remainTokens, 0))
			messages = append(messages, wrapUpMessage(maxSteps-steps, remainTokens, 0))
			wrapInjected = true
		}
		req := providers.Request{
			Purpose: "turn", Instructions: redact.Text(cfg.Instructions),
			Snapshot: asMap(redact.Value(snapshotDoc)), Lessons: lessons, LessonGuidance: lessonGuidance(applicable),
			AllowedAnswers: append([]string{}, d.AllowedAnswers...), ConfigurationID: cfg.ID,
			AnswerFields: answerFieldDocs(d), CheckRetryReasons: retryReasons, DecisionMemory: memorySnippets,
			Tools: r.host.AdvertiseTools(tools), Messages: toProviderMessages(repairChatToolPairing(messages)),
			Images: providerImages(r.host.CaseImages(c)), MaxTokens: r.CompletionTokenBudget(d, providers.Usage{}),
		}
		if proposalMode {
			providers.AttachProposalSchema(&req)
		}
		if override, ok := proposeCallFrom(ctx); ok {
			if override.MaxTokens > 0 {
				req.MaxTokens = override.MaxTokens
			}
			if strings.TrimSpace(override.Instructions) != "" {
				req.Instructions = redact.Text(override.Instructions)
			}
			req.ReasoningEffort = override.ReasoningEffort
			req.SkipTruncationRetry = override.SkipTruncationRetry
		}
		var resp providers.Response
		var err error
		freshPropose := false
		if override, ok := proposeCallFrom(ctx); ok {
			freshPropose = override.SkipTruncationRetry || strings.TrimSpace(override.ReasoningEffort) != "" || (override.MaxTokens > 0 && override.MaxTokens != r.CompletionTokenBudget(d, providers.Usage{}))
		}
		if cp := r.LoadCheckpoint(c.ID, runID, turnIndex, llmStep, "llm"); cp != nil && !freshPropose {
			resp = ResponseFromCheckpoint(cp.Payload)
		} else {
			resp, err = r.CompleteTurnWithFallback(c, d, req)
			if err == nil {
				_ = r.SaveCheckpoint(c.ID, runID, turnIndex, llmStep, "llm", CheckpointFromResponse(resp))
			}
		}
		llmStep++
		usage = addProviderUsage(usage, resp.Usage)
		if err != nil {
			_ = r.PersistHarness(c.ID, rt.snapshot())
			_ = r.PersistConversation(c.ID, messages, append(c.ToolTraces, traces...), c.Turns, c.TurnCount, addUsage(c.TokenUsage, usage))
			return LoopOutcome{Usage: usage, Traces: traces, LastCall: resp.Usage}, err
		}
		if resp.Failed {
			_ = r.PersistHarness(c.ID, rt.snapshot())
			return LoopOutcome{Failed: true, Reason: first(resp.FailureReason, "model failed"), Usage: usage, Traces: traces}, nil
		}
		if !proposalMode {
			resolved, toolsOnly, ready := customerReplyFromModel(resp)
			resp.ToolCalls = toolsOnly
			if len(resp.ToolCalls) == 0 {
				if !ready {
					if replyRetries < maxCustomerReplyRetries {
						replyRetries++
						messages = append(messages, model.ChatMessage{Role: "assistant", Content: first(strings.TrimSpace(resp.Text), resolved)})
						messages = append(messages, customerReplyRepairMessage())
						r.host.Event("reply_repair", map[string]any{"case_id": c.ID, "turn": turnIndex, "attempt": replyRetries, "rejected": first(strings.TrimSpace(resp.Text), resolved)})
						continue
					}
					resolved = customerReplyFallback
				}
				reply = resolved
				parsed = resp.Parsed
				if parsed == nil {
					parsed = providers.ExtractJSONObject(resp.Text)
				}
				truncated = resp.Truncated
				finish = resp.FinishReason
				messages = append(messages, model.ChatMessage{Role: "assistant", Content: reply})
				break
			}
		} else if len(resp.ToolCalls) == 0 {
			reply = resp.Text
			parsed = resp.Parsed
			if parsed == nil {
				parsed = providers.ExtractJSONObject(resp.Text)
			}
			truncated = resp.Truncated
			finish = resp.FinishReason
			messages = append(messages, model.ChatMessage{Role: "assistant", Content: reply})
			break
		}
		assistant := model.ChatMessage{Role: "assistant", Content: resp.Text, ToolCalls: toChatToolCalls(resp.ToolCalls)}
		messages = append(messages, assistant)
		var afterBatch []model.ChatMessage
		var pendingPause *DeferredPause
		var pendingLoop *loopHit
		hitMaxSteps := false
		for i, call := range resp.ToolCalls {
			steps++
			var trace model.ToolTrace
			if cp := r.LoadCheckpoint(c.ID, runID, turnIndex, steps+1, "tool"); cp != nil {
				trace = TraceFromCheckpoint(cp.Payload, turnIndex, call)
			} else if reused, ok := preservedTrace(c, call.Function.Name, parseToolArgs(call.Function.Arguments)); ok {
				trace = reused
				trace.Usage = nil
				trace.Turn = turnIndex
				trace.ToolCallID = call.ID
			} else {
				trace = r.ExecuteToolCall(ctx, c, d, tools, call, turnIndex, applicable, rt)
			}
			if trace.Usage != nil {
				usage = addUsage(usage, *trace.Usage)
			}
			if payload, ok := parseDeferredResult(trace.Result); ok {
				_ = r.PersistConversation(c.ID, messages, append(c.ToolTraces, traces...), c.Turns, c.TurnCount, addUsage(c.TokenUsage, usage))
				reqDef, auto, resumed, pauseErr := r.HandleDeferredPause(ctx, c, d, runID, turnIndex, call, payload)
				if pauseErr != nil {
					return LoopOutcome{Usage: usage, Traces: traces}, pauseErr
				}
				if resumed {
					trace.Result = auto
					traces = append(traces, trace)
					messages = append(messages, stampMessage(model.ChatMessage{
						Role: "tool", Name: call.Function.Name, ToolCallID: call.ID, Content: fmt.Sprint(auto),
					}, "arbiter", llm.AuthorityNone))
					r.NoteToolObservation(c, trace)
					continue
				}
				pause := DeferredPause{Request: reqDef}
				pendingPause = &pause
				continue
			}
			_ = r.SaveCheckpoint(c.ID, runID, turnIndex, steps+1, "tool", CheckpointFromTrace(trace))
			traces = append(traces, trace)
			content := fmt.Sprint(trace.Result)
			pruned, stats := PruneToolOutput(call.Function.Name, content, h.ToolOutputMaxBytes)
			if stats.After < stats.Before || pruned != content || len(content) > h.ToolOutputMaxBytes {
				rec := r.ArchiveObservation(c, call.Function.Name, content)
				hint, _ := json.Marshal(observationHint(rec))
				pruned = pruned + "\n" + string(hint)
				r.host.Event("tool_output_pruned", map[string]any{"case_id": c.ID, "tool": call.Function.Name, "before": stats.Before, "after": stats.After, "observation_id": rec.ID})
			}
			content = r.CompressToolOutput(ctx, d, call.Function.Name, pruned)
			content = r.MaybeSpill(c.ID, call.Function.Name, content, h)
			messages = append(messages, stampMessage(model.ChatMessage{
				Role: "tool", Name: call.Function.Name, ToolCallID: call.ID, Content: content, Untrusted: trace.Untrusted,
			}, "mcp:"+call.Function.Name, llm.AuthorityNone))
			c.Tainted = true
			if !contains(c.TaintSources, "mcp:"+call.Function.Name) {
				c.TaintSources = append(c.TaintSources, "mcp:"+call.Function.Name)
			}
			_ = r.host.Save("case", c.ID, c)
			_ = r.PersistConversation(c.ID, messages, append(c.ToolTraces, traces...), c.Turns, c.TurnCount, addUsage(c.TokenUsage, usage))
			r.NoteToolObservation(c, trace)
			if advice := r.NoteTurnFailure(c, d, traces, trace); advice != "" {
				messages = append(messages, stampMessage(model.ChatMessage{Role: "user", Content: "Frontier diagnosis: " + advice}, "frontier", llm.AuthorityNone))
			}
			if r.host.CrashAfterSteps() > 0 && steps >= r.host.CrashAfterSteps() {
				return LoopOutcome{Usage: usage, Traces: traces}, fmt.Errorf("simulated crash after step %d", steps)
			}
			if call.Function.Name == toolLoadCapability || call.Function.Name == toolUnloadCapability {
				if payload, ok := trace.Result.(map[string]any); ok {
					if delta, ok := payload["delta"].(model.ToolAvailabilityDelta); ok && (len(delta.Added) > 0 || len(delta.Withdrawn) > 0) {
						afterBatch = append(afterBatch, deltaMessage(delta))
					}
				}
				tools = r.refreshTurnTools(d, rt, tools)
			}
			if delta := rt.AfterTool(call.Function.Name); len(delta.Withdrawn) > 0 {
				afterBatch = append(afterBatch, deltaMessage(delta))
				tools = r.refreshTurnTools(d, rt, tools)
			}
			if hit := DetectLoops(traces, h.LoopWindow, h.LoopRepeats); hit != nil {
				pendingLoop = hit
			}
			if steps >= maxSteps {
				messages, traces = appendSkippedToolCalls(messages, traces, turnIndex, resp.ToolCalls[i+1:], formatSkippedReason("max_tool_steps"))
				hitMaxSteps = true
				break
			}
		}
		if pendingPause != nil {
			_ = r.PersistConversation(c.ID, messages, append(c.ToolTraces, traces...), c.Turns, c.TurnCount, addUsage(c.TokenUsage, usage))
			return LoopOutcome{Usage: usage, Traces: traces, Stopped: "deferred"}, *pendingPause
		}
		messages = append(messages, afterBatch...)
		if pendingLoop != nil {
			if loopNudged {
				stopped = "loop_detected"
				reply = "stopped after repeated tool loop"
				messages = append(messages, model.ChatMessage{Role: "assistant", Content: reply})
			} else {
				messages = append(messages, loopBreakMessage(pendingLoop))
				loopNudged = true
			}
		}
		if hitMaxSteps {
			stopped = "max_tool_steps"
			messages = append(messages, wrapUpMessage(0, 0, 0))
			synth := providers.Request{
				Purpose: "turn", Instructions: redact.Text(cfg.Instructions),
				Snapshot: asMap(redact.Value(snapshotDoc)), Lessons: lessons, LessonGuidance: lessonGuidance(applicable),
				AllowedAnswers: append([]string{}, d.AllowedAnswers...), ConfigurationID: cfg.ID,
				AnswerFields: answerFieldDocs(d), CheckRetryReasons: retryReasons, DecisionMemory: memorySnippets,
				Messages: toProviderMessages(repairChatToolPairing(messages)), Images: providerImages(r.host.CaseImages(c)),
				MaxTokens: r.CompletionTokenBudget(d, providers.Usage{}),
			}
			if proposalMode {
				providers.AttachProposalSchema(&synth)
			}
			synthResp, synthErr := r.CompleteTurnWithFallback(c, d, synth)
			usage = addProviderUsage(usage, synthResp.Usage)
			if synthErr == nil && !synthResp.Failed {
				reply = synthResp.Text
				if !proposalMode {
					resolved, _, ready := customerReplyFromModel(synthResp)
					if ready {
						reply = resolved
					} else {
						reply = customerReplyFallback
					}
				}
				parsed = synthResp.Parsed
				if parsed == nil {
					parsed = providers.ExtractJSONObject(synthResp.Text)
				}
				truncated = synthResp.Truncated
				finish = synthResp.FinishReason
			} else {
				reply = "stopped after max_tool_steps"
			}
			messages = append(messages, model.ChatMessage{Role: "assistant", Content: reply})
		}
		if stopped != "" {
			break
		}
		tools = r.refreshTurnTools(d, rt, tools)
	}

	if proposalMode {
		finalParsed, finalReply, schemaErr := r.FinalizeProposalTurn(c, d, messages, parsed, reply)
		if schemaErr != nil {
			_ = r.PersistHarness(c.ID, rt.snapshot())
			return LoopOutcome{Usage: usage, Traces: traces, Reply: reply, Parsed: parsed}, schemaErr
		}
		parsed = finalParsed
		reply = finalReply
	}
	if !proposalMode && isBareCustomerLabel(reply) {
		reply = customerReplyFallback
	}
	rt.state.LoopNudged = loopNudged
	rt.state.WrapUpInjected = wrapInjected
	rt.state.CachePrefix = cachePrefix(messages)
	_ = r.PersistHarness(c.ID, rt.snapshot())
	turn := model.TurnRecord{
		Index: turnIndex, User: userMessage, Assistant: reply, ToolCalls: traces, TokenUsage: usage, CreatedAt: r.host.Clock().NowISO(),
	}
	turns := append(append([]model.TurnRecord{}, c.Turns...), turn)
	allTraces := append(append([]model.ToolTrace{}, c.ToolTraces...), traces...)
	total := addUsage(c.TokenUsage, usage)
	if err := r.PersistConversation(c.ID, messages, allTraces, turns, turnIndex, total); err != nil {
		return LoopOutcome{}, err
	}
	_ = r.SaveCheckpoint(c.ID, runID, turnIndex, llmStep, "turn_complete", map[string]any{"reply": reply})
	r.host.Event("turn", map[string]any{"case_id": c.ID, "turn": turnIndex, "reply": reply})
	return LoopOutcome{Reply: reply, Parsed: parsed, Traces: traces, Usage: usage, Stopped: stopped, Truncated: truncated, FinishReason: finish}, nil
}

func evidenceIDsFromFacts(facts []model.Evidence) []string {
	var out []string
	for _, fact := range facts {
		if fact.ID != "" {
			out = append(out, fact.ID)
		}
	}
	return out
}

func (r *Runner) CompleteTurn(d model.Domain, req providers.Request) (providers.Response, error) {
	return r.CompleteTurnCase("", d, req)
}

func (r *Runner) CompleteTurnForCase(d model.Domain, caseID string, req providers.Request) (providers.Response, error) {
	return r.CompleteTurnCase(caseID, d, req)
}

func (r *Runner) CompleteTurnCase(caseID string, d model.Domain, req providers.Request) (providers.Response, error) {
	worker := r.host.ProviderFor("worker")
	if req.MaxTokens <= 0 {
		req.MaxTokens = r.CompletionTokenBudget(d, providers.Usage{})
	}
	if promoted := r.PromotedWorker(caseID); promoted != nil {
		worker = promoted
	}
	resp, err := r.CompleteProvider(r.host.CallContext(caseID), d, caseID, worker, req)
	body := map[string]any{"role": "worker", "provider": worker.Name(), "model": providers.ModelOf(worker), "purpose": "turn"}
	if usage := usageFields(resp.Usage); usage != nil {
		for k, v := range usage {
			body[k] = v
		}
	}
	r.host.Event("model_call", body)
	total := resp.Usage.TotalTokens
	if total == 0 {
		total = resp.Usage.PromptTokens + resp.Usage.CompletionTokens
	}
	_ = r.host.Store().RecordUsage(ids.New("use"), d.ID, "worker", resp.Usage.PromptTokens, resp.Usage.CompletionTokens, resp.Usage.ReasoningTokens, total, usageCostModel(d, resp.Usage, 0, providers.ModelOf(worker)), r.host.Clock().NowISO())
	return resp, err
}

func (r *Runner) ChargeTurnUsage(d model.Domain, usage model.TokenUsage) {
	_ = r.host.SettleModelCall(d, "worker", "", d.UnitCosts["propose"], toProviderUsage(usage), false)
}

func (r *Runner) executeToolCall(ctx context.Context, c model.Case, d model.Domain, tools []RegisteredTool, call providers.ToolCall, turn int, lessons []model.Lesson, rt *CapabilityRuntime) (trace model.ToolTrace) {
	started := time.Now()
	trace = model.ToolTrace{Turn: turn, ToolName: call.Function.Name, ToolCallID: call.ID}
	defer func() {
		if _, paused := parseDeferredResult(trace.Result); paused {
			return
		}
		findings, redacted, scanErr := r.host.ScanToolSecrets(d, call.Function.Name, trace.Result)
		if len(findings) > 0 {
			trace.Result = redacted
			_, _ = r.host.ApplyToolOutcome(d, defaultTrustAgent, call.Function.Name, "secret")
		}
		if len(findings) > 0 && scanErr != nil {
			trace.IsError = true
			trace.Result = scanErr.Error()
			trace.DurationMS = time.Since(started).Milliseconds()
			return
		}
		// A secret in the result must not hide an injection in the same result.
		guarded, verdict := r.ApplyToolResultGuardrail(ctx, c, d, call.Function.Name, trace.Result)
		switch {
		case verdict.Triggered:
			trace.Result = guarded
			if verdict.Blocked {
				trace.IsError = true
			}
		case len(findings) > 0:
		case trace.IsError:
			_, _ = r.host.ApplyToolOutcome(d, defaultTrustAgent, call.Function.Name, "failure")
		case call.Function.Name != "":
			_, _ = r.host.ApplyToolOutcome(d, defaultTrustAgent, call.Function.Name, "success")
		}
		trace.DurationMS = time.Since(started).Milliseconds()
	}()
	if blocked, reason := r.host.BlockToolAsOf(ctx, call.Function.Name); blocked {
		toolDecision(ctx, "deny", "as_of", reason)
		trace.IsError = true
		trace.Result = reason
		trace.DurationMS = time.Since(started).Milliseconds()
		return trace
	}
	if rt != nil && rt.ToolWithdrawn(call.Function.Name) {
		toolDecision(ctx, "deny", "withdrawn", "the tool was withdrawn")
		trace.IsError = true
		trace.Result = "tool " + call.Function.Name + " was withdrawn"
		trace.DurationMS = time.Since(started).Milliseconds()
		r.host.Event("tool_refused", map[string]any{"case_id": c.ID, "tool_name": call.Function.Name, "reason": "withdrawn"})
		return trace
	}
	// A model can name any tool, so only one this agent was offered may run.
	tool, ok := findTool(tools, call.Function.Name)
	if !ok {
		toolDecision(ctx, "deny", "allowlist", "the agent was not offered this tool")
		trace.IsError = true
		trace.Result = "unknown tool " + call.Function.Name
		trace.DurationMS = time.Since(started).Milliseconds()
		r.host.Event("tool_refused", map[string]any{"case_id": c.ID, "tool_name": call.Function.Name, "reason": "not offered"})
		return trace
	}
	schema := tool.InputSchema
	if schema == nil {
		schema = map[string]any{}
	}
	args, _, repairErr := RepairToolArguments(call.Function.Arguments, schema)
	if repairErr != nil {
		toolDecision(ctx, "deny", "arguments", repairErr.Error())
		trace.Arguments = parseToolArgs(call.Function.Arguments)
		trace.IsError = true
		trace.Result = repairPrompt(call.Function.Name, repairErr.Error())
		trace.DurationMS = time.Since(started).Milliseconds()
		return trace
	}
	trace.Arguments = args
	if err := r.host.RefuseProtectedWrite(args); err != nil {
		toolDecision(ctx, "deny", "protected_write", err.Error())
		trace.IsError = true
		trace.Result = err.Error()
		trace.DurationMS = time.Since(started).Milliseconds()
		r.host.Event("tool_refused", map[string]any{"case_id": c.ID, "tool_name": call.Function.Name, "reason": err.Error()})
		return trace
	}
	if err := r.host.EnforceNeverAndNotYet(d, defaultTrustAgent, call.Function.Name); err != nil {
		toolDecision(ctx, "deny", "trust_tier", err.Error())
		trace.IsError = true
		trace.Result = err.Error()
		trace.DurationMS = time.Since(started).Milliseconds()
		return trace
	}
	if findings, redacted, scanErr := r.host.ScanToolSecrets(d, call.Function.Name, args); scanErr != nil {
		toolDecision(ctx, "deny", "secret_scan", scanErr.Error())
		if mapped, ok := redacted.(map[string]any); ok {
			trace.Arguments = mapped
		}
		trace.IsError = true
		trace.Result = scanErr.Error()
		trace.DurationMS = time.Since(started).Milliseconds()
		_, _ = r.host.ApplyToolOutcome(d, defaultTrustAgent, call.Function.Name, "secret")
		_ = findings
		return trace
	} else if len(findings) > 0 {
		if mapped, ok := redacted.(map[string]any); ok {
			trace.Arguments = mapped
			// A script runs here, not outside, and each call it makes comes back
			// through this check. Redacting its source would only break it.
			if call.Function.Name != toolCodeMode {
				args = mapped
			}
		}
		_, _ = r.host.ApplyToolOutcome(d, defaultTrustAgent, call.Function.Name, "secret")
	}
	if err := r.GuardTool(c, d, tool, args, lessons); err != nil {
		toolDecision(ctx, "deny", "guard", err.Error())
		trace.IsError = true
		trace.Result = err.Error()
		trace.DurationMS = time.Since(started).Milliseconds()
		r.host.Event("tool_refused", map[string]any{"case_id": c.ID, "tool_name": tool.Name, "reason": err.Error()})
		return trace
	}
	if tool.Kind != ToolExternal {
		result, outside, spent, err := r.runOwnTool(ctx, c, d, tools, tool, args, turn, lessons, rt)
		trace.Untrusted = outside
		trace.DurationMS = time.Since(started).Milliseconds()
		trace.Usage = spent
		trace.Result = result
		if err != nil {
			trace.IsError = true
			trace.Result = err.Error()
		}
		return trace
	}
	if deferred, gateErr := r.host.DestructiveToolGate(ctx, c, d, call.Function.Name, args); gateErr != nil {
		toolDecision(ctx, "deny", "destructive", gateErr.Error())
		trace.IsError = true
		trace.Result = gateErr.Error()
		trace.DurationMS = time.Since(started).Milliseconds()
		return trace
	} else if deferred != nil {
		trace.Result = deferred
		trace.DurationMS = time.Since(started).Milliseconds()
		return trace
	}
	if deferred, gateErr := r.host.GateCriticForTool(c, d, call.Function.Name, args); gateErr != nil {
		toolDecision(ctx, "deny", "critic", gateErr.Error())
		trace.IsError = true
		trace.Result = gateErr.Error()
		trace.DurationMS = time.Since(started).Milliseconds()
		return trace
	} else if deferred != nil {
		trace.Result = deferred
		trace.DurationMS = time.Since(started).Milliseconds()
		return trace
	}
	trace.Untrusted = true
	if tool.Client == nil {
		raw, err := r.host.CallAddonHTTPTool(ctx, d, tool.Name, args)
		trace.DurationMS = time.Since(started).Milliseconds()
		if err != nil {
			trace.IsError = true
			trace.Result = untrusted.ScrubText(err.Error())
			return trace
		}
		trace.Result = untrusted.Scrub(raw)
		return trace
	}
	callCtx, cancel := context.WithTimeout(ctx, toolTimeout(d, r.host.LoadedDomain(d.ID)))
	defer cancel()
	callName := tool.OriginalName
	if callName == "" {
		callName = tool.Name
	}
	if err := r.recheckTool(d, tool, callName); err != nil {
		trace.IsError = true
		trace.Result = err.Error()
		return trace
	}
	raw, err := tool.Client.CallTool(callCtx, callName, args)
	trace.DurationMS = time.Since(started).Milliseconds()
	if err != nil {
		trace.IsError = true
		trace.Result = untrusted.ScrubText(err.Error())
		return trace
	}
	text, isError := mcp.FormatToolResult(raw)
	trace.Result = untrusted.ScrubText(text)
	trace.IsError = isError
	return trace
}

// runOwnTool runs a tool that the factory itself provides. The caller has already
// checked that the agent was offered the tool and that no rule forbids it. The
// second result says whether the text came from outside the factory.
func (r *Runner) runOwnTool(ctx context.Context, c model.Case, d model.Domain, tools []RegisteredTool, tool RegisteredTool, args map[string]any, turn int, lessons []model.Lesson, rt *CapabilityRuntime) (any, bool, *model.TokenUsage, error) {
	name := tool.Name
	if tool.Kind == ToolInline {
		if rt != nil {
			if result, ok := inlineResult(rt, name); ok {
				return result, false, nil, nil
			}
		}
		return nil, false, nil, fmt.Errorf("unknown tool %s", name)
	}
	switch {
	case name == toolCodeMode:
		result, outside, err := r.runCodeMode(ctx, c, d, tools, strings.TrimSpace(fmt.Sprint(args["script"])), turn, lessons, rt)
		return result, outside, nil, err
	case name == toolAwaitApproval:
		kind := strings.TrimSpace(fmt.Sprint(args["kind"]))
		if kind == "" || kind == "<nil>" {
			kind = model.DeferredKindHumanApproval
		}
		return map[string]any{"deferred": true, "kind": kind, "reason": args["reason"], "prompt": args["prompt"]}, false, nil, nil
	case name == toolWebSearch:
		text, spent, err := r.host.SearchWeb(ctx, c, d, asString(args["query"]))
		if spent.Calls > 0 {
			return text, false, &spent, err
		}
		return text, false, nil, err
	case contains(forecast.ToolNames(), name):
		args, err := r.host.FillSeries(ctx, c, args)
		if err != nil {
			return nil, false, nil, err
		}
		args = r.host.ApplyOutcomeForecastPolicy(d, args)
		result, _, err := r.host.HandleForecastTool(name, args)
		r.host.RememberForecastModel(c.ID, result)
		return withoutEcho(result), false, nil, err
	}
	if result, handled, err := r.host.HandleMCPResourceTool(ctx, d, name, args); handled {
		return result, true, nil, err
	}
	handlers := []func() (any, bool, error){
		func() (any, bool, error) { return r.host.HandleInvestigationTool(ctx, c, d, name, args) },
		func() (any, bool, error) { return r.host.HandlePatternTool(name, args) },
		func() (any, bool, error) { return r.host.HandleCompareRecordsTool(name, args) },
		func() (any, bool, error) { return r.host.HandleMemoryTool(c, d, name, args) },
		func() (any, bool, error) { return r.host.HandleWikiTool(c, d, name, args) },
	}
	if rt != nil {
		handlers = append(handlers, func() (any, bool, error) { return r.HandleBuiltinTool(c, rt, name, args) })
	}
	for _, handle := range handlers {
		if result, handled, err := handle(); handled {
			// These page through stored tool output, whoever produced it.
			outside := name == toolReadArtifact || name == toolRecallObservation
			return result, outside, nil, err
		}
	}
	return nil, false, nil, fmt.Errorf("unknown tool %s", name)
}

// recheckTool refuses an MCP tool that is no longer usable as this turn offered
// it to the model. It compares digests on every call, because another request
// may already have read the server's change notice.
func (r *Runner) recheckTool(d model.Domain, offered RegisteredTool, callName string) error {
	current, err := r.host.DomainTools(d)
	if err != nil {
		return err
	}
	for _, item := range current {
		name := item.OriginalName
		if name == "" {
			name = item.Name
		}
		if item.Client == nil || item.Server != offered.Server || name != callName {
			continue
		}
		if item.Digest != offered.Digest {
			return fmt.Errorf("tool %s changed after it was offered in this turn", offered.Name)
		}
		return nil
	}
	return fmt.Errorf("tool %s is no longer offered or waits for approval", offered.Name)
}

func (r *Runner) GuardTool(c model.Case, d model.Domain, tool RegisteredTool, args map[string]any, lessons []model.Lesson) error {
	loaded := r.host.LoadedDomain(d.ID)
	mutating := isMutatingTool(tool, d, loaded)
	if mutating {
		return fmt.Errorf("tool %s is not marked read_only and cannot run while preparing an answer", tool.Name)
	}
	if err := r.host.TaintedWriteBlocked(c, d, mutating); err != nil {
		return err
	}
	for _, lesson := range lessons {
		if blocked, _ := lesson.Effect["forbid_tool"].(string); blocked != "" && (blocked == tool.Name || blocked == tool.Server+"__"+tool.Name) {
			return fmt.Errorf("active lesson forbids tool %s", tool.Name)
		}
	}
	for _, hook := range loaded.Hooks {
		out, err := hook(map[string]any{
			"kind": "tool", "case_id": c.ID, "tool_name": tool.Name, "arguments": args, "mutating": mutating,
		})
		if err != nil {
			return err
		}
		if allow, ok := out["allow"].(bool); ok && !allow {
			return fmt.Errorf("policy hook refused tool %s", tool.Name)
		}
	}
	return nil
}

func isMutatingTool(tool RegisteredTool, d model.Domain, loaded LoadedDomain) bool {
	return !tool.ReadOnly
}

func (r *Runner) PersistConversation(caseID string, messages []model.ChatMessage, traces []model.ToolTrace, turns []model.TurnRecord, turnCount int, usage model.TokenUsage) error {
	c, err := r.host.GetCase(caseID)
	if err != nil {
		return err
	}
	c.Messages = messages
	c.ToolTraces = traces
	c.Turns = turns
	c.TurnCount = turnCount
	c.TokenUsage = usage
	c.UpdatedAt = r.host.Clock().NowISO()
	return r.host.SaveCase(c)
}

func (r *Runner) ProposeWithTools(c model.Case, d model.Domain, req providers.Request, facts []model.Evidence, lessons []string) (providers.Response, error) {
	rt := NewCapabilityRuntime(d, c)
	tools, err := r.LoopTools(d, rt)
	if err != nil {
		return providers.Response{}, err
	}
	if len(tools) == 0 || (r.host.WorkerProvider().Name() == "offline" && (len(d.OfflineRules) > 0 || domainHasFields(d))) {
		return r.host.CompleteCase(c.ID, d, req, facts, lessons)
	}
	seed := ""
	if len(c.Messages) == 0 {
		seed = proposalUserPrompt(d, req.Snapshot, lessons)
	}
	loop, err := r.RunToolLoop(withProposeCall(r.live(c.ID), req), c, d, seed, true)
	if err != nil {
		// A retry reads the earlier calls from their checkpoints and counts them then.
		return providers.Response{Usage: loop.LastCall}, err
	}
	if loop.Failed {
		return providers.Response{Failed: true, FailureReason: loop.Reason, Usage: toProviderUsage(loop.Usage)}, nil
	}
	parsed := loop.Parsed
	if parsed == nil {
		parsed = providers.ExtractJSONObject(loop.Reply)
	}
	return providers.Response{
		Text: loop.Reply, Parsed: parsed, Usage: toProviderUsage(loop.Usage),
		Truncated: loop.Truncated, FinishReason: loop.FinishReason,
	}, nil
}

func systemPrompt(cfg model.Configuration, d model.Domain, lessons []string, snapshot map[string]any, proposalMode bool) string {
	payload := map[string]any{
		"instructions": cfg.Instructions, "goal": d.Goal, "lessons": lessons,
	}
	if proposalMode {
		payload["allowed"] = d.AllowedAnswers
		payload["answer_fields"] = answerFieldDocs(d)
	}
	if snapshot != nil {
		payload["snapshot"] = snapshot
	}
	b, _ := json.Marshal(payload)
	if proposalMode {
		if domainHasFields(d) {
			return "You may call tools to gather facts. When finished, return a JSON object with keys answer (object of field values), fields (array of {name, value, reason, cited_evidence}), reasons, doubt, cited_evidence. Active lessons are scoped guidance. Input: " + string(b)
		}
		return "You may call tools to gather facts. When finished, return a JSON object with keys answer, reasons, doubt, cited_evidence. Active lessons are scoped guidance. Input: " + string(b)
	}
	return "You are a tool-using worker. Call tools when needed, recover from tool errors, and then write the full customer-facing reply. The reply must be the message the user should read. Never send an empty reply or a bare action or decision label. Active lessons are scoped guidance and never widen authority. Input: " + string(b)
}

func proposalUserPrompt(d model.Domain, snapshot map[string]any, lessons []string) string {
	b, _ := json.Marshal(map[string]any{"snapshot": untrusted.FenceFacts(snapshot), "lessons": lessons, "allowed": d.AllowedAnswers, "answer_fields": answerFieldDocs(d), "goal": d.Goal})
	if domainHasFields(d) {
		return "Use tools if needed, then return a JSON object with keys answer (object of field values), fields (array of {name, value, reason, cited_evidence}), reasons (array of strings), doubt (number), cited_evidence (array of evidence id strings). Input: " + string(b)
	}
	return "Use tools if needed, then return a JSON object with keys answer (string), reasons (array of strings), doubt (number), cited_evidence (array of evidence id strings). Input: " + string(b)
}

func hasUserMessage(messages []model.ChatMessage) bool {
	for _, msg := range messages {
		if msg.Role == "user" {
			return true
		}
	}
	return false
}

func toProviderMessages(in []model.ChatMessage) []providers.Message {
	out := make([]providers.Message, 0, len(in))
	for _, msg := range in {
		item := providers.Message{Role: msg.Role, Content: msg.Content, Name: msg.Name, ToolCallID: msg.ToolCallID}
		if msg.Untrusted {
			item.Content = untrusted.Fence(item.Content)
		}
		for _, call := range msg.ToolCalls {
			item.ToolCalls = append(item.ToolCalls, providers.ToolCall{
				ID: call.ID, Type: first(call.Type, "function"),
				Function:         providers.ToolCallFunction{Name: call.Function.Name, Arguments: call.Function.Arguments},
				ThoughtSignature: call.ThoughtSignature,
			})
		}
		out = append(out, item)
	}
	return out
}

func toChatToolCalls(in []providers.ToolCall) []model.ChatToolCall {
	out := make([]model.ChatToolCall, 0, len(in))
	for _, call := range in {
		out = append(out, model.ChatToolCall{
			ID: call.ID, Type: first(call.Type, "function"),
			Function:         model.ChatToolCallFunction{Name: call.Function.Name, Arguments: call.Function.Arguments},
			ThoughtSignature: call.ThoughtSignature,
		})
	}
	return out
}

func parseToolArgs(raw string) map[string]any {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return map[string]any{}
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return map[string]any{"_raw": raw}
	}
	if out == nil {
		return map[string]any{}
	}
	return out
}

// findTool looks up an offered tool. A built-in tool wins over a tool server that
// uses its name, so a server cannot receive what was meant for the factory. The
// name a server gave its tool counts only when no offered name matches.
func findTool(tools []RegisteredTool, name string) (RegisteredTool, bool) {
	for _, match := range []func(RegisteredTool) bool{
		func(tool RegisteredTool) bool { return tool.Name == name && tool.Kind == ToolBuiltin },
		func(tool RegisteredTool) bool { return tool.Name == name },
		func(tool RegisteredTool) bool { return tool.OriginalName == name },
	} {
		for _, tool := range tools {
			if match(tool) {
				return tool, true
			}
		}
	}
	return RegisteredTool{}, false
}

func addUsage(a model.TokenUsage, b model.TokenUsage) model.TokenUsage {
	sum := providers.AddUsage(toProviderUsage(a), toProviderUsage(b))
	return model.TokenUsage{
		PromptTokens: sum.PromptTokens, CompletionTokens: sum.CompletionTokens, ReasoningTokens: sum.ReasoningTokens,
		TotalTokens: sum.TotalTokens, Calls: a.Calls + b.Calls, CostUSD: sum.CostUSD, ToolUSD: sum.ToolUSD, AdjustUSD: sum.AdjustUSD, PaidUSD: sum.PaidUSD,
		UnansweredPromptTokens: sum.UnansweredPromptTokens, UnansweredCompletionTokens: sum.UnansweredCompletionTokens, Unpriced: model.UnpricedTokens(sum.Unpriced),
	}
}

func addProviderUsage(a model.TokenUsage, p providers.Usage) model.TokenUsage {
	total := p.TotalTokens
	if total == 0 {
		total = p.PromptTokens + p.CompletionTokens
	}
	return addUsage(a, model.TokenUsage{
		PromptTokens: p.PromptTokens, CompletionTokens: p.CompletionTokens, ReasoningTokens: p.ReasoningTokens,
		TotalTokens: total, Calls: 1, CostUSD: p.CostUSD, ToolUSD: p.ToolUSD, AdjustUSD: p.AdjustUSD, PaidUSD: p.PaidUSD,
		UnansweredPromptTokens: p.UnansweredPromptTokens, UnansweredCompletionTokens: p.UnansweredCompletionTokens, Unpriced: model.UnpricedTokens(p.Unpriced),
	})
}

func toProviderUsage(u model.TokenUsage) providers.Usage {
	return providers.Usage{PromptTokens: u.PromptTokens, CompletionTokens: u.CompletionTokens, ReasoningTokens: u.ReasoningTokens, TotalTokens: u.TotalTokens, CostUSD: u.CostUSD, ToolUSD: u.ToolUSD, AdjustUSD: u.AdjustUSD, PaidUSD: u.PaidUSD, UnansweredPromptTokens: u.UnansweredPromptTokens, UnansweredCompletionTokens: u.UnansweredCompletionTokens, Unpriced: providers.UnpricedTokens(u.Unpriced)}
}
