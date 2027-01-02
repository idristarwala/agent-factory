package api

import (
	"context"
	"encoding/json"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
)

// maxConsumeLinks bounds the links of one read, because a catch-up read can
// return a thousand events.
const maxConsumeLinks = 32

// traceConsume records that a reader received events. The span belongs to the
// read request and links to the steps that published the events.
func traceConsume(ctx context.Context, streamID string, messages []model.StreamMessage) {
	if len(messages) == 0 {
		return
	}
	opts := []obs.StartOption{obs.WithKind(obs.KindConsumer), obs.WithAttrs(
		"messaging.system", "agent_factory_streams",
		"messaging.operation.type", "receive",
		"messaging.destination.name", streamID,
		"messaging.batch.message_count", len(messages),
	)}
	seen := map[string]bool{}
	for i := len(messages) - 1; i >= 0 && len(seen) < maxConsumeLinks; i-- {
		var event struct {
			Trace map[string]string `json:"trace"`
		}
		if json.Unmarshal([]byte(messages[i].Body), &event) != nil {
			continue
		}
		parent := event.Trace["traceparent"]
		if parent == "" || seen[parent] {
			continue
		}
		seen[parent] = true
		opts = append(opts, obs.WithLink(parent, "published"))
	}
	_, span := obs.Start(ctx, "streams.consume", opts...)
	span.End()
}
