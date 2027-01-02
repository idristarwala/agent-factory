package engine

import (
	"context"
	"encoding/json"
	"log/slog"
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

func (f *Factory) StreamsBackend() streams.Backend {
	f.initStreams()
	return f.Streams
}

// StreamBus carries messages between this tenant's agents. It uses the factory's
// own database also when a remote stream server is set. That server gets a copy.
func (f *Factory) StreamBus() *streams.Bus {
	if f == nil || f.Store == nil {
		return nil
	}
	f.initStreams()
	if local, ok := f.Streams.(*streams.Local); ok {
		return streams.NewBus(local)
	}
	return &streams.Bus{Local: streams.NewLocal(f.Store), Mirror: f.Streams}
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
	if _, local := f.Streams.(*streams.Local); !local {
		_, _, _ = f.Store.EnsureStream(id, streams.DefaultContentType, "")
		_ = f.Store.CloseStream(id, f.Clock.NowISO())
	}
	// Nobody reads a closed case on, so its agents stop holding messages back.
	if err := f.Store.DeactivateStreamConsumers(id); err != nil {
		slog.Warn("case stream consumers not closed", "case_id", caseID, "err", err)
	}
}

// keepDecision copies a decision to the local streams when events go to a remote
// server, because the agents read the local ones.
func (f *Factory) keepDecision(ctx context.Context, payload map[string]any, ids ...string) {
	if _, local := f.Streams.(*streams.Local); local {
		return
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	bus := f.StreamBus()
	for _, id := range ids {
		if _, err := bus.Local.Append(ctx, id, raw, model.StreamAppend{At: f.Clock.NowISO()}); err != nil {
			slog.Warn("decision not added to the agents' stream", "stream", id, "err", err)
		}
	}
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
	if kind == "decide" && caseID != "" {
		domainID, _ := body["domain_id"].(string)
		f.keepDecision(ctx, payload, StreamCaseID(caseID), StreamDomainEventsID(domainID))
	}
	// The board post itself is on the case stream already.
	if caseID != "" && kind != "case_board" {
		if kind == "reopen" {
			// The case goes on, so its stream does too. A remote server cannot reopen one.
			if err := f.Store.ReopenStream(StreamCaseID(caseID)); err != nil {
				slog.Warn("case stream not reopened", "case_id", caseID, "err", err)
			}
		}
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
