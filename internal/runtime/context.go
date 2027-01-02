package runtime

import (
	"context"
	"sync"
	"time"

	"github.com/idristarwala/agent-factory/internal/obs"
)

type claimNote struct {
	WorkID string
	At     time.Time
}

var (
	claimMu sync.Mutex
	claims  = map[string]claimNote{}
)

// BindWorkContext stores the worker/request context for a case.
func BindWorkContext(caseID string, ctx context.Context) { obs.BindCase(caseID, ctx) }

// UnbindWorkContext drops a stored case context.
func UnbindWorkContext(caseID string) { obs.UnbindCase(caseID) }

// CallContext returns the bound worker context with the running step as its
// span, or a background context tagged with the case.
func CallContext(caseID string) context.Context {
	return obs.WithCaseID(obs.CaseContext(caseID), caseID)
}

// CaseTraceContext rebuilds a context from a stored case, so work that starts
// without a parent still joins the case's one trace.
func (r *Runner) CaseTraceContext(caseID string) (context.Context, error) {
	ctx := obs.WithCaseID(obs.WithTenant(context.Background(), r.host.Store().CurrentTenant()), caseID)
	c, err := r.host.GetCase(caseID)
	if err != nil {
		return ctx, err
	}
	ctx = obs.WithDomain(ctx, c.DomainID)
	traceparent := c.Traceparent
	if traceparent == "" {
		traceparent, _ = c.Metadata["traceparent"].(string)
	}
	if rid, _ := c.Metadata["request_id"].(string); rid != "" {
		ctx = obs.WithRequestID(ctx, rid)
	}
	if _, _, ok := obs.ParseTraceparent(traceparent); ok {
		return obs.ExtractTraceparent(ctx, traceparent), nil
	}
	return obs.NewRoot(ctx, obs.CaseTraceID(r.host.Store().CurrentTenant(), caseID, "")), nil
}

// StampTrace copies the current W3C traceparent onto case metadata.
func StampTrace(ctx context.Context, metadata map[string]any) map[string]any {
	if metadata == nil {
		metadata = map[string]any{}
	}
	span := obs.SpanFrom(ctx)
	if span != nil && span.TraceID != "" {
		metadata["traceparent"] = span.Traceparent()
		if id := obs.RequestID(ctx); id != "" {
			metadata["request_id"] = id
		}
	}
	return metadata
}

// NoteClaim records a work-queue claim for claim-to-proposal latency.
func NoteClaim(caseID, workID string) {
	if caseID == "" {
		return
	}
	claimMu.Lock()
	claims[caseID] = claimNote{WorkID: workID, At: time.Now()}
	claimMu.Unlock()
}

// ObserveProposal records claim-to-proposal latency for a case.
func ObserveProposal(caseID string) {
	claimMu.Lock()
	note, ok := claims[caseID]
	if ok {
		delete(claims, caseID)
	}
	claimMu.Unlock()
	if ok && !note.At.IsZero() {
		obs.ObserveClaimToProposal(time.Since(note.At))
	}
}
