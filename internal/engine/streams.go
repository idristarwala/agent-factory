package engine

import (
	"context"
	"encoding/json"
	"os"
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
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

func (f *Factory) EnsureStream(id string) {
	f.initStreams()
	_, _ = f.Streams.Ensure(context.Background(), id, streams.DefaultContentType)
}

func (f *Factory) ensureCoreStreams() {
	f.initStreams()
	_, _ = f.Streams.Ensure(context.Background(), streamEvents, streams.DefaultContentType)
}

func (f *Factory) appendStreamJSON(streamID string, payload map[string]any) {
	f.initStreams()
	if _, err := f.Streams.Ensure(context.Background(), streamID, streams.DefaultContentType); err != nil {
		return
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	_, _ = f.Streams.Append(context.Background(), streamID, raw, model.StreamAppend{At: f.Clock.NowISO()})
}

func (f *Factory) closeCaseStream(caseID string) {
	f.initStreams()
	id := StreamCaseID(caseID)
	_, _ = f.Streams.Ensure(context.Background(), id, streams.DefaultContentType)
	_ = f.Streams.CloseStream(context.Background(), id)
}

func (f *Factory) publishEventStreams(kind string, body map[string]any) {
	payload := map[string]any{"kind": kind, "at": f.Clock.NowISO()}
	for k, v := range body {
		payload[k] = v
	}
	f.appendStreamJSON(streamEvents, payload)
	if domainID, _ := body["domain_id"].(string); domainID != "" {
		f.appendStreamJSON(StreamDomainEventsID(domainID), payload)
	}
	if caseID, _ := body["case_id"].(string); caseID != "" {
		f.appendStreamJSON(StreamCaseID(caseID), payload)
		if kind == "case_condition" {
			cond := strings.TrimSpace(streamCondString(body["condition"]))
			if cond == string(model.CaseCompleted) || cond == string(model.CaseFailed) || cond == string(model.CaseCancelled) || cond == string(model.CaseIncomplete) {
				f.closeCaseStream(caseID)
			}
		}
	}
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
