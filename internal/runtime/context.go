package runtime

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/store"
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
)

// BindWorkContext stores the worker/request context for a case.
func BindWorkContext(caseID string, ctx context.Context) {
	if ctx != nil {
		ctx = context.WithValue(ctx, attemptPostsKey{}, &attemptPosts{last: map[string]string{}})
	}
	obs.BindCase(caseID, ctx)
}

type attemptPostsKey struct{}

// attemptPosts holds each author's last post in one attempt at a work item.
type attemptPosts struct {
	mu   sync.Mutex
	last map[string]string
}

// replayID gives a post made during queued work an id that the next attempt at the
// same work gives it too. Each id builds on the author's post before it, so an
// attempt that takes another turn posts anew from there. It is empty outside
// queued work, which nothing repeats.
func (r *Runner) replayID(caseID string, in newPost) string {
	ctx := r.host.CallContext(caseID)
	posts, ok := ctx.Value(attemptPostsKey{}).(*attemptPosts)
	work := obs.WorkID(ctx)
	if !ok || work == "" {
		return ""
	}
	posts.mu.Lock()
	defer posts.mu.Unlock()
	id := postID(caseID, work, in.authorID, posts.last[in.authorID], in.kind, in.body, strings.Join(in.mentions, ","), strings.Join(in.refs, ","))
	posts.last[in.authorID] = id
	return id
}

// UnbindWorkContext drops what was stored for a case when its work finishes,
// fails or pauses: the context, and a claim that never led to a proposal.
func UnbindWorkContext(caseID string) {
	obs.UnbindCase(caseID)
	claimMu.Lock()
	delete(claims, caseID)
	claimMu.Unlock()
}

// CallContext returns the bound worker context with the running step as its
// span, or a background context tagged with the case.
func CallContext(caseID string) context.Context {
	return obs.WithCaseID(obs.CaseContext(caseID), caseID)
}

// CaseTraceContext rebuilds a context from a stored case, so work that starts
// without a parent still joins the case's one trace. parent is the job context
// so lease loss and shutdown cancel in-flight work.
func (r *Runner) CaseTraceContext(parent context.Context, caseID string) (context.Context, error) {
	ctx := obs.WithCaseID(store.WithTenant(parent, r.host.Store().CurrentTenant()), caseID)
	c, err := r.host.GetCase(caseID)
	if err != nil {
		return ctx, err
	}
	ctx = obs.WithDomain(ctx, c.DomainID)
	traceparent := storedTraceparent(c)
	if rid, _ := c.Metadata["request_id"].(string); rid != "" {
		ctx = obs.WithRequestID(ctx, rid)
	}
	if _, _, ok := obs.ParseTraceparent(traceparent); ok {
		return obs.ExtractTraceparent(ctx, traceparent), nil
	}
	return obs.NewRoot(ctx, obs.CaseTraceID(r.host.Store().CurrentTenant(), caseID, "")), nil
}

// storedTraceparent is the trace context that a case was admitted with. Older
// cases keep it in their metadata.
func storedTraceparent(c model.Case) string {
	if c.Traceparent != "" {
		return c.Traceparent
	}
	traceparent, _ := c.Metadata["traceparent"].(string)
	return traceparent
}

// CaseTraceID is the trace ID that the spans of a case carry.
func (r *Runner) CaseTraceID(c model.Case) string {
	return obs.CaseTraceID(r.host.Store().CurrentTenant(), c.ID, storedTraceparent(c))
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
