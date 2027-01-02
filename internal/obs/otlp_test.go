package obs

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	collector "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/proto"

	"github.com/idristarwala/agent-factory/internal/redact"
)

// receiver is a local OTLP backend for both protocols.
type receiver struct {
	collector.UnimplementedTraceServiceServer
	mu      sync.Mutex
	batches []*tracepb.ResourceSpans
	auth    []string
	raw     strings.Builder
	refuse  int
	calls   int
}

func (r *receiver) take(req *collector.ExportTraceServiceRequest, auth string) {
	r.batches = append(r.batches, req.ResourceSpans...)
	r.auth = append(r.auth, auth)
	text, _ := json.Marshal(req)
	r.raw.Write(text)
}

func (r *receiver) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	if r.calls <= r.refuse {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	body, _ := io.ReadAll(req.Body)
	var got collector.ExportTraceServiceRequest
	if err := proto.Unmarshal(body, &got); err != nil || !strings.HasSuffix(req.URL.Path, "/v1/traces") {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	r.take(&got, req.Header.Get("Authorization"))
	w.Header().Set("Content-Type", "application/x-protobuf")
}

func (r *receiver) Export(ctx context.Context, req *collector.ExportTraceServiceRequest) (*collector.ExportTraceServiceResponse, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	md, _ := metadata.FromIncomingContext(ctx)
	r.take(req, strings.Join(md.Get("authorization"), ","))
	return &collector.ExportTraceServiceResponse{}, nil
}

func (r *receiver) spans() []*tracepb.Span {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*tracepb.Span
	for _, batch := range r.batches {
		for _, scope := range batch.ScopeSpans {
			out = append(out, scope.Spans...)
		}
	}
	return out
}

func (r *receiver) resource(key string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, batch := range r.batches {
		for _, kv := range batch.Resource.Attributes {
			if kv.Key == key {
				out = append(out, kv.Value.GetStringValue())
			}
		}
	}
	return out
}

func (r *receiver) text() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.raw.String()
}

func startHTTP(t *testing.T, r *receiver) string {
	t.Helper()
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	return srv.URL
}

// configure applies settings, and restores the quiet default afterwards.
func configure(t *testing.T, env map[string]string) {
	t.Helper()
	t.Cleanup(ConfigureFromEnv)
	for k, v := range env {
		t.Setenv(k, v)
	}
	ConfigureFromEnv()
}

func TestExportOverHTTPAndGRPC(t *testing.T) {
	SetVersion("9.9.9")
	httpSide := &receiver{}
	grpcSide := &receiver{}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer()
	collector.RegisterTraceServiceServer(server, grpcSide)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	for _, side := range []struct {
		protocol, endpoint string
		got                *receiver
	}{
		{"http/protobuf", startHTTP(t, httpSide), httpSide},
		{"grpc", "http://" + listener.Addr().String(), grpcSide},
	} {
		t.Run(side.protocol, func(t *testing.T) {
			configure(t, map[string]string{
				"OTEL_EXPORTER_OTLP_ENDPOINT": side.endpoint, "OTEL_EXPORTER_OTLP_PROTOCOL": side.protocol,
				"OTEL_EXPORTER_OTLP_HEADERS": "Authorization=Bearer%20test-token-value,x-version=4",
				"AGENT_FACTORY_ENVIRONMENT":  "staging",
			})
			ctx := WithDomain(WithTenant(WithCaseID(context.Background(), "case-a"), "acme"), "invoices")
			_, span := Start(ctx, "work", WithAttrs("count", 3, "ratio", 0.5, "ok", true))
			span.Event("checked", "attempt", 2)
			span.End()
			Flush()
			spans := side.got.spans()
			if len(spans) != 1 || spans[0].Name != "work" || len(spans[0].Events) != 1 {
				t.Fatalf("spans %v", spans)
			}
			types := map[string]string{}
			for _, kv := range spans[0].Attributes {
				types[kv.Key] = strings.TrimPrefix(fmt.Sprintf("%T", kv.Value.Value), "*v1.AnyValue_")
			}
			if types["count"] != "IntValue" || types["ratio"] != "DoubleValue" || types["ok"] != "BoolValue" || types["case_id"] != "StringValue" {
				t.Fatalf("attribute types %v", types)
			}
			if side.got.auth[0] != "Bearer test-token-value" {
				t.Fatalf("authorization %q", side.got.auth)
			}
			for key, want := range map[string]string{
				"service.name": "agent-factory", "service.version": "9.9.9", "deployment.environment.name": "staging",
				"tenant_id": "acme", "domain_id": "invoices",
			} {
				if got := side.got.resource(key); len(got) != 1 || got[0] != want {
					t.Errorf("resource %s = %v, want %s", key, got, want)
				}
			}
		})
	}
}

func TestFullQueueCountsDroppedSpans(t *testing.T) {
	got := &receiver{}
	configure(t, map[string]string{
		"OTEL_EXPORTER_OTLP_ENDPOINT": startHTTP(t, got), "OTEL_BSP_MAX_QUEUE_SIZE": "2", "OTEL_BSP_SCHEDULE_DELAY": "60000",
		"OTEL_BSP_MAX_EXPORT_BATCH_SIZE": "512",
	})
	got.mu.Lock() // the backend answers only after every span has ended
	before := DroppedSpans()
	for range 5 {
		_, span := Start(context.Background(), "span")
		span.End()
	}
	lost := DroppedSpans() - before
	got.mu.Unlock()
	Flush()
	if kept := len(got.spans()); lost != 3 || kept != 2 {
		t.Fatalf("dropped %d and exported %d, want 3 and 2", lost, kept)
	}
}

func TestExportRetriesThenCountsFailure(t *testing.T) {
	got := &receiver{refuse: 1}
	configure(t, map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": startHTTP(t, got)})
	before := DroppedSpans()
	_, span := Start(context.Background(), "retried")
	span.End()
	Flush()
	if len(got.spans()) != 1 || got.calls != 2 || DroppedSpans() != before {
		t.Fatalf("calls %d spans %d dropped %d", got.calls, len(got.spans()), DroppedSpans()-before)
	}

	refused := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) }))
	defer refused.Close()
	configure(t, map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": refused.URL})
	_, span = Start(context.Background(), "lost")
	span.End()
	Flush()
	var metrics strings.Builder
	_ = Default().WritePrometheus(&metrics)
	if DroppedSpans() != before+1 || !strings.Contains(metrics.String(), `agent_factory_trace_spans_dropped_total{reason="export_failed"}`) {
		t.Fatalf("a failed export was not counted: %d", DroppedSpans()-before)
	}
}

func TestSamplingFollowsRatioAndParentAndKeepsErrors(t *testing.T) {
	got := &receiver{}
	configure(t, map[string]string{
		"OTEL_EXPORTER_OTLP_ENDPOINT": startHTTP(t, got), "OTEL_TRACES_SAMPLER": "parentbased_traceidratio", "OTEL_TRACES_SAMPLER_ARG": "0.25",
		"OTEL_BSP_MAX_QUEUE_SIZE": "10000",
	})
	const total = 2000
	for range total {
		_, span := Start(context.Background(), "ratio")
		span.End()
	}
	Flush()
	if share := float64(len(got.spans())) / total; share < 0.20 || share > 0.30 {
		t.Fatalf("sampled share %.3f, want about 0.25", share)
	}

	count := func(name string) int {
		n := 0
		for _, span := range got.spans() {
			if span.Name == name {
				n++
			}
		}
		return n
	}
	const trace = "00-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	_, yes := Start(ExtractTraceparent(context.Background(), trace+"01-bbbbbbbbbbbbbbbb-01"), "parent-yes")
	yes.End()
	_, no := Start(ExtractTraceparent(context.Background(), trace+"02-bbbbbbbbbbbbbbbb-00"), "parent-no")
	no.End()
	ctx, root := Start(ExtractTraceparent(context.Background(), trace+"03-bbbbbbbbbbbbbbbb-00"), "error-root")
	_, before := Start(ctx, "error-before")
	before.End()
	_, bad := Start(ctx, "error-itself")
	bad.Fail("timeout", "too slow")
	bad.End()
	root.End()
	Flush()
	for name, want := range map[string]int{"parent-yes": 1, "parent-no": 0, "error-root": 1, "error-before": 1, "error-itself": 1} {
		if count(name) != want {
			t.Errorf("%s exported %d times, want %d", name, count(name), want)
		}
	}
}

func TestPlantedSecretsAndPersonalDataNeverLeave(t *testing.T) {
	got := &receiver{}
	configure(t, map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": startHTTP(t, got), "AGENT_FACTORY_TRACE_CONTENT": "true"})
	redact.Register("registered-opaque-value")
	planted := []string{
		"sk-ant-plantedkey0001", "ghp_plantedtoken0001", "AKIAPLANTED00001", "hunter2planted", "dsnpassword0001",
		"registered-opaque-value", "jane.planted@example.com", "415-555-0134", "+14155550134", "123-45-6789", "4111 1111 1111 1111", "nestedsecret01",
	}
	text := strings.Join([]string{
		"key sk-ant-plantedkey0001 ghp_plantedtoken0001 AKIAPLANTED00001", "password=hunter2planted",
		"postgres://app:dsnpassword0001@db/x", "registered-opaque-value", "mail jane.planted@example.com or 415-555-0134 or +14155550134",
		"ssn 123-45-6789 card 4111 1111 1111 1111",
	}, " ")
	_, span := Start(context.Background(), "call for jane.planted@example.com", WithAttrs("note", text))
	span.Set("gen_ai.input.messages", Content([]any{map[string]any{"role": "user", "content": text + ` {"a":1}`}, map[string]any{"role": "user", "content": `{"api_key":"nestedsecret01"}`}}))
	span.Set("gen_ai.tool.call.arguments", Content(map[string]any{"password": "hunter2planted", "q": text}))
	span.Set("list", []string{text})
	span.Event("failed "+text, "why", text)
	span.Fail("refused", text)
	span.End()
	Flush()
	out := got.text()
	if out == "" {
		t.Fatal("nothing exported")
	}
	for _, secret := range planted {
		if strings.Contains(out, secret) {
			t.Errorf("%q left the process", secret)
		}
	}
}

func TestFailedRedactionDropsTheText(t *testing.T) {
	got := &receiver{}
	configure(t, map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": startHTTP(t, got)})
	redactText = func(string) string { panic("broken pattern") }
	t.Cleanup(func() { redactText = redact.Text })
	_, span := Start(context.Background(), "raw-name", WithAttrs("note", "raw-note"))
	span.Fail("x", "raw-message")
	span.End()
	Flush()
	if out := got.text(); out == "" || strings.Contains(out, "raw-") {
		t.Fatalf("raw text was exported: %s", out)
	}
}

func TestTenantRoutesNeverMix(t *testing.T) {
	shared, acme := &receiver{}, &receiver{}
	path := filepath.Join(t.TempDir(), "routes.json")
	if err := os.WriteFile(path, fmt.Appendf(nil, `{"tenants":{
		"acme":{"endpoint":%q,"headers_env":"ACME_TRACE_HEADERS","capture_content":true},
		"nohdr":{"endpoint":%q},
		"broken":{"endpoint":%q,"headers_env":"MISSING_TRACE_HEADERS"},
		"quiet":{"capture_content":false}},
		"domains":{"secretive":{"capture_content":false}}}`, startHTTP(t, acme), startHTTP(t, acme), startHTTP(t, acme)), 0o600); err != nil {
		t.Fatal(err)
	}
	configure(t, map[string]string{
		"OTEL_EXPORTER_OTLP_ENDPOINT": startHTTP(t, shared), "OTEL_EXPORTER_OTLP_HEADERS": "Authorization=shared-credential-value",
		"ACME_TRACE_HEADERS": "Authorization=acme-credential-value", "AGENT_FACTORY_TRACE_ROUTES": path,
	})
	for _, tenant := range []string{"acme", "globex", "nohdr", "broken"} {
		_, span := Start(WithTenant(context.Background(), tenant), "for-"+tenant)
		span.End()
	}
	Flush()
	names := func(r *receiver) string {
		var out []string
		for _, span := range r.spans() {
			out = append(out, span.Name)
		}
		return strings.Join(out, " ")
	}
	if got := names(shared); got != "for-globex" {
		t.Fatalf("shared backend got %q", got)
	}
	if got := names(acme); strings.Contains(got, "globex") || strings.Contains(got, "broken") || !strings.Contains(got, "for-acme") || !strings.Contains(got, "for-nohdr") {
		t.Fatalf("acme backend got %q", got)
	}
	if strings.Join(acme.auth, " ") == "" || strings.Contains(strings.Join(acme.auth, " "), "shared") {
		t.Fatalf("a tenant backend got the shared credential: %q", acme.auth)
	}
	if got := shared.resource("tenant_id"); len(got) != 1 || got[0] != "globex" {
		t.Fatalf("tenant on the shared backend: %v", got)
	}

	bg := context.Background()
	for name, tc := range map[string]struct {
		ctx  context.Context
		want bool
	}{
		"default":         {bg, false},
		"tenant on":       {WithTenant(bg, "acme"), true},
		"domain off wins": {WithDomain(WithTenant(bg, "acme"), "secretive"), false},
		"held-out work":   {WithoutContent(WithTenant(bg, "acme")), false},
	} {
		if got := CapturesContent(tc.ctx); got != tc.want {
			t.Errorf("%s: captures content = %v", name, got)
		}
	}
	t.Setenv("AGENT_FACTORY_TRACE_CONTENT", "true")
	ConfigureFromEnv()
	if !CapturesContent(bg) || CapturesContent(WithTenant(bg, "quiet")) {
		t.Error("a tenant could not turn content capture off")
	}
}

func TestUnreadableRoutesExportNothing(t *testing.T) {
	shared := &receiver{}
	configure(t, map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": startHTTP(t, shared), "AGENT_FACTORY_TRACE_ROUTES": filepath.Join(t.TempDir(), "missing.json")})
	_, span := Start(WithTenant(context.Background(), "acme"), "hidden")
	span.End()
	Flush()
	if len(shared.spans()) != 0 {
		t.Fatal("spans went to the shared backend although the routes are unknown")
	}
}

func TestCarrierAndCaseTrace(t *testing.T) {
	id := CaseTraceID("acme", "case-1", "")
	if id != CaseTraceID("acme", "case-1", "") || id == CaseTraceID("globex", "case-1", "") {
		t.Fatal("a case trace ID must be stable and differ by tenant")
	}
	ctx := WithTenant(WithCaseID(WithTraceID(context.Background(), id), "case-1"), "acme")
	ctx, span := Start(WithDomain(ctx, "jane@example.com"), "root")
	defer span.End()
	if span.TraceID != id || span.ParentSpanID != "" {
		t.Fatalf("trace %s parent %s", span.TraceID, span.ParentSpanID)
	}
	got := Carrier(ctx)
	if got["traceparent"] != span.Traceparent() || got["baggage"] != "tenant_id=acme,case_id=case-1" {
		t.Fatalf("carrier %v", got)
	}
	header := http.Header{}
	header.Set("traceparent", span.Traceparent())
	header.Set("tracestate", "vendor=1")
	header.Set("baggage", "tenant_id=other")
	next := Extract(context.Background(), header)
	if Tenant(next) != "" {
		t.Fatal("incoming baggage chose the tenant")
	}
	out := http.Header{}
	_, child := Start(next, "child")
	Inject(Rejoin(context.Background(), next), out)
	child.End()
	if out.Get("tracestate") != "vendor=1" || child.TraceID != id {
		t.Fatalf("tracestate %q trace %s", out.Get("tracestate"), child.TraceID)
	}
}
