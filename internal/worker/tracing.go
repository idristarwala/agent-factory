package worker

import (
	"context"
	"log/slog"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
)

// startWork starts the span of one attempt at a case. It belongs to the case's
// trace and links to the step that queued the work and to the attempt before it.
func startWork(ctx context.Context, f *engine.Factory, item *model.WorkItem) (context.Context, *obs.Span) {
	opts := []obs.StartOption{
		obs.WithKind(obs.KindConsumer),
		obs.WithAttrs("agent_factory.work.attempt", item.Attempts, "agent_factory.work.taken_over", item.TakenOver, "agent_factory.worker.id", item.WorkerID),
		obs.WithLink(item.Trace, "enqueued"),
	}
	reason := "retry"
	if item.TakenOver {
		reason = "takeover"
	}
	opts = append(opts, obs.WithLink(item.AttemptTrace, reason))
	ctx, span := obs.Start(ctx, "work.advance", opts...)
	if err := f.Store.NoteWorkAttempt(item.ID, item.FencingToken, span.Traceparent()); err != nil {
		slog.Warn("note work attempt failed", "work_id", item.ID, "err", err)
	}
	return ctx, span
}
