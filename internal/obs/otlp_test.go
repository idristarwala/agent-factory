package obs

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestOTLPRingBufferDropsOldestAndSendsHeaders(t *testing.T) {
	var sawHeader atomic.Value
	var received atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawHeader.Store(r.Header.Get("Authorization"))
		_, _ = io.Copy(io.Discard, r.Body)
		received.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	t.Setenv("OTEL_SDK_DISABLED", "false")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", srv.URL)
	t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "Authorization=Bearer test-token")
	t.Setenv("OTEL_BSP_MAX_QUEUE_SIZE", "2")
	ConfigureFromEnv()
	t.Cleanup(ConfigureFromEnv)
	traceMu.Lock()
	exportQueue = nil
	droppedSpan = 0
	traceMu.Unlock()

	for i := 0; i < 5; i++ {
		enqueue(&Span{TraceID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", SpanID: "bbbbbbbbbbbbbbbb", Name: "span", Start: time.Now(), EndedAt: time.Now(), Attrs: map[string]string{}})
	}
	traceMu.Lock()
	queued := len(exportQueue)
	traceMu.Unlock()
	if queued != 2 {
		t.Fatalf("queued=%d want 2", queued)
	}
	if DroppedSpans() < 3 {
		t.Fatalf("dropped=%d", DroppedSpans())
	}
	flushExport()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && received.Load() == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	if received.Load() == 0 {
		t.Fatal("expected OTLP export")
	}
	if sawHeader.Load() != "Bearer test-token" {
		t.Fatalf("header=%v", sawHeader.Load())
	}
}
