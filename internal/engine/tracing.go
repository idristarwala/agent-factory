package engine

import (
	"context"

	"github.com/idristarwala/agent-factory/internal/obs"
)

// baseContext is the context of work that belongs to no case: the trace of the
// request or job that holds this factory, and its tenant.
func (f *Factory) baseContext() context.Context {
	ctx := obs.Detach(f.traceCtx)
	if f.Store == nil {
		return ctx
	}
	return obs.WithTenant(ctx, f.Store.CurrentTenant())
}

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
	if ctx := obs.CaseContext(caseID); ctx != nil {
		return obs.WithCaseID(ctx, caseID)
	}
	base := f.baseContext()
	if caseID == "" {
		return base
	}
	ctx, err := f.CaseTraceContext(caseID)
	if err != nil {
		return obs.WithCaseID(base, caseID)
	}
	if obs.SameTrace(base, ctx) {
		return obs.WithDomain(obs.WithCaseID(base, caseID), obs.Domain(ctx))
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
