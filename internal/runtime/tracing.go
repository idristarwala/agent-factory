package runtime

import (
	"context"
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/providers"
)

// This file holds the spans of a case's steps. Each function here starts the
// span, calls the step, and records how it ended. A new step needs one too: see
// docs/agents/tracing.md.

// live keeps the running step of a case as the trace parent and leaves out the
// worker's cancellation and any point-in-time cutoff.
func (r *Runner) live(caseID string) context.Context { return obs.Detach(r.host.CallContext(caseID)) }

// step starts the span of one step of a case. Steps that start before it ends
// become its children.
func (r *Runner) step(caseID, name string, opts ...obs.StartOption) (context.Context, *obs.Span) {
	return obs.StartStep(r.live(caseID), name, opts...)
}

// endStep records how a step ended. A pause for a person is not an error.
func endStep(span *obs.Span, err error) {
	if _, paused := IsDeferredPause(err); paused {
		span.Set("agent_factory.stop_reason", "deferred")
	} else {
		span.FailErr(err)
	}
	span.End()
}

// Propose prepares an answer for a case.
func (r *Runner) Propose(caseID, configurationID string) (prop model.Proposal, err error) {
	ctx, span := r.step(caseID, "case.propose")
	defer func() {
		span.Set("agent_factory.proposal.id", prop.ID)
		endStep(span, err)
	}()
	return r.propose(ctx, caseID, configurationID)
}

// RunTurn answers one message on a case.
func (r *Runner) RunTurn(caseID, message string) (out TurnResult, err error) {
	ctx, span := r.step(caseID, "case.turn")
	defer func() {
		span.Set("agent_factory.turn", out.Turn)
		span.Set("agent_factory.stop_reason", first(out.Stopped, "reply"))
		endStep(span, err)
	}()
	return r.runTurn(ctx, caseID, message)
}

func agentSpan(name, role string, opts ...obs.StartOption) (string, []obs.StartOption) {
	return "invoke_agent " + name, append(opts, obs.WithAttrs(
		"gen_ai.operation.name", "invoke_agent", "gen_ai.agent.name", name, "agent_factory.agent.role", role))
}

// RunToolLoop runs the single worker until it answers, pauses or hits a limit.
func (r *Runner) RunToolLoop(ctx context.Context, c model.Case, d model.Domain, userMessage string, proposalMode bool) (out LoopOutcome, err error) {
	name, opts := agentSpan("worker", "worker")
	ctx, span := obs.StartStep(obs.WithCaseID(ctx, c.ID), name, opts...)
	defer func() { endLoop(span, out, err) }()
	return r.runToolLoop(ctx, c, d, userMessage, proposalMode)
}

// RunToolLoopResume continues a paused or interrupted worker.
func (r *Runner) RunToolLoopResume(ctx context.Context, caseID string, d model.Domain, runID string, turn int, messages []model.ChatMessage) (out LoopOutcome, err error) {
	name, opts := agentSpan("worker", "worker", obs.WithAttrs("agent_factory.resumed", true))
	ctx, span := obs.StartStep(obs.WithCaseID(ctx, caseID), name, opts...)
	defer func() { endLoop(span, out, err) }()
	return r.runToolLoopResume(ctx, caseID, d, runID, turn, messages)
}

func endLoop(span *obs.Span, out LoopOutcome, err error) {
	span.Set("agent_factory.tool_calls", len(out.Traces))
	span.Set("agent_factory.stop_reason", first(out.Stopped, first(out.FinishReason, "reply")))
	if out.Failed {
		span.Fail("model_failed", out.Reason)
	}
	endStep(span, err)
}

// ExecuteToolCall runs one tool call through the gates that may refuse it.
func (r *Runner) ExecuteToolCall(ctx context.Context, c model.Case, d model.Domain, tools []RegisteredTool, call providers.ToolCall, turn int, lessons []model.Lesson, rt *CapabilityRuntime) (trace model.ToolTrace) {
	name := call.Function.Name
	ctx, span := obs.StartStep(obs.WithDomain(obs.WithCaseID(ctx, c.ID), d.ID), "execute_tool "+name, obs.WithAttrs(
		"gen_ai.operation.name", "execute_tool", "gen_ai.tool.name", name, "gen_ai.tool.call.id", call.ID, "gen_ai.tool.type", "function",
		"agent_factory.turn", turn, "agent_factory.tool.decision", "allow"))
	defer func() {
		if obs.CapturesContent(ctx) {
			span.Set("gen_ai.tool.call.arguments", obs.Content(trace.Arguments))
			span.Set("gen_ai.tool.call.result", obs.Content(trace.Result))
		}
		if payload, paused := parseDeferredResult(trace.Result); paused {
			toolDecision(ctx, "defer", deferredKind(payload), asString(payload["reason"]))
		} else if trace.IsError {
			span.Fail("tool_error", first(asString(trace.Result), "the tool failed"))
		}
		span.End()
	}()
	return r.executeToolCall(ctx, c, d, tools, call, turn, lessons, rt)
}

// toolDecision records on the tool's span which gate decided, and why.
func toolDecision(ctx context.Context, decision, gate, reason string) {
	span := obs.SpanFrom(ctx)
	span.Set("agent_factory.tool.decision", decision)
	span.Set("agent_factory.tool.gate", gate)
	span.Set("agent_factory.tool.decision_reason", reason)
}

// ProposeWithSpecialistsCall lets a team of agents prepare the answer.
func (r *Runner) ProposeWithSpecialistsCall(c model.Case, d model.Domain, req providers.Request, facts []model.Evidence, lessons []string, call SpecialistCall) (resp providers.Response, err error) {
	ctx := call.Ctx
	if ctx == nil {
		ctx = r.live(c.ID)
	}
	ctx, span := obs.StartStep(obs.WithDomain(obs.WithCaseID(ctx, c.ID), d.ID), "team.run", obs.WithAttrs("agent_factory.dry_run", call.DryRun))
	defer func() { endStep(span, err) }()
	call.Ctx = ctx
	return r.proposeWithSpecialistsCall(c, d, req, facts, lessons, call)
}

// PlanSpecialists asks the steward which agents the case needs.
func (r *Runner) PlanSpecialists(c model.Case, d model.Domain, req providers.Request, facts []model.Evidence, lessons []string, budget *SpecialistBudget, call SpecialistCall) []model.SpecialistTemplate {
	ctx, span := obs.Start(call.context(), "steward.plan")
	defer span.End()
	call.Ctx = ctx
	planned := r.planSpecialists(c, d, req, facts, lessons, budget, call)
	span.Set("agent_factory.team", roleNames(planned))
	return planned
}

// AddSpecialists shows the steward the reports and returns the agents it adds.
func (r *Runner) AddSpecialists(c model.Case, d model.Domain, req providers.Request, planned []model.SpecialistTemplate, runs []model.SpecialistRun, budget *SpecialistBudget, call SpecialistCall) ([]model.SpecialistTemplate, []model.TeamQuestion) {
	ctx, span := obs.Start(call.context(), "steward.review_team")
	defer span.End()
	call.Ctx = ctx
	added, asks := r.addSpecialists(c, d, req, planned, runs, budget, call)
	span.Set("agent_factory.team.added", roleNames(added))
	span.Set("agent_factory.team.questions", len(asks))
	return added, asks
}

func roleNames(specs []model.SpecialistTemplate) []string {
	out := make([]string, 0, len(specs))
	for _, spec := range specs {
		out = append(out, first(spec.Role, spec.ID))
	}
	return out
}

// RunSpecialist runs one agent of a team. Agents run side by side, so the span
// reaches its children only through the context.
func (r *Runner) RunSpecialist(c model.Case, d model.Domain, req providers.Request, facts []model.Evidence, lessons []string, spec model.SpecialistTemplate, policy model.SpecialistPolicy, budget *SpecialistBudget, call SpecialistCall) model.SpecialistRun {
	name, opts := agentSpan(first(spec.ID, spec.Role), first(spec.Role, spec.ID), obs.WithAttrs("gen_ai.agent.id", first(spec.ID, spec.Role)))
	ctx, span := obs.Start(obs.Branch(call.context()), name, opts...)
	defer span.End()
	call.Ctx = ctx
	run := r.runSpecialist(c, d, req, facts, lessons, spec, policy, budget, call)
	span.Set("agent_factory.turns", run.Turns)
	span.Set("agent_factory.tool_calls", len(run.ToolTraces))
	span.Set("agent_factory.cost_usd", run.Cost)
	span.Set("agent_factory.stop_reason", run.Status)
	span.Set("agent_factory.taint", run.TaintLevel)
	if run.Status == "failed" {
		span.Fail("agent_failed", run.Detail)
	}
	return run
}

// specialistTurn starts the span of one turn. The returned function ends it with
// the reason the turn stopped.
func specialistTurn(ctx context.Context, role string, turn int) (context.Context, func(reason string)) {
	ctx, span := obs.Start(ctx, "specialist.turn", obs.WithAttrs("agent_factory.agent.role", role, "agent_factory.turn", turn))
	return ctx, func(reason string) {
		span.Set("agent_factory.stop_reason", reason)
		if reason == "model_failed" {
			span.Fail(reason, "the model call failed")
		}
		span.End()
	}
}

// SynthesizeSpecialists merges the reports into one answer.
func (r *Runner) SynthesizeSpecialists(c model.Case, d model.Domain, req providers.Request, facts []model.Evidence, lessons []string, outputs []model.SpecialistRun, policy model.SpecialistPolicy, budget *SpecialistBudget, call SpecialistCall) (parsed map[string]any, usage providers.Usage, err error) {
	ctx, span := obs.Start(call.context(), "team.synthesize", obs.WithAttrs("agent_factory.team.reports", len(outputs)))
	defer func() {
		span.Set("agent_factory.team.answered", parsed != nil)
		endStep(span, err)
	}()
	call.Ctx = ctx
	return r.synthesizeSpecialists(c, d, req, facts, lessons, outputs, policy, budget, call)
}

// endReview records what a reviewer decided, and whether a model decided it.
func endReview(span *obs.Span, provider providers.Provider, verdict string, unreadable bool, err error) {
	called := provider.Name() != "offline"
	span.Set("agent_factory.review.model_called", called)
	if err == nil {
		span.Set("agent_factory.review.verdict", verdict)
		span.Set("agent_factory.review.fail_open", unreadable && (verdict == model.VerifierApprove || verdict == "confirm"))
		obs.Score(span, "", strings.TrimPrefix(span.Name(), "review."), verdictScore(verdict), verdict)
	}
	if unreadable {
		span.Fail("unreadable_verdict", "the reviewer's reply held no verdict")
	}
	endStep(span, err)
}

func verdictScore(verdict string) any {
	switch verdict {
	case model.VerifierApprove, "confirm", "correct", "accept":
		return 1.0
	case model.VerifierReject:
		return 0.0
	}
	return nil
}

// InspectProposal asks the adversarial verifier about a proposal.
func (r *Runner) InspectProposal(c model.Case, d model.Domain, prop model.Proposal, facts []model.Evidence, req providers.Request, round int) (result verifierResult, err error) {
	_, span := r.step(c.ID, "review.verifier", obs.WithAttrs("agent_factory.round", round))
	defer func() {
		span.Set("agent_factory.review.defects", len(result.Defects))
		endReview(span, r.VerifierProvider(d), result.Verdict, result.Unusable, err)
	}()
	return r.inspectProposal(c, d, prop, facts, req, round)
}

// InspectCold asks a verifier that has not seen the worker's reasoning.
func (r *Runner) InspectCold(c model.Case, d model.Domain, prop model.Proposal, facts []model.Evidence, req providers.Request, round int, lessons []string) (result coldVerifierResult, err error) {
	_, span := r.step(c.ID, "review.cold_verifier", obs.WithAttrs("agent_factory.round", round))
	defer func() { endReview(span, r.ColdVerifierProvider(d), result.Verdict, result.Unusable, err) }()
	return r.inspectCold(c, d, prop, facts, req, round, lessons)
}

// HandleDeferredPause parks a tool call that asked to wait. In autonomous mode no
// person will answer, so the arbiter does. Nothing in the payload counts as its
// verdict, because the payload comes from the tool or the model.
func (r *Runner) HandleDeferredPause(ctx context.Context, c model.Case, d model.Domain, runID string, turn int, call providers.ToolCall, payload map[string]any) (model.DeferredToolRequest, map[string]any, bool, error) {
	ctx, span := obs.StartStep(obs.WithDomain(obs.WithCaseID(ctx, c.ID), d.ID), "approval.request", obs.WithAttrs("gen_ai.tool.name", call.Function.Name, "agent_factory.approval.kind", deferredKind(payload)))
	req, auto, resumed, err := r.handleDeferredPause(ctx, c, d, runID, turn, call, payload)
	span.Set("agent_factory.approval.automatic", resumed)
	if resumed {
		span.Set("agent_factory.approval.approved", auto["approved"])
	}
	span.Set("agent_factory.approval.id", req.ID)
	endStep(span, err)
	return req, auto, resumed, err
}

// ResolveDeferred records a DeferredToolResult and resumes the paused run.
func (r *Runner) ResolveDeferred(id, actorID string, result model.DeferredToolResult) (out TurnResult, err error) {
	req, err := r.GetDeferred(id)
	if err != nil {
		return TurnResult{}, err
	}
	_, span := r.step(req.CaseID, "approval.resolve", obs.WithAttrs(
		"agent_factory.approval.id", id, "agent_factory.approval.kind", req.Kind, "agent_factory.approval.approved", result.Approved, "gen_ai.tool.name", req.ToolName))
	defer func() { endStep(span, err) }()
	return r.resolveDeferred(id, actorID, result)
}

// AppendBoard posts one message to the case board.
func (r *Runner) AppendBoard(c model.Case, d model.Domain, authorID, role, kind, body string, mentions, refs []string, usage model.TokenUsage, dryRun bool) (model.CaseBoardMessage, error) {
	return r.postBoard(c, d, newPost{authorID: authorID, role: role, kind: kind, body: body, mentions: mentions, refs: refs, usage: usage, by: factoryPost(c, authorID)}, dryRun)
}

// factoryPost is the provenance of what the factory writes about a case, which is as
// tainted as the case.
func factoryPost(c model.Case, authorID string) *model.Provenance {
	read := readCase(c, nil)
	by := &model.Provenance{AuthorKind: model.AuthorAgent, TaintLevel: read.taint, TaintSources: read.sources}
	if authorID == coordinatorID {
		by.AuthorKind = model.AuthorCoordinator
	}
	return by
}

func (r *Runner) postBoard(c model.Case, d model.Domain, in newPost, dryRun bool) (model.CaseBoardMessage, error) {
	_, span := obs.Start(r.live(c.ID), "board.publish", obs.WithKind(obs.KindProducer), obs.WithAttrs(
		"agent_factory.board.kind", in.kind, "agent_factory.agent.role", in.role, "agent_factory.board.mentions", in.mentions))
	msg, err := r.appendBoard(c, d, in, dryRun)
	span.Set("agent_factory.board.seq", msg.Seq)
	endStep(span, err)
	return msg, err
}

// readBoard reads the board messages that one agent should see.
// It says which message is the last it covers, for commitBoard once the agent has acted.
func (r *Runner) readBoard(ctx context.Context, c model.Case, spec model.SpecialistTemplate, dryRun bool) (got boardRead) {
	ctx, span := obs.Start(ctx, "board.consume", obs.WithKind(obs.KindConsumer), obs.WithAttrs("agent_factory.agent.role", spec.Role))
	defer span.End()
	got = r.readBoardStream(ctx, c, spec, dryRun)
	span.Set("agent_factory.board.bytes", len(got.text))
	span.Set("agent_factory.board.through", got.through)
	span.Set("agent_factory.taint", got.read.taint)
	return got
}
