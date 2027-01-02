package providers

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/obs"
)

const streamedOK = "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"

func streamFrom(t *testing.T, kind string, req Request, reply func(call int, w http.ResponseWriter)) (Response, string, int, []time.Duration, error) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reply(int(calls.Add(1)), w)
	}))
	defer srv.Close()
	opt, err := optionsFor(kind)
	if err != nil {
		t.Fatal(err)
	}
	p := newHTTP(kind, srv.URL, "k", "m", kind, opt)
	p.retries = 2
	var waits []time.Duration
	p.sleep = func(_ context.Context, d time.Duration) error {
		waits = append(waits, d)
		return nil
	}
	seen := ""
	req.Purpose, req.Messages = "turn", []Message{{Role: "user", Content: "Go"}}
	resp, err := p.Stream(context.Background(), req, func(s string) { seen += s })
	return resp, seen, int(calls.Load()), waits, err
}

func TestStreamRetriesRefusalsBeforeAnyToken(t *testing.T) {
	for _, status := range []int{429, 500, 502, 503, 504} {
		resp, seen, calls, waits, err := streamFrom(t, "openai-compatible", Request{}, func(call int, w http.ResponseWriter) {
			if call == 1 {
				w.Header().Set("Retry-After", "7")
				w.WriteHeader(status)
				return
			}
			_, _ = io.WriteString(w, streamedOK)
		})
		if err != nil || resp.Text != "ok" || seen != "ok" || calls != 2 {
			t.Fatalf("status %d: %+v seen %q after %d calls, %v", status, resp, seen, calls, err)
		}
		if len(waits) != 1 || waits[0] < 7*time.Second {
			t.Fatalf("status %d: Retry-After ignored, waited %v", status, waits)
		}
	}
	var metrics bytes.Buffer
	if err := obs.Default().WritePrometheus(&metrics); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"agent_factory_provider_429_total", "agent_factory_provider_errors_total"} {
		if !strings.Contains(metrics.String(), name+`{provider="openai-compatible"}`) {
			t.Errorf("%s was not recorded", name)
		}
	}
}

func TestStreamGivesUpOnOtherRefusalsAndAfterItsRetries(t *testing.T) {
	for status, want := range map[int]int{401: 1, 503: 3} {
		_, _, calls, _, err := streamFrom(t, "openai-compatible", Request{}, func(_ int, w http.ResponseWriter) { w.WriteHeader(status) })
		if err == nil || calls != want {
			t.Errorf("status %d: %d calls, want %d (%v)", status, calls, want, err)
		}
	}
}

func TestStreamDoesNotRepeatTokensAlreadySent(t *testing.T) {
	_, seen, calls, _, err := streamFrom(t, "openai-compatible", Request{}, func(_ int, w http.ResponseWriter) {
		w.Header().Set("Content-Length", "100000")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"half\"}}]}\n\n")
	})
	if err == nil || seen != "half" || calls != 1 {
		t.Fatalf("a broken stream gave %q after %d calls, %v", seen, calls, err)
	}
}

func TestStreamHonorsPatience(t *testing.T) {
	t.Setenv("AGENT_FACTORY_HTTP_TIMEOUT", "100ms")
	slow := func(_ int, w http.ResponseWriter) {
		time.Sleep(300 * time.Millisecond)
		_, _ = io.WriteString(w, streamedOK)
	}
	if _, _, _, _, err := streamFrom(t, "openai-compatible", Request{}, slow); err == nil {
		t.Fatal("a slow stream should time out")
	}
	if resp, _, _, _, err := streamFrom(t, "openai-compatible", Request{Patience: 10 * time.Second}, slow); err != nil || resp.Text != "ok" {
		t.Fatalf("a patient stream timed out: %v", err)
	}
}

func TestStreamRejectsAnOversizedReply(t *testing.T) {
	line := []byte(":" + strings.Repeat("x", 1<<20) + "\n")
	_, _, calls, _, err := streamFrom(t, "openai-compatible", Request{}, func(_ int, w http.ResponseWriter) {
		for sent := 0; sent <= maxStreamBody; sent += len(line) {
			if _, err := w.Write(line); err != nil {
				return
			}
		}
		_, _ = io.WriteString(w, streamedOK)
	})
	if err == nil || !strings.Contains(err.Error(), "exceeded") || calls != 1 {
		t.Fatalf("oversized stream: %d calls, %v", calls, err)
	}
}
