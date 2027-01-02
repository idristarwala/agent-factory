package engine

import (
	"context"
	"encoding/json"
	"os"
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/streams"
)

const (
	streamEvents       = "events"
	streamDomainPrefix = "domains/"
	streamCasePrefix   = "cases/"
)

func (f *Factory) initStreams() {
	if f.Streams != nil {
		return
	}
	if remote := streams.FromEnv(); remote != nil {
		f.Streams = remote.For(f.currentTenant())
		return
	}
	f.Streams = streams.NewLocal(f.Store)
}

func StreamEventsID() string { return streamEvents }

func StreamDomainEventsID(domainID string) string {
	return streamDomainPrefix + domainID + "/events"
}

func StreamCaseID(caseID string) string {
	return streamCasePrefix + caseID
}

func StreamCrossDomainID(topic string) string {
	return streams.CrossDomainStreamID(topic)
}

func (f *Factory) StreamsBackend() streams.Backend {
	f.initStreams()
	return f.Streams
}

// StreamBus returns the tenant-scoped Durable Streams agent message bus for
// this factory.
func (f *Factory) StreamBus() *streams.Bus {
	f.initStreams()
	if local, ok := f.Streams.(*streams.Local); ok {
		return streams.NewBus(local)
	}
	return streams.NewBus(streams.NewLocal(f.Store))
}

// PublishCrossDomain publishes a structured agent message to a tenant-scoped
// cross-domain stream (refusing sealed labels or holdout keys).
func (f *Factory) PublishCrossDomain(ctx context.Context, topic string, msg streams.AgentMessage) (model.StreamAppendResult, error) {
	if msg.CreatedAt == "" {
		msg.CreatedAt = f.Clock.NowISO()
	}
	return f.StreamBus().Publish(ctx, StreamCrossDomainID(topic), msg)
}

// ReadAgentStream reads unread messages for consumerID from streamID using
// durable consumer offsets, checkpoints, context budgets, and as-of bounds.
func (f *Factory) ReadAgentStream(ctx context.Context, streamID, consumerID string, opts streams.ReadOptions) (streams.ConsumerReadResult, error) {
	return f.StreamBus().ReadForConsumer(ctx, streamID, consumerID, opts)
}

// CommitAgentStreamOffset durably commits the consumer's offset after the agent
// has acted on the messages.
func (f *Factory) CommitAgentStreamOffset(streamID, consumerID string, seq int64) (model.StreamConsumerOffset, error) {
	return f.StreamBus().Commit(streamID, consumerID, seq, f.Clock.NowISO())
}

// CompactStreamCheckpoint appends a deterministic structured checkpoint to streamID.
func (f *Factory) CompactStreamCheckpoint(ctx context.Context, streamID, modelSummary string) (model.StreamAppendResult, *streams.StreamCheckpoint, error) {
	return f.StreamBus().CompactCheckpoint(ctx, streamID, modelSummary)
}

func (f *Factory) EnsureStream(id string) {
	f.initStreams()
	_, _ = f.Streams.Ensure(f.baseContext(), id, streams.DefaultContentType)
}

func (f *Factory) ensureCoreStreams() {
	f.initStreams()
	_, _ = f.Streams.Ensure(f.baseContext(), streamEvents, streams.DefaultContentType)
}

func (f *Factory) appendStreamJSON(streamID string, payload map[string]any) {
	f.appendStream(f.baseContext(), streamID, payload)
}

func (f *Factory) appendStream(ctx context.Context, streamID string, payload map[string]any) {
	f.initStreams()
	if _, err := f.Streams.Ensure(ctx, streamID, streams.DefaultContentType); err != nil {
		return
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	_, _ = f.Streams.Append(ctx, streamID, raw, model.StreamAppend{At: f.Clock.NowISO()})
}

func (f *Factory) closeCaseStream(caseID string) {
	f.initStreams()
	id := StreamCaseID(caseID)
	_, _ = f.Streams.Ensure(f.baseContext(), id, streams.DefaultContentType)
	_ = f.Streams.CloseStream(f.baseContext(), id)
}

func (f *Factory) publishEventStreams(kind string, body map[string]any) {
	payload := map[string]any{"kind": kind, "at": f.Clock.NowISO()}
	for k, v := range body {
		payload[k] = v
	}
	caseID, _ := body["case_id"].(string)
	ctx, span := f.startPublish(kind, caseID)
	defer span.End()
	if trace := obs.Carrier(ctx); len(trace) > 0 {
		payload["trace"] = trace
	}
	f.appendStream(ctx, streamEvents, payload)
	if domainID, _ := body["domain_id"].(string); domainID != "" {
		f.appendStream(ctx, StreamDomainEventsID(domainID), payload)
	}
	if caseID != "" {
		f.appendStream(ctx, StreamCaseID(caseID), payload)
		if kind == "case_condition" {
			cond := strings.TrimSpace(streamCondString(body["condition"]))
			if cond == string(model.CaseCompleted) || cond == string(model.CaseFailed) || cond == string(model.CaseCancelled) || cond == string(model.CaseIncomplete) {
				f.closeCaseStream(caseID)
			}
		}
	}
}

// startPublish starts the producer span of one event. Readers of the stream link
// to it. Events outside any trace get no span, so they never start one.
func (f *Factory) startPublish(kind, caseID string) (context.Context, *obs.Span) {
	ctx := obs.CaseContext(caseID)
	if ctx == nil {
		ctx = f.baseContext()
	}
	ctx = obs.Detach(ctx)
	if obs.Traceparent(ctx) == "" {
		return ctx, nil
	}
	return obs.Start(ctx, "streams.publish", obs.WithKind(obs.KindProducer), obs.WithAttrs(
		"messaging.system", "agent_factory_streams", "messaging.operation.type", "send", "agent_factory.event.kind", kind))
}

func streamCondString(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	if c, ok := v.(model.CaseCondition); ok {
		return string(c)
	}
	return strings.TrimSpace(strings.Trim(jsonString(v), `"`))
}

func jsonString(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

func streamsDisabled() bool {
	return os.Getenv("AGENT_FACTORY_STREAMS") == "0"
}
