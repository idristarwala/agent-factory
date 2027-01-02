package providers

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

const answered = `{"choices":[{"message":{"content":"{\"answer\":\"yes\"}"},"finish_reason":"stop"}],"usage":{"prompt_tokens":40,"completion_tokens":7,"total_tokens":47}}`

func unansweredProvider(t *testing.T, retries int, handler http.HandlerFunc) *httpProvider {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	p := newHTTP("unanswered-"+t.Name(), server.URL, "k", "m-"+t.Name(), "openai", Options{MaxTokens: 500, MaxTokensConfigured: true, Retries: retries})
	p.sleep = func(context.Context, time.Duration) error { return nil }
	return p
}

func TestACallThatTimesOutIsCounted(t *testing.T) {
	for name, call := range map[string]func(*httpProvider, context.Context, Request) (Response, error){
		"complete": func(p *httpProvider, ctx context.Context, req Request) (Response, error) { return p.Complete(ctx, req) },
		"stream": func(p *httpProvider, ctx context.Context, req Request) (Response, error) {
			return p.Stream(ctx, req, nil)
		},
	} {
		t.Run(name, func(t *testing.T) {
			release := make(chan struct{})
			p := unansweredProvider(t, 0, func(w http.ResponseWriter, r *http.Request) {
				select {
				case <-release:
				case <-r.Context().Done():
				}
			})
			defer close(release)
			ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			defer cancel()
			resp, err := call(p, ctx, Request{Instructions: "decide", MaxTokens: 300})
			if err == nil {
				t.Fatal("the call should have timed out")
			}
			if resp.Usage.UnansweredCompletionTokens != 300 || resp.Usage.UnansweredPromptTokens <= 0 || resp.Usage.TotalTokens != 0 {
				t.Fatalf("usage %+v", resp.Usage)
			}
		})
	}
}

func TestARetryKeepsTheCallThatWasLost(t *testing.T) {
	var calls atomic.Int32
	p := unansweredProvider(t, 2, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusGatewayTimeout)
			return
		}
		_, _ = w.Write([]byte(answered))
	})
	resp, err := p.Complete(context.Background(), Request{Instructions: "decide"})
	if err != nil {
		t.Fatal(err)
	}
	// The same request used 7 output tokens when it was answered, not the limit of 500.
	if resp.Usage.TotalTokens != 47 || resp.Usage.UnansweredCompletionTokens != 7 || resp.Usage.UnansweredPromptTokens <= 0 || resp.Usage.UnansweredPromptTokens > 40 {
		t.Fatalf("usage %+v", resp.Usage)
	}
}

func TestACallTheProviderRefusedIsFree(t *testing.T) {
	for _, status := range []int{400, 401, 429, 500, 503} {
		p := unansweredProvider(t, 0, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) })
		resp, err := p.Complete(context.Background(), Request{Instructions: "decide"})
		if err == nil || !resp.Usage.Empty() {
			t.Fatalf("status %d: err %v usage %+v", status, err, resp.Usage)
		}
	}
}

func TestACallThatNeverLeftIsFree(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	_ = listener.Close()
	p := newHTTP("never-left", "http://"+address, "k", "m", "openai", Options{MaxTokens: 500, MaxTokensConfigured: true})
	resp, err := p.Complete(context.Background(), Request{Instructions: "decide"})
	if err == nil || !resp.Usage.Empty() {
		t.Fatalf("err %v usage %+v", err, resp.Usage)
	}
}

type failingAfterCharge struct{ Provider }

func (failingAfterCharge) Name() string { return "first" }

func (failingAfterCharge) Complete(context.Context, Request) (Response, error) {
	return Response{Usage: Usage{UnansweredPromptTokens: 10, UnansweredCompletionTokens: 20}}, &ProviderError{Kind: ErrTimeout, Message: "timed out"}
}

func TestAFallbackKeepsWhatTheFirstProviderCanHaveCharged(t *testing.T) {
	resp, err := (&Chain{Providers: []Provider{failingAfterCharge{}, NewOffline()}}).Complete(context.Background(), Request{})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Usage.UnansweredPromptTokens != 10 || resp.Usage.UnansweredCompletionTokens != 20 {
		t.Fatalf("usage %+v", resp.Usage)
	}
}
