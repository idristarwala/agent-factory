// Package obstest records exported spans in tests.
package obstest

import (
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/idristarwala/agent-factory/internal/obs"
)

// Recorder holds the spans that reached the exporter, after redaction.
type Recorder struct{ exporter *tracetest.InMemoryExporter }

// Record sends every span to memory until the test ends. Tests that use it must
// not run in parallel, because tracing is set up once per process.
func Record(t testing.TB) *Recorder {
	t.Helper()
	r := &Recorder{exporter: tracetest.NewInMemoryExporter()}
	t.Cleanup(obs.UseExporter(r.exporter))
	return r
}

// Spans returns the finished spans.
func (r *Recorder) Spans() tracetest.SpanStubs {
	obs.Flush()
	return r.exporter.GetSpans()
}

// Named returns the finished spans with a name.
func (r *Recorder) Named(name string) tracetest.SpanStubs {
	var out tracetest.SpanStubs
	for _, span := range r.Spans() {
		if span.Name == name {
			out = append(out, span)
		}
	}
	return out
}

// Attr returns an attribute's value, or nil.
func Attr(span tracetest.SpanStub, key string) any { return Value(span.Attributes, key) }

// Value returns one attribute's value, or nil.
func Value(attrs []attribute.KeyValue, key string) any {
	for _, kv := range attrs {
		if string(kv.Key) == key {
			return kv.Value.AsInterface()
		}
	}
	return nil
}
