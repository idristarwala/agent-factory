package runtime

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/idristarwala/agent-factory/internal/obs"
)

type claimNote struct {
	WorkID string
	At     time.Time
}

// A claim is normally dropped when its work ends. These bounds also drop claims
// whose worker never got that far.
const (
	claimSweepSize = 1024
	claimMaxAge    = time.Hour
)

var (
	claimMu sync.Mutex
	claims  = map[string]claimNote{}
	workMu  sync.Mutex
	workCtx = map[string]context.Context{}
)

// BindWorkContext stores the worker/request context for a case.
func BindWorkContext(caseID string, ctx context.Context) {
	if caseID == "" || ctx == nil {
		return
	}
	workMu.Lock()
	workCtx[caseID] = ctx
	workMu.Unlock()
}

// UnbindWorkContext drops what was stored for a case when its work finishes,
// fails or pauses: the context, and a claim that never led to a proposal.
func UnbindWorkContext(caseID string) {
	workMu.Lock()
	delete(workCtx, caseID)
	workMu.Unlock()
	claimMu.Lock()
	delete(claims, caseID)
	claimMu.Unlock()
}

// CallContext returns the bound worker context, or a background context tagged with the case.
func CallContext(caseID string) context.Context {
	workMu.Lock()
	ctx := workCtx[caseID]
	workMu.Unlock()
	if ctx == nil {
		ctx = context.Background()
	}
	if caseID != "" {
		ctx = obs.WithCaseID(ctx, caseID)
	}
	return ctx
}

// CaseTraceContext rebuilds a worker context from stored case metadata.
// parent is the job context so lease loss and shutdown cancel in-flight work.
func (r *Runner) CaseTraceContext(parent context.Context, caseID string) (context.Context, error) {
	if parent == nil {
		parent = context.Background()
	}
	ctx := obs.WithCaseID(parent, caseID)
	c, err := r.host.GetCase(caseID)
	if err != nil {
		return ctx, err
	}
	if c.Metadata != nil {
		if tp, ok := c.Metadata["traceparent"].(string); ok && tp != "" {
			header := http.Header{}
			header.Set("traceparent", tp)
			ctx = obs.Extract(ctx, header)
		}
		if rid, ok := c.Metadata["request_id"].(string); ok && rid != "" {
			ctx = obs.WithRequestID(ctx, rid)
		}
	}
	return ctx, nil
}

// StampTrace copies the current W3C traceparent onto case metadata.
func StampTrace(ctx context.Context, metadata map[string]any) map[string]any {
	if metadata == nil {
		metadata = map[string]any{}
	}
	span := obs.SpanFrom(ctx)
	if span != nil && span.TraceID != "" {
		metadata["traceparent"] = obs.FormatTraceparent(span.TraceID, span.SpanID)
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
	now := time.Now()
	if len(claims) >= claimSweepSize {
		for id, note := range claims {
			if now.Sub(note.At) > claimMaxAge {
				delete(claims, id)
			}
		}
	}
	claims[caseID] = claimNote{WorkID: workID, At: now}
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
