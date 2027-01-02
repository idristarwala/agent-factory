package engine

import (
	"context"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/store"
	"github.com/idristarwala/agent-factory/internal/streams"
)

// baseContext is the context of work that belongs to no case: the trace of the
// request or job that holds this factory, and its tenant.
func (f *Factory) baseContext() context.Context {
	ctx := obs.Detach(f.traceCtx)
	return f.withStoreTenant(ctx)
}

// withStoreTenant puts the store's tenant in ctx, for tenant-scoped callees and
// for the trace. The spans of a throwaway factory stay with the tenant that
// asked for it.
func (f *Factory) withStoreTenant(ctx context.Context) context.Context {
	if f.Store == nil {
		return ctx
	}
	scoped := store.WithTenant(ctx, f.Store.CurrentTenant())
	if f.throwaway {
		return obs.WithTenant(scoped, obs.Tenant(ctx))
	}
	return scoped
}

// gradedContext is baseContext for answers that are scored against a known
// result. Their content never reaches a trace backend.
func (f *Factory) gradedContext() context.Context { return obs.WithoutContent(f.baseContext()) }

// domainContext is baseContext for work on one domain.
func (f *Factory) domainContext(domainID string) context.Context {
	return obs.WithDomain(f.baseContext(), domainID)
}

// live keeps the running step of a case as the trace parent, without the
// worker's cancellation or a point-in-time cutoff.
func (f *Factory) live(caseID string) context.Context { return obs.Detach(f.callContext(caseID)) }

// callContext is the context for a call made for a case. It carries the running
// step of the case, or the case's stored trace when nothing is running.
func (f *Factory) callContext(caseID string) context.Context {
	return f.withStoreTenant(f.stepContext(caseID))
}

func (f *Factory) stepContext(caseID string) context.Context {
	if ctx := obs.CaseContext(caseID); ctx != nil {
		return obs.WithCaseID(ctx, caseID)
	}
	base := f.baseContext()
	if caseID == "" {
		return base
	}
	ctx, err := f.CaseTraceContext(base, caseID)
	if err != nil {
		return obs.WithCaseID(base, caseID)
	}
	if obs.SameTrace(base, ctx) {
		return obs.WithDomain(obs.WithCaseID(base, caseID), obs.Domain(ctx))
	}
	if f.throwaway {
		ctx = obs.WithoutContent(obs.WithTenant(ctx, obs.Tenant(base)))
	}
	return ctx
}

// step starts the span of one step of a case, in the case's own trace. When a
// request in another trace asked for the step, the span links to it.
func (f *Factory) step(caseID, name string, opts ...obs.StartOption) (context.Context, *obs.Span) {
	ctx := f.callContext(caseID)
	if request := obs.Traceparent(f.traceCtx); request != "" && obs.CaseContext(caseID) == nil && !obs.SameTrace(f.traceCtx, ctx) {
		opts = append(opts, obs.WithLink(request, "request"))
	}
	return obs.StartStep(ctx, name, opts...)
}

// endStep records err on the span and ends it.
func endStep(span *obs.Span, err error) {
	span.FailErr(err)
	span.End()
}

// traced runs one step of a case in its own span.
func traced[T any](f *Factory, caseID, name string, run func(*obs.Span) (T, error)) (out T, err error) {
	_, span := f.step(caseID, name)
	defer func() { endStep(span, err) }()
	return run(span)
}

// tracedToolReview reviews changed MCP tools in its own span. The definitions
// are text from outside, so the span holds only counts.
func (f *Factory) tracedToolReview(ctx context.Context, d model.Domain, server string, seen mcpManifest, changes []toolChange) (err error) {
	ctx, span := obs.Start(obs.WithDomain(ctx, d.ID), "review.tools", obs.WithAttrs(
		"agent_factory.review.role", "judge", "agent_factory.review.subject", "mcp:"+server,
		"agent_factory.review.model_called", true, "agent_factory.review.tools", len(changes),
	))
	defer func() { endStep(span, err) }()
	return f.reviewToolChanges(ctx, d, server, seen, changes)
}

// admitCase starts the trace of a case. The case keeps the admit span as its
// parent, so later work joins the same trace on any machine.
func (f *Factory) admitCase(in AdmitOptions) (model.Case, error) {
	return f.admitCaseIn(f.baseContext(), in)
}

// admitLinked starts a case in a trace of its own, with a link to the work that
// caused it.
func (f *Factory) admitLinked(from context.Context, reason string, in AdmitOptions) (model.Case, error) {
	return f.admitCaseIn(obs.NewRoot(f.baseContext(), ""), in, obs.WithLink(obs.Traceparent(from), reason))
}

func (f *Factory) admitCaseIn(ctx context.Context, in AdmitOptions, opts ...obs.StartOption) (c model.Case, err error) {
	_, span := obs.Start(obs.WithDomain(ctx, in.DomainID), "case.admit", opts...)
	defer func() { endStep(span, err) }()
	in.Traceparent = span.Traceparent()
	if _, stale := in.Metadata["traceparent"]; stale {
		metadata := make(map[string]any, len(in.Metadata))
		for key, value := range in.Metadata {
			metadata[key] = value
		}
		metadata["traceparent"] = in.Traceparent
		in.Metadata = metadata
	}
	c, err = f.observeSvc().AdmitCase(in)
	span.Set("case_id", c.ID)
	return c, err
}

func (f *Factory) caseOfProposal(id string) string {
	prop, err := f.getProposal(id)
	if err != nil {
		return ""
	}
	return prop.CaseID
}

func (f *Factory) caseOfAction(id string) string {
	action, err := f.getAction(id)
	if err != nil {
		return ""
	}
	return action.CaseID
}

func (f *Factory) caseOfPreview(id string) string {
	return f.caseOfStored("preview", id)
}

func (f *Factory) caseOfAuthorization(id string) string {
	return f.caseOfStored("authorization", id)
}

// caseOfStored finds the case behind a record that names only its action.
func (f *Factory) caseOfStored(kind, id string) string {
	raw, err := f.Store.Get(kind, id)
	if err != nil || raw == nil {
		return ""
	}
	actionID, _ := raw["action_id"].(string)
	return f.caseOfAction(actionID)
}

func traceApproval(span *obs.Span, by string, standing bool, status string) {
	if standing {
		by = "standing_permission"
	}
	span.Set("agent_factory.approval.by", by)
	span.Set("agent_factory.approval.automatic", standing)
	if status != "" {
		span.Set("agent_factory.approval.status", status)
	}
}

func traceDecision(span *obs.Span, dec model.Decision, standingID string) {
	traceApproval(span, "human", standingID != "", "")
	span.Set("agent_factory.decision.verdict", dec.Verdict)
	obs.Score(span, "decision", "answer_accepted", dec.Verdict == "accept", dec.Verdict)
}

func traceDone(span *obs.Span, done model.DoneEvaluation) {
	span.Set("agent_factory.done.status", done.Status)
	span.Set("agent_factory.done.attempt", done.Attempt)
	obs.Score(span, "done_contract", "case_done", done.Passed, done.Status)
}

func traceChecks(span *obs.Span, results []model.CheckResult) {
	held := 0
	for _, result := range results {
		if result.Finding != model.CheckPassed {
			held++
		}
	}
	span.Set("agent_factory.checks.run", len(results))
	span.Set("agent_factory.checks.held", held)
}

// startSharing starts the span that publishes an investigation's patterns.
func (f *Factory) startSharing(run model.InvestigationRun) (context.Context, *obs.Span) {
	return obs.Start(f.domainContext(run.DomainID), "patterns.share", obs.WithKind(obs.KindProducer),
		obs.WithAttrs("agent_factory.patterns", len(run.ConfirmedPatterns), "agent_factory.investigation.id", run.ID))
}

// startDelivery starts the span that brings cross-domain messages to one domain.
// It links to the steps that published them.
func (f *Factory) startDelivery(ctx context.Context, domainID string, page streams.ConsumerReadResult) (context.Context, *obs.Span) {
	ctx, span := obs.Start(obs.WithDomain(ctx, domainID), "patterns.deliver", obs.WithKind(obs.KindConsumer), obs.WithAttrs("agent_factory.patterns", len(page.Messages)))
	for _, msg := range page.Messages {
		span.Link(msg.Trace, "published")
	}
	return ctx, span
}
