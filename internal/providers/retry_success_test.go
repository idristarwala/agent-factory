package providers_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestRetry500ThenSuccess(t *testing.T) {
	t.Setenv("AGENT_FACTORY_RETRY_BASE", "1ms")
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(500)
			_, _ = io.WriteString(w, "boom")
			return
		}
		writeOpenAI(w, `{"answer":"complete","reasons":["ok"],"doubt":0.1,"cited_evidence":[]}`)
	}))
	defer srv.Close()
	if _, err := providers.NewOpenAI(srv.URL, "k", "mock").Complete(context.Background(), providers.Request{}); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls=%d", calls.Load())
	}
}

func TestRetryTimeoutThenSuccess(t *testing.T) {
	t.Setenv("AGENT_FACTORY_RETRY_BASE", "1ms")
	t.Setenv("AGENT_FACTORY_HTTP_TIMEOUT", "1s")
	t.Setenv("AGENT_FACTORY_HTTP_RETRIES", "2")
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			time.Sleep(1500 * time.Millisecond)
			return
		}
		writeOpenAI(w, `{"answer":"complete","reasons":["ok"],"doubt":0.1,"cited_evidence":[]}`)
	}))
	defer srv.Close()
	resp, err := providers.NewOpenAI(srv.URL, "k", "mock").Complete(context.Background(), providers.Request{})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Parsed["answer"] != "complete" {
		t.Fatalf("%#v", resp)
	}
	if calls.Load() < 2 {
		t.Fatalf("timeout was not retried, calls=%d", calls.Load())
	}
}
