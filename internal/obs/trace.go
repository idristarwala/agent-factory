package obs

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"

	"github.com/idristarwala/agent-factory/internal/redact"
)

const (
	traceparentHeader = "traceparent"
	tracestateHeader  = "tracestate"
	baggageHeader     = "baggage"
	tracerName        = "github.com/idristarwala/agent-factory"
)

// Span kinds, so callers need no OpenTelemetry import.
const (
	KindInternal = trace.SpanKindInternal
	KindServer   = trace.SpanKindServer
	KindClient   = trace.SpanKindClient
	KindProducer = trace.SpanKindProducer
	KindConsumer = trace.SpanKindConsumer
)

// Span is one OpenTelemetry span. A nil Span is safe to use.
type Span struct {
	TraceID      string
	SpanID       string
	ParentSpanID string

	name  string
	otel  trace.Span
	once  sync.Once
	onEnd func()
}

type startConfig struct {
	kind  trace.SpanKind
	links []trace.Link
	attrs []any
}

// StartOption changes how a span starts.
type StartOption func(*startConfig)

// WithKind sets the span kind. Spans are internal by default.
func WithKind(kind trace.SpanKind) StartOption {
	return func(c *startConfig) { c.kind = kind }
}

// WithLink joins the span to other work that caused it, such as the request
// that queued a job. It accepts a W3C traceparent, and ignores an invalid one.
func WithLink(traceparent, reason string) StartOption {
	return func(c *startConfig) {
		sc := spanContextOf(traceparent, "")
		if !sc.IsValid() {
			return
		}
		c.links = append(c.links, trace.Link{SpanContext: sc, Attributes: []attribute.KeyValue{attribute.String("agent_factory.link.reason", reason)}})
	}
}

// WithAttrs sets attributes at the start, as alternating keys and values.
func WithAttrs(pairs ...any) StartOption {
	return func(c *startConfig) { c.attrs = append(c.attrs, pairs...) }
}

// Start begins a span as a child of any span already in ctx.
func Start(ctx context.Context, name string, opts ...StartOption) (context.Context, *Span) {
	if ctx == nil {
		ctx = context.Background()
	}
	cfg := startConfig{kind: trace.SpanKindInternal}
	for _, opt := range opts {
		opt(&cfg)
	}
	parent := trace.SpanContextFromContext(ctx)
	attrs := contextAttributes(ctx)
	for i := 0; i+1 < len(cfg.attrs); i += 2 {
		if kv, ok := attributeOf(fmt.Sprint(cfg.attrs[i]), cfg.attrs[i+1]); ok {
			attrs = append(attrs, kv)
		}
	}
	ctx, started := currentTracer().Start(ctx, name, trace.WithSpanKind(cfg.kind), trace.WithLinks(cfg.links...), trace.WithAttributes(attrs...))
	sc := started.SpanContext()
	span := &Span{TraceID: sc.TraceID().String(), SpanID: sc.SpanID().String(), name: name, otel: started}
	if parent.IsValid() {
		span.ParentSpanID = parent.SpanID().String()
	}
	return context.WithValue(ctx, spanKey, span), span
}

func contextAttributes(ctx context.Context) []attribute.KeyValue {
	var out []attribute.KeyValue
	for _, item := range []struct{ key, value string }{
		{attrRequestID, RequestID(ctx)}, {attrCaseID, CaseID(ctx)}, {attrWorkID, WorkID(ctx)},
		{attrTenant, Tenant(ctx)}, {attrDomain, Domain(ctx)},
	} {
		if item.value != "" {
			out = append(out, attribute.String(item.key, item.value))
		}
	}
	return out
}

func attributeOf(key string, value any) (attribute.KeyValue, bool) {
	if key == "" || value == nil {
		return attribute.KeyValue{}, false
	}
	switch v := value.(type) {
	case string:
		return attribute.String(key, v), true
	case bool:
		return attribute.Bool(key, v), true
	case int:
		return attribute.Int(key, v), true
	case int64:
		return attribute.Int64(key, v), true
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return attribute.KeyValue{}, false
		}
		return attribute.Float64(key, v), true
	case []string:
		return attribute.StringSlice(key, v), true
	case time.Duration:
		return attribute.Float64(key, v.Seconds()), true
	default:
		return attribute.String(key, fmt.Sprint(v)), true
	}
}

// Set records an attribute. Numbers and booleans keep their type.
func (s *Span) Set(key string, value any) {
	if s == nil || s.otel == nil {
		return
	}
	if kv, ok := attributeOf(key, value); ok {
		s.otel.SetAttributes(kv)
	}
}

// Name is the span's name.
func (s *Span) Name() string {
	if s == nil {
		return ""
	}
	return s.name
}

// SetName renames the span.
func (s *Span) SetName(name string) {
	if s != nil && s.otel != nil && name != "" {
		s.name = name
		s.otel.SetName(name)
	}
}

// Event records something that happened during the span, with alternating
// keys and values.
func (s *Span) Event(name string, pairs ...any) {
	if s == nil || s.otel == nil {
		return
	}
	var attrs []attribute.KeyValue
	for i := 0; i+1 < len(pairs); i += 2 {
		if kv, ok := attributeOf(fmt.Sprint(pairs[i]), pairs[i+1]); ok {
			attrs = append(attrs, kv)
		}
	}
	s.otel.AddEvent(name, trace.WithAttributes(attrs...))
}

// Link joins a running span to other work by its W3C traceparent.
func (s *Span) Link(traceparent, reason string) {
	if s == nil || s.otel == nil {
		return
	}
	if sc := spanContextOf(traceparent, ""); sc.IsValid() {
		s.otel.AddLink(trace.Link{SpanContext: sc, Attributes: []attribute.KeyValue{attribute.String("agent_factory.link.reason", reason)}})
	}
}

// Fail marks the span as an error. errorType is a short, fixed word such as
// "timeout", and message may hold detail. Both are redacted before export.
func (s *Span) Fail(errorType, message string) {
	if s == nil || s.otel == nil {
		return
	}
	if errorType == "" {
		errorType = "_OTHER"
	}
	s.otel.SetAttributes(attribute.String("error.type", errorType))
	s.otel.SetStatus(codes.Error, message)
}

// FailErr marks the span as an error when err is not nil.
func (s *Span) FailErr(err error) {
	if err == nil {
		return
	}
	kind := "_OTHER"
	var typed interface{ ErrorType() string }
	switch {
	case errors.As(err, &typed):
		kind = typed.ErrorType()
	case errors.Is(err, context.DeadlineExceeded):
		kind = "timeout"
	case errors.Is(err, context.Canceled):
		kind = "cancelled"
	}
	s.Fail(kind, err.Error())
}

// End finishes the span. Later calls do nothing.
func (s *Span) End() {
	if s == nil || s.otel == nil {
		return
	}
	s.once.Do(func() {
		if s.onEnd != nil {
			s.onEnd()
		}
		s.otel.End()
	})
}

// Trace returns the trace ID of the span, or "" for no span.
func (s *Span) Trace() string {
	if s == nil {
		return ""
	}
	return s.TraceID
}

// Traceparent is the span's W3C traceparent, with its real sampling flag.
func (s *Span) Traceparent() string {
	if s == nil || s.otel == nil {
		return ""
	}
	return traceparentOf(s.otel.SpanContext())
}

// SpanFrom returns the span in ctx, or nil.
func SpanFrom(ctx context.Context) *Span {
	if ctx == nil {
		return nil
	}
	span, _ := ctx.Value(spanKey).(*Span)
	return span
}

// Traceparent is the W3C traceparent of the span or extracted parent in ctx.
func Traceparent(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	return traceparentOf(trace.SpanContextFromContext(ctx))
}

func traceparentOf(sc trace.SpanContext) string {
	if !sc.IsValid() {
		return ""
	}
	return "00-" + sc.TraceID().String() + "-" + sc.SpanID().String() + "-" + (sc.TraceFlags() & trace.FlagsSampled).String()
}

func spanContextOf(traceparent, tracestate string) trace.SpanContext {
	carrier := propagation.MapCarrier{traceparentHeader: strings.TrimSpace(traceparent), tracestateHeader: tracestate}
	return trace.SpanContextFromContext(propagation.TraceContext{}.Extract(context.Background(), carrier))
}

// Extract reads the W3C traceparent and tracestate headers into ctx. Incoming
// baggage is ignored: a caller must not be able to choose the tenant that its
// spans are filed under.
func Extract(ctx context.Context, header http.Header) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if header == nil {
		return ctx
	}
	return withRemoteParent(ctx, spanContextOf(header.Get(traceparentHeader), header.Get(tracestateHeader)))
}

// ExtractTraceparent continues the trace of a stored traceparent.
func ExtractTraceparent(ctx context.Context, traceparent string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return withRemoteParent(ctx, spanContextOf(traceparent, ""))
}

func withRemoteParent(ctx context.Context, sc trace.SpanContext) context.Context {
	if !sc.IsValid() {
		return ctx
	}
	// The span of the surrounding work must not outrank the extracted parent.
	ctx = context.WithValue(ctx, spanKey, (*Span)(nil))
	return trace.ContextWithRemoteSpanContext(ctx, sc)
}

// Rejoin carries the trace, tenant, domain and case of from into ctx. Use it
// when work must outlive from, so that only its cancellation is left behind.
func Rejoin(ctx, from context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if from == nil {
		return ctx
	}
	if sc := trace.SpanContextFromContext(from); sc.IsValid() {
		ctx = trace.ContextWithSpan(ctx, trace.SpanFromContext(from))
		ctx = context.WithValue(ctx, spanKey, SpanFrom(from))
	}
	ctx = WithRequestID(ctx, RequestID(from))
	ctx = WithWork(ctx, WorkID(from), CaseID(from))
	if tenant := Tenant(from); tenant != "" {
		ctx = WithTenant(ctx, tenant)
	}
	ctx = WithDomain(ctx, Domain(from))
	if contentForbidden(from) {
		ctx = WithoutContent(ctx)
	}
	if branched(from) {
		ctx = Branch(ctx)
	}
	if id, ok := from.Value(traceSeedKey{}).(trace.TraceID); ok {
		ctx = context.WithValue(ctx, traceSeedKey{}, id)
	}
	return ctx
}

// Inject writes the current W3C traceparent and tracestate.
func Inject(ctx context.Context, header http.Header) {
	if header == nil || ctx == nil {
		return
	}
	propagation.TraceContext{}.Inject(ctx, propagation.HeaderCarrier(header))
}

// InjectRequest writes the trace context of a request's own context.
func InjectRequest(req *http.Request) {
	if req == nil {
		return
	}
	Inject(req.Context(), req.Header)
}

// InjectRequestBaggage also sends the tenant, domain and case as W3C baggage.
// Use it for MCP servers and targets that the operator configured, and never
// for model providers.
func InjectRequestBaggage(req *http.Request) {
	if req == nil {
		return
	}
	for key, value := range Carrier(req.Context()) {
		req.Header.Set(key, value)
	}
}

// Carrier returns the trace context of ctx as W3C fields, for messages that
// have no HTTP headers.
func Carrier(ctx context.Context) map[string]string {
	out := propagation.MapCarrier{}
	if ctx == nil {
		return out
	}
	propagation.TraceContext{}.Inject(ctx, out)
	if value := baggageOf(ctx); value != "" && len(out) > 0 {
		out[baggageHeader] = value
	}
	return out
}

// ParseTraceparent parses version 00 W3C traceparent.
func ParseTraceparent(raw string) (traceID, spanID string, ok bool) {
	sc := spanContextOf(raw, "")
	if !sc.IsValid() || !strings.HasPrefix(strings.TrimSpace(raw), "00-") {
		return "", "", false
	}
	return sc.TraceID().String(), sc.SpanID().String(), true
}

// FormatTraceparent builds a sampled traceparent.
func FormatTraceparent(traceID, spanID string) string {
	return "00-" + traceID + "-" + spanID + "-01"
}

type traceSeedKey struct{}

// WithTraceID makes a span started in ctx begin the given trace when it has no
// parent, so work on one case shares a trace even when nobody sent a parent.
func WithTraceID(ctx context.Context, traceID string) context.Context {
	id, err := trace.TraceIDFromHex(traceID)
	if err != nil {
		return ctx
	}
	return context.WithValue(ctx, traceSeedKey{}, id)
}

// ValidTraceID reports whether id is a W3C trace ID.
func ValidTraceID(id string) bool {
	parsed, err := trace.TraceIDFromHex(id)
	return err == nil && parsed.IsValid()
}

// CaseTraceID is the trace ID of a case: the one in its stored traceparent, or
// one derived from the tenant and case ID.
func CaseTraceID(tenant, caseID, traceparent string) string {
	if id, _, ok := ParseTraceparent(traceparent); ok {
		return id
	}
	if caseID == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("agent-factory/case\x00" + tenant + "\x00" + caseID))
	return hex.EncodeToString(sum[:16])
}

type idGenerator struct{}

func (idGenerator) NewIDs(ctx context.Context) (trace.TraceID, trace.SpanID) {
	id, ok := ctx.Value(traceSeedKey{}).(trace.TraceID)
	if !ok || !id.IsValid() {
		_, _ = rand.Read(id[:])
	}
	return id, idGenerator{}.NewSpanID(ctx, id)
}

func (idGenerator) NewSpanID(context.Context, trace.TraceID) trace.SpanID {
	var id trace.SpanID
	_, _ = rand.Read(id[:])
	return id
}

var _ sdktrace.IDGenerator = idGenerator{}

func baggageOf(ctx context.Context) string {
	var parts []string
	for _, item := range []struct{ key, value string }{
		{attrTenant, Tenant(ctx)}, {attrDomain, Domain(ctx)}, {attrCaseID, CaseID(ctx)},
	} {
		// A value that looks like a secret or personal data is left out.
		if item.value == "" || len(item.value) > 256 || redact.Text(item.value) != item.value || scrubPersonal(item.value) != item.value {
			continue
		}
		parts = append(parts, item.key+"="+escapeBaggage(item.value))
	}
	return strings.Join(parts, ",")
}

func escapeBaggage(value string) string {
	var b strings.Builder
	for i := 0; i < len(value); i++ {
		c := value[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("-_.~:/", c) >= 0 {
			b.WriteByte(c)
			continue
		}
		fmt.Fprintf(&b, "%%%02X", c)
	}
	return b.String()
}
