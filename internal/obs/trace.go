package obs

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

const traceparentHeader = "traceparent"

// Span is one in-process OpenTelemetry span.
type Span struct {
	TraceID      string
	SpanID       string
	ParentSpanID string
	Name         string
	Kind         int
	Start        time.Time
	EndedAt      time.Time
	Attrs        map[string]string
	ended        bool
	mu           sync.Mutex
}

type tracerConfig struct {
	disabled bool
	endpoint string
	service  string
	headers  map[string]string
	maxQueue int
	client   *http.Client
}

const defaultOTLPQueueSize = 2048

var (
	traceMu     sync.Mutex
	traceCfg    tracerConfig
	exportQueue []*Span
	exportOnce  sync.Once
	droppedSpan int
)

func init() {
	ConfigureFromEnv()
}

// ConfigureFromEnv reads OTEL_* settings. Tracing stays no-op unless an OTLP
// endpoint is set and OTEL_SDK_DISABLED is not true. Spans and W3C headers
// still propagate in no-op mode.
func ConfigureFromEnv() {
	traceMu.Lock()
	defer traceMu.Unlock()
	traceCfg.disabled = strings.EqualFold(strings.TrimSpace(os.Getenv("OTEL_SDK_DISABLED")), "true")
	endpoint := strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT"))
	if endpoint == "" {
		endpoint = strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT"))
	}
	if endpoint != "" && !strings.Contains(endpoint, "/v1/traces") {
		endpoint = strings.TrimRight(endpoint, "/") + "/v1/traces"
	}
	traceCfg.endpoint = endpoint
	traceCfg.service = strings.TrimSpace(os.Getenv("OTEL_SERVICE_NAME"))
	if traceCfg.service == "" {
		traceCfg.service = "agent-factory"
	}
	if traceCfg.client == nil {
		traceCfg.client = &http.Client{Timeout: 5 * time.Second}
	}
	traceCfg.headers = parseOTLPHeaders(os.Getenv("OTEL_EXPORTER_OTLP_TRACES_HEADERS"))
	if len(traceCfg.headers) == 0 {
		traceCfg.headers = parseOTLPHeaders(os.Getenv("OTEL_EXPORTER_OTLP_HEADERS"))
	}
	traceCfg.maxQueue = defaultOTLPQueueSize
	if raw := strings.TrimSpace(os.Getenv("OTEL_BSP_MAX_QUEUE_SIZE")); raw != "" {
		if n, err := parsePositiveInt(raw); err == nil {
			traceCfg.maxQueue = n
		}
	}
}

func parsePositiveInt(raw string) (int, error) {
	n := 0
	for _, r := range raw {
		if r < '0' || r > '9' {
			return 0, fmt.Errorf("invalid integer")
		}
		n = n*10 + int(r-'0')
	}
	if n <= 0 {
		return 0, fmt.Errorf("invalid integer")
	}
	return n, nil
}

func parseOTLPHeaders(raw string) map[string]string {
	out := map[string]string{}
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		key, value, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		if key != "" {
			out[key] = value
		}
	}
	return out
}

// DroppedSpans reports how many spans were discarded because the ring buffer was full.
func DroppedSpans() int {
	traceMu.Lock()
	defer traceMu.Unlock()
	return droppedSpan
}

func exporterEnabled() bool {
	traceMu.Lock()
	defer traceMu.Unlock()
	return !traceCfg.disabled && traceCfg.endpoint != ""
}

// Start begins a span as a child of any span already in ctx.
func Start(ctx context.Context, name string) (context.Context, *Span) {
	if ctx == nil {
		ctx = context.Background()
	}
	parent := SpanFrom(ctx)
	span := &Span{
		TraceID: newTraceID(),
		SpanID:  newSpanID(),
		Name:    name,
		Kind:    1,
		Start:   time.Now().UTC(),
		Attrs:   map[string]string{},
	}
	if parent != nil && parent.TraceID != "" {
		span.TraceID = parent.TraceID
		span.ParentSpanID = parent.SpanID
	} else if extracted := extractedTrace(ctx); extracted.TraceID != "" {
		span.TraceID = extracted.TraceID
		span.ParentSpanID = extracted.SpanID
	}
	if id := RequestID(ctx); id != "" {
		span.Attrs["request_id"] = id
	}
	if id := CaseID(ctx); id != "" {
		span.Attrs["case_id"] = id
	}
	if id := WorkID(ctx); id != "" {
		span.Attrs["work_id"] = id
	}
	return context.WithValue(ctx, spanKey, span), span
}

func (s *Span) Set(key, value string) {
	if s == nil || key == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Attrs == nil {
		s.Attrs = map[string]string{}
	}
	s.Attrs[key] = value
}

func (s *Span) End() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.ended {
		s.mu.Unlock()
		return
	}
	s.ended = true
	s.EndedAt = time.Now().UTC()
	s.mu.Unlock()
	if exporterEnabled() {
		enqueue(s)
	}
}

func SpanFrom(ctx context.Context) *Span {
	if ctx == nil {
		return nil
	}
	span, _ := ctx.Value(spanKey).(*Span)
	return span
}

type extracted struct {
	TraceID string
	SpanID  string
}

type extractedKey struct{}

func extractedTrace(ctx context.Context) extracted {
	if ctx == nil {
		return extracted{}
	}
	got, _ := ctx.Value(extractedKey{}).(extracted)
	return got
}

// Extract reads a W3C traceparent header into ctx.
func Extract(ctx context.Context, header http.Header) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if header == nil {
		return ctx
	}
	traceID, spanID, ok := ParseTraceparent(header.Get(traceparentHeader))
	if !ok {
		return ctx
	}
	return context.WithValue(ctx, extractedKey{}, extracted{TraceID: traceID, SpanID: spanID})
}

// Inject writes the current span as a W3C traceparent header.
func Inject(ctx context.Context, header http.Header) {
	if header == nil {
		return
	}
	span := SpanFrom(ctx)
	if span == nil || span.TraceID == "" || span.SpanID == "" {
		got := extractedTrace(ctx)
		if got.TraceID == "" {
			return
		}
		header.Set(traceparentHeader, FormatTraceparent(got.TraceID, got.SpanID))
		return
	}
	header.Set(traceparentHeader, FormatTraceparent(span.TraceID, span.SpanID))
}

// ParseTraceparent parses version 00 W3C traceparent.
func ParseTraceparent(raw string) (traceID, spanID string, ok bool) {
	raw = strings.TrimSpace(raw)
	parts := strings.Split(raw, "-")
	if len(parts) != 4 || parts[0] != "00" {
		return "", "", false
	}
	if len(parts[1]) != 32 || len(parts[2]) != 16 || len(parts[3]) != 2 {
		return "", "", false
	}
	if _, err := hex.DecodeString(parts[1] + parts[2] + parts[3]); err != nil {
		return "", "", false
	}
	if parts[1] == strings.Repeat("0", 32) || parts[2] == strings.Repeat("0", 16) {
		return "", "", false
	}
	return parts[1], parts[2], true
}

func FormatTraceparent(traceID, spanID string) string {
	return "00-" + traceID + "-" + spanID + "-01"
}

func InjectRequest(req *http.Request) {
	if req == nil {
		return
	}
	Inject(req.Context(), req.Header)
}

func newTraceID() string {
	var buf [16]byte
	_, _ = rand.Read(buf[:])
	return hex.EncodeToString(buf[:])
}

func newSpanID() string {
	var buf [8]byte
	_, _ = rand.Read(buf[:])
	return hex.EncodeToString(buf[:])
}

func enqueue(span *Span) {
	exportOnce.Do(func() {
		go exportLoop()
	})
	traceMu.Lock()
	maxQueue := traceCfg.maxQueue
	if maxQueue <= 0 {
		maxQueue = defaultOTLPQueueSize
	}
	if len(exportQueue) >= maxQueue {
		exportQueue = exportQueue[1:]
		droppedSpan++
	}
	exportQueue = append(exportQueue, span)
	traceMu.Unlock()
}

func exportLoop() {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for range ticker.C {
		flushExport()
	}
}

func flushExport() {
	traceMu.Lock()
	batch := exportQueue
	exportQueue = nil
	endpoint := traceCfg.endpoint
	service := traceCfg.service
	client := traceCfg.client
	disabled := traceCfg.disabled
	headers := traceCfg.headers
	traceMu.Unlock()
	if disabled || endpoint == "" || len(batch) == 0 || client == nil {
		return
	}
	payload := otlpPayload(service, batch)
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	resp, err := client.Do(req)
	if err != nil {
		return
	}
	_ = resp.Body.Close()
}

func otlpPayload(service string, spans []*Span) map[string]any {
	out := make([]map[string]any, 0, len(spans))
	for _, span := range spans {
		if span == nil {
			continue
		}
		attrs := []map[string]any{}
		span.mu.Lock()
		for k, v := range span.Attrs {
			attrs = append(attrs, map[string]any{"key": k, "value": map[string]any{"stringValue": v}})
		}
		item := map[string]any{
			"traceId":           span.TraceID,
			"spanId":            span.SpanID,
			"name":              span.Name,
			"kind":              span.Kind,
			"startTimeUnixNano": fmt.Sprintf("%d", span.Start.UnixNano()),
			"endTimeUnixNano":   fmt.Sprintf("%d", span.EndedAt.UnixNano()),
			"attributes":        attrs,
		}
		if span.ParentSpanID != "" {
			item["parentSpanId"] = span.ParentSpanID
		}
		span.mu.Unlock()
		out = append(out, item)
	}
	return map[string]any{
		"resourceSpans": []map[string]any{{
			"resource": map[string]any{
				"attributes": []map[string]any{{
					"key": "service.name", "value": map[string]any{"stringValue": service},
				}},
			},
			"scopeSpans": []map[string]any{{
				"scope": map[string]any{"name": "agent-factory"},
				"spans": out,
			}},
		}},
	}
}

// Flush exports queued spans immediately.
func Flush() { flushExport() }

// FlushForTest exports queued spans immediately.
func FlushForTest() { Flush() }
