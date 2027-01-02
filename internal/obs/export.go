package obs

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.41.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/idristarwala/agent-factory/internal/redact"
)

const (
	defaultQueueSize = 2048
	defaultBatchSize = 512
	flushTimeout     = 5 * time.Second
	shutdownTimeout  = time.Second

	dropQueueFull = "queue_full"
	dropExport    = "export_failed"
	dropRoute     = "route_unavailable"
)

// SemconvSchema names the semantic convention version that the spans follow.
const SemconvSchema = semconv.SchemaURL

type tracing struct {
	provider *sdktrace.TracerProvider
	tracer   trace.Tracer
	router   *router
	content  contentPolicy
	tenant   string
}

var (
	traceMu sync.Mutex // serializes configuration
	current atomic.Pointer[tracing]
	version atomic.Value
	dropped atomic.Int64
)

func init() {
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) {
		slog.Warn("trace export problem", "err", redact.Text(err.Error()))
	}))
	ConfigureFromEnv()
}

// SetVersion records the build version, which traces report as service.version.
// It takes effect at the next ConfigureFromEnv.
func SetVersion(v string) { version.Store(v) }

func currentTracer() trace.Tracer { return current.Load().tracer }

func processTenant() string {
	if t := current.Load(); t != nil {
		return t.tenant
	}
	return ""
}

// ConfigureFromEnv reads the OTEL_* and AGENT_FACTORY_TRACE_* settings. Nothing
// is exported unless an OTLP endpoint is set and OTEL_SDK_DISABLED is not true.
// Spans and W3C headers still propagate without an exporter.
func ConfigureFromEnv() {
	routes, err := loadRoutes(os.Getenv("AGENT_FACTORY_TRACE_ROUTES"))
	if err != nil {
		slog.Error("trace routes ignored; tenants are not exported until the file is fixed", "err", redact.Text(err.Error()))
	}
	if template := strings.TrimSpace(os.Getenv(traceURLEnv)); template != "" && !validTraceURLTemplate(template) {
		slog.Warn(traceURLEnv + " is ignored; it must be an http or https address that holds " + traceURLPlaceholder)
	}
	shared, sharedErr := sharedExporter()
	if sharedErr != nil {
		slog.Error("trace exporter is not usable", "err", redact.Text(sharedErr.Error()))
	}
	install(shared, routes, err != nil)
}

// UseExporter sends every span to exporter until the returned function restores
// the environment's settings. Tests use it with an in-memory exporter.
func UseExporter(exporter sdktrace.SpanExporter) func() {
	routes, err := loadRoutes(os.Getenv("AGENT_FACTORY_TRACE_ROUTES"))
	install(exporter, routes, err != nil)
	return ConfigureFromEnv
}

func install(shared sdktrace.SpanExporter, routes traceRoutes, closed bool) {
	traceMu.Lock()
	defer traceMu.Unlock()
	disabled := envBool("OTEL_SDK_DISABLED", false)
	next := &tracing{content: routes.contentPolicy(), tenant: strings.TrimSpace(os.Getenv("AGENT_FACTORY_TENANT_ID"))}
	sampler, keepErrors := samplerFromEnv()
	opts := []sdktrace.TracerProviderOption{sdktrace.WithIDGenerator(idGenerator{}), sdktrace.WithResource(baseResource())}
	if disabled || (shared == nil && len(routes.Tenants) == 0) {
		// Without an exporter, keep IDs and the caller's sampling flag only.
		opts = append(opts, sdktrace.WithSampler(sdktrace.ParentBased(sdktrace.AlwaysSample())))
	} else {
		next.router = newRouter(shared, routes, closed, keepErrors)
		opts = append(opts, sdktrace.WithSampler(sampler), sdktrace.WithSpanProcessor(next.router))
	}
	next.provider = sdktrace.NewTracerProvider(opts...)
	next.tracer = next.provider.Tracer(tracerName, trace.WithSchemaURL(semconv.SchemaURL))
	previous := current.Swap(next)
	if previous != nil && previous.router != nil {
		ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		_ = previous.provider.Shutdown(ctx)
	}
}

func baseResource() *resource.Resource {
	service := strings.TrimSpace(os.Getenv("OTEL_SERVICE_NAME"))
	attrs := []attribute.KeyValue{}
	if v, _ := version.Load().(string); v != "" {
		attrs = append(attrs, semconv.ServiceVersion(v))
	}
	if env := strings.TrimSpace(os.Getenv("AGENT_FACTORY_ENVIRONMENT")); env != "" {
		attrs = append(attrs, attribute.String("deployment.environment.name", env))
	}
	// OTEL_RESOURCE_ATTRIBUTES and OTEL_SERVICE_NAME win over the defaults.
	res, err := resource.New(context.Background(),
		resource.WithAttributes(append(attrs, semconv.ServiceName("agent-factory"))...),
		resource.WithTelemetrySDK(), resource.WithFromEnv())
	if err != nil || res == nil {
		res = resource.NewSchemaless(append(attrs, semconv.ServiceName(firstText(service, "agent-factory")))...)
	}
	return res
}

func firstText(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func envBool(name string, fallback bool) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	}
	return fallback
}

func envInt(name string, fallback int) int {
	if n, err := strconv.Atoi(strings.TrimSpace(os.Getenv(name))); err == nil && n > 0 {
		return n
	}
	return fallback
}

// sharedExporter builds the exporter that the standard OTEL_* settings name.
func sharedExporter() (sdktrace.SpanExporter, error) {
	if strings.EqualFold(strings.TrimSpace(os.Getenv("OTEL_TRACES_EXPORTER")), "none") || envBool("OTEL_SDK_DISABLED", false) {
		return nil, nil
	}
	protocol := firstText(os.Getenv("OTEL_EXPORTER_OTLP_TRACES_PROTOCOL"), os.Getenv("OTEL_EXPORTER_OTLP_PROTOCOL"))
	endpoint := strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT"))
	signal := endpoint != ""
	if endpoint == "" {
		endpoint = strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT"))
	}
	if endpoint == "" {
		return nil, nil
	}
	headers := firstText(os.Getenv("OTEL_EXPORTER_OTLP_TRACES_HEADERS"), os.Getenv("OTEL_EXPORTER_OTLP_HEADERS"))
	return otlpExporter(endpoint, protocol, parseOTLPHeaders(headers), signal)
}

// otlpExporter always passes its headers, even an empty set, because the OTLP
// library would otherwise add the shared OTEL_EXPORTER_OTLP_HEADERS to them.
func otlpExporter(endpoint, protocol string, headers map[string]string, signal bool) (sdktrace.SpanExporter, error) {
	for _, value := range headers {
		// Short values such as a version number are not credentials, and hiding
		// them everywhere would spoil ordinary text.
		for _, part := range strings.Fields(value) {
			if len(part) >= 12 {
				redact.Register(part)
			}
		}
	}
	if !strings.Contains(endpoint, "://") {
		endpoint = "http://" + endpoint
	}
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return nil, fmt.Errorf("the OTLP endpoint must be an http or https URL")
	}
	ctx := context.Background()
	switch strings.ToLower(strings.TrimSpace(protocol)) {
	case "grpc":
		return otlptracegrpc.New(ctx, otlptracegrpc.WithEndpointURL(endpoint), otlptracegrpc.WithHeaders(headers),
			otlptracegrpc.WithRetry(otlptracegrpc.RetryConfig{Enabled: true, InitialInterval: 250 * time.Millisecond, MaxInterval: 5 * time.Second, MaxElapsedTime: 30 * time.Second}))
	case "", "http/protobuf", "http/json":
		// The Go library sends protobuf only. Every OTLP/HTTP receiver accepts it.
		if !strings.Contains(parsed.Path, "/v1/traces") && (!signal || strings.Trim(parsed.Path, "/") == "") {
			parsed.Path = strings.TrimRight(parsed.Path, "/") + "/v1/traces"
		}
		return otlptracehttp.New(ctx, otlptracehttp.WithEndpointURL(parsed.String()), otlptracehttp.WithHeaders(headers),
			otlptracehttp.WithRetry(otlptracehttp.RetryConfig{Enabled: true, InitialInterval: 250 * time.Millisecond, MaxInterval: 5 * time.Second, MaxElapsedTime: 30 * time.Second}))
	}
	return nil, fmt.Errorf("the OTLP protocol must be grpc or http/protobuf")
}

func parseOTLPHeaders(raw string) map[string]string {
	out := map[string]string{}
	for _, part := range strings.Split(raw, ",") {
		key, value, ok := strings.Cut(strings.TrimSpace(part), "=")
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		if !ok || key == "" {
			continue
		}
		if decoded, err := url.PathUnescape(value); err == nil {
			value = decoded
		}
		out[key] = value
	}
	return out
}

// samplerFromEnv reads OTEL_TRACES_SAMPLER. An unsampled span is still recorded,
// so a trace that turns out to hold an error can be exported after all.
func samplerFromEnv() (sdktrace.Sampler, bool) {
	ratio := 1.0
	if v, err := strconv.ParseFloat(strings.TrimSpace(os.Getenv("OTEL_TRACES_SAMPLER_ARG")), 64); err == nil && v >= 0 && v <= 1 {
		ratio = v
	}
	keepErrors := envBool("AGENT_FACTORY_TRACE_KEEP_ERRORS", true)
	var base sdktrace.Sampler
	switch strings.ToLower(strings.TrimSpace(os.Getenv("OTEL_TRACES_SAMPLER"))) {
	case "always_on":
		base = sdktrace.AlwaysSample()
	case "always_off":
		return sdktrace.NeverSample(), false
	case "traceidratio":
		base = sdktrace.TraceIDRatioBased(ratio)
	case "parentbased_always_off":
		base = sdktrace.ParentBased(sdktrace.NeverSample())
	case "parentbased_traceidratio":
		base = sdktrace.ParentBased(sdktrace.TraceIDRatioBased(ratio))
	default:
		base = sdktrace.ParentBased(sdktrace.AlwaysSample())
	}
	if !keepErrors {
		return base, false
	}
	return recordingSampler{base}, true
}

type recordingSampler struct{ sdktrace.Sampler }

func (s recordingSampler) ShouldSample(p sdktrace.SamplingParameters) sdktrace.SamplingResult {
	result := s.Sampler.ShouldSample(p)
	if result.Decision == sdktrace.Drop {
		result.Decision = sdktrace.RecordOnly
	}
	return result
}

// destination is one OTLP backend with its own credentials and queue.
type destination struct {
	sdktrace.SpanProcessor
	limit   int64
	pending atomic.Int64
}

func newDestination(exporter sdktrace.SpanExporter) *destination {
	d := &destination{limit: int64(envInt("OTEL_BSP_MAX_QUEUE_SIZE", defaultQueueSize))}
	batch := min(envInt("OTEL_BSP_MAX_EXPORT_BATCH_SIZE", defaultBatchSize), int(d.limit))
	d.SpanProcessor = sdktrace.NewBatchSpanProcessor(&countingExporter{SpanExporter: exporter, pending: &d.pending},
		sdktrace.WithMaxQueueSize(int(d.limit)), sdktrace.WithMaxExportBatchSize(batch))
	return d
}

// OnEnd refuses a span once the queue is full, so the drop is counted here and
// the batch processor never discards one silently.
func (d *destination) OnEnd(span sdktrace.ReadOnlySpan) {
	if d.pending.Add(1) > d.limit {
		d.pending.Add(-1)
		countDropped(1, dropQueueFull)
		return
	}
	d.SpanProcessor.OnEnd(span)
}

type countingExporter struct {
	sdktrace.SpanExporter
	pending *atomic.Int64
}

func (e *countingExporter) ExportSpans(ctx context.Context, spans []sdktrace.ReadOnlySpan) error {
	err := e.SpanExporter.ExportSpans(ctx, spans)
	e.pending.Add(-int64(len(spans)))
	if err != nil {
		global.Inc("agent_factory_trace_export_failures_total")
		countDropped(len(spans), dropExport)
	}
	return err
}

func countDropped(n int, reason string) {
	dropped.Add(int64(n))
	global.Add("agent_factory_trace_spans_dropped_total", uint64(n), reason)
}

// DroppedSpans reports how many spans were not exported because a queue was
// full, an export failed, or a tenant's route was not usable.
func DroppedSpans() int { return int(dropped.Load()) }

// Flush exports the spans that have ended, within a few seconds.
func Flush() {
	ctx, cancel := context.WithTimeout(context.Background(), flushTimeout)
	defer cancel()
	_ = current.Load().provider.ForceFlush(ctx)
}

// FlushForTest exports the spans that have ended.
func FlushForTest() { Flush() }
