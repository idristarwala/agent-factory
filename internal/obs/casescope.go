package obs

import (
	"context"
	"sync"

	"go.opentelemetry.io/otel/trace"
)

// caseScope is the work in progress on one case. Most of the code that handles
// a case receives a case ID and no context, so the running step is kept here
// and becomes the parent of the steps it starts.
type caseScope struct {
	base  context.Context
	steps []*caseStep
}

type caseStep struct{ ctx context.Context }

var (
	scopeMu sync.Mutex
	scopes  = map[string]*caseScope{}
)

// BindCase stores the worker or request context of a case.
func BindCase(caseID string, ctx context.Context) {
	if caseID == "" || ctx == nil {
		return
	}
	scopeMu.Lock()
	defer scopeMu.Unlock()
	scopeOf(caseID).base = ctx
}

// UnbindCase drops the stored context of a case.
func UnbindCase(caseID string) {
	scopeMu.Lock()
	defer scopeMu.Unlock()
	if scope := scopes[caseID]; scope != nil {
		scope.base = nil
		dropIdle(caseID, scope)
	}
}

// CaseContext returns the bound context of a case, with the running step as the
// current span. It is nil when nothing is bound and no step is running.
func CaseContext(caseID string) context.Context {
	scopeMu.Lock()
	defer scopeMu.Unlock()
	scope := scopes[caseID]
	if scope == nil {
		return nil
	}
	if len(scope.steps) == 0 {
		return scope.base
	}
	return Rejoin(scope.base, scope.steps[len(scope.steps)-1].ctx)
}

// StartStep starts a span for one step of the case in ctx. Until the span ends,
// CaseContext returns it as the parent for that case.
func StartStep(ctx context.Context, name string, opts ...StartOption) (context.Context, *Span) {
	ctx, span := Start(ctx, name, opts...)
	caseID := CaseID(ctx)
	if caseID == "" || branched(ctx) {
		return ctx, span
	}
	step := &caseStep{ctx: ctx}
	scopeMu.Lock()
	scope := scopeOf(caseID)
	scope.steps = append(scope.steps, step)
	scopeMu.Unlock()
	span.onEnd = func() {
		scopeMu.Lock()
		defer scopeMu.Unlock()
		for i, running := range scope.steps {
			if running == step {
				scope.steps = append(scope.steps[:i:i], scope.steps[i+1:]...)
				break
			}
		}
		dropIdle(caseID, scope)
	}
	return ctx, span
}

func scopeOf(caseID string) *caseScope {
	scope := scopes[caseID]
	if scope == nil {
		scope = &caseScope{}
		scopes[caseID] = scope
	}
	return scope
}

func dropIdle(caseID string, scope *caseScope) {
	if scope.base == nil && len(scope.steps) == 0 && scopes[caseID] == scope {
		delete(scopes, caseID)
	}
}

type branchKey struct{}

// Branch marks ctx as one of several branches that run at the same time, such
// as parallel specialists. Steps under it are found only through ctx, so one
// branch never becomes the parent of another branch's work.
func Branch(ctx context.Context) context.Context {
	return context.WithValue(ctx, branchKey{}, true)
}

func branched(ctx context.Context) bool {
	on, _ := ctx.Value(branchKey{}).(bool)
	return on
}

// Detach keeps the trace, tenant, domain and case of ctx and leaves its
// cancellation, deadline and other values behind.
func Detach(ctx context.Context) context.Context { return Rejoin(context.Background(), ctx) }

// NewRoot makes the next span in ctx the first one of the given trace.
func NewRoot(ctx context.Context, traceID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx = context.WithValue(ctx, spanKey, (*Span)(nil))
	return WithTraceID(trace.ContextWithSpanContext(ctx, trace.SpanContext{}), traceID)
}

// SameTrace reports whether two contexts belong to one trace.
func SameTrace(a, b context.Context) bool {
	if a == nil || b == nil {
		return false
	}
	left := trace.SpanContextFromContext(a)
	return left.IsValid() && left.TraceID() == trace.SpanContextFromContext(b).TraceID()
}
