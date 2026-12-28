package obs

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTraceparentRoundTrip(t *testing.T) {
	traceID := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	spanID := "bbbbbbbbbbbbbbbb"
	raw := FormatTraceparent(traceID, spanID)
	gotTrace, gotSpan, ok := ParseTraceparent(raw)
	if !ok || gotTrace != traceID || gotSpan != spanID {
		t.Fatalf("parse %s -> %s %s %v", raw, gotTrace, gotSpan, ok)
	}
	if _, _, ok := ParseTraceparent("not-a-trace"); ok {
		t.Fatal("invalid traceparent should fail")
	}
}

func TestMiddlewarePropagatesIDsAndTrace(t *testing.T) {
	Setup(ioDiscard{})
	var sawRequest, sawTrace string
	h := Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawRequest = RequestID(r.Context())
		if span := SpanFrom(r.Context()); span != nil {
			sawTrace = span.TraceID
		}
		w.WriteHeader(204)
	}))
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	req.Header.Set("X-Request-Id", "req-1")
	req.Header.Set("traceparent", "00-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-bbbbbbbbbbbbbbbb-01")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if sawRequest != "req-1" {
		t.Fatalf("request_id=%s", sawRequest)
	}
	if sawTrace != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" {
		t.Fatalf("trace_id=%s", sawTrace)
	}
	if rec.Header().Get("X-Request-Id") != "req-1" {
		t.Fatalf("response request id %s", rec.Header().Get("X-Request-Id"))
	}
	if !strings.HasPrefix(rec.Header().Get("traceparent"), "00-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-") {
		t.Fatalf("response traceparent %s", rec.Header().Get("traceparent"))
	}
}

func TestPrometheusExposition(t *testing.T) {
	IncCheckRetry()
	IncCheckBlock()
	IncProvider429("openai")
	SetQueueDepth(3)
	var buf bytes.Buffer
	if err := Default().WritePrometheus(&buf); err != nil {
		t.Fatal(err)
	}
	text := buf.String()
	for _, want := range []string{
		"agent_factory_work_queue_depth",
		"agent_factory_check_retry_total",
		"agent_factory_provider_429_total",
		"# EOF",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %s in\n%s", want, text)
		}
	}
}

func TestSlogIncludesCorrelation(t *testing.T) {
	var buf bytes.Buffer
	Setup(&buf)
	ctx := WithWork(WithRequestID(context.Background(), "r1"), "w1", "c1")
	Logger(ctx).Info("hello")
	slog.InfoContext(ctx, "again")
	text := buf.String()
	for _, want := range []string{"request_id=r1", "case_id=c1", "work_id=w1"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %s in %s", want, text)
		}
	}
}

type ioDiscard struct{}

func (ioDiscard) Write(p []byte) (int, error) { return len(p), nil }
