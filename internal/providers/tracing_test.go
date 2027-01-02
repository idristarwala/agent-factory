package providers

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	semconv "go.opentelemetry.io/otel/semconv/v1.41.0"

	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/obs/obstest"
)

const plainReply = `{"model":"gpt-6-luna-2026-10","choices":[{"message":{"content":"{\"answer\":\"yes\"}"},"finish_reason":"stop"}],
	"usage":{"prompt_tokens":120,"completion_tokens":30,"total_tokens":150,"cost":0.0125,"completion_tokens_details":{"reasoning_tokens":7}}}`

func quick(srv string) *httpProvider {
	p := newHTTP("openai", srv, "k", "gpt-6-luna", "openai", defaultOptions())
	p.sleep = func(context.Context, time.Duration) error { return nil }
	return p
}

func oneCall(t *testing.T, r *obstest.Recorder) tracetest.SpanStub {
	t.Helper()
	spans := r.Named("chat gpt-6-luna")
	if len(spans) != 1 {
		t.Fatalf("%d model spans, want 1", len(spans))
	}
	return spans[0]
}

func TestModelCallSpanFollowsGenAIConventions(t *testing.T) {
	r := obstest.Record(t)
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if calls++; calls == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		if req.Header.Get("Baggage") != "" || req.Header.Get("Traceparent") == "" {
			t.Errorf("a model provider got baggage %q and traceparent %q", req.Header.Get("Baggage"), req.Header.Get("Traceparent"))
		}
		_, _ = fmt.Fprint(w, plainReply)
	}))
	defer srv.Close()
	ctx := obs.WithTenant(obs.WithCaseID(context.Background(), "case-7"), "acme")
	if _, err := quick(srv.URL).Complete(ctx, Request{Purpose: "verify", Instructions: "private prompt", MaxTokens: 900}); err != nil {
		t.Fatal(err)
	}
	span := oneCall(t, r)
	for key, want := range map[string]any{
		string(semconv.GenAIOperationNameKey): "chat", string(semconv.GenAIProviderNameKey): "openai",
		string(semconv.GenAIRequestModelKey): "gpt-6-luna", string(semconv.GenAIResponseModelKey): "gpt-6-luna-2026-10",
		string(semconv.GenAIRequestMaxTokensKey): int64(900), string(semconv.GenAIUsageInputTokensKey): int64(120),
		string(semconv.GenAIUsageOutputTokensKey): int64(30), string(semconv.GenAIUsageReasoningOutputTokensKey): int64(7),
		string(semconv.GenAIConversationIDKey): "case-7", "agent_factory.agent.role": "verifier", "agent_factory.cost_usd": 0.0125,
		"agent_factory.retries": int64(1), "tenant_id": "acme",
	} {
		if got := obstest.Attr(span, key); got != want {
			t.Errorf("%s = %#v, want %#v", key, got, want)
		}
	}
	if got := fmt.Sprint(obstest.Attr(span, string(semconv.GenAIResponseFinishReasonsKey))); got != "[stop]" {
		t.Errorf("finish reasons %s", got)
	}
	if !span.EndTime.After(span.StartTime) || span.Status.Code == codes.Error {
		t.Errorf("latency %v status %v", span.EndTime.Sub(span.StartTime), span.Status)
	}
	if len(span.Events) != 1 || obstest.Value(span.Events[0].Attributes, "error.type") != "rate_limit" {
		t.Errorf("retry events %v", span.Events)
	}
	if out := fmt.Sprint(span.Attributes); strings.Contains(out, "private prompt") || strings.Contains(out, "answer") {
		t.Errorf("content was captured although it is off: %s", out)
	}
}

func TestFailedModelCallsAreErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		reply http.HandlerFunc
		want  string
	}{
		"429 exhausted": {func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(429) }, "rate_limit"},
		"timeout": {func(_ http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
			}
		}, "timeout"},
		"truncated": {func(w http.ResponseWriter, _ *http.Request) {
			_, _ = fmt.Fprint(w, strings.Replace(plainReply, `"stop"`, `"length"`, 1))
		}, "truncated"},
	} {
		t.Run(name, func(t *testing.T) {
			r := obstest.Record(t)
			srv := httptest.NewServer(tc.reply)
			defer srv.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			defer cancel()
			_, _ = quick(srv.URL).Complete(ctx, Request{Instructions: "x", SkipTruncationRetry: true})
			span := oneCall(t, r)
			if span.Status.Code != codes.Error || obstest.Attr(span, "error.type") != tc.want {
				t.Fatalf("status %v error.type %v, want %s", span.Status, obstest.Attr(span, "error.type"), tc.want)
			}
		})
	}
}

func TestStreamingSpanRecordsFirstChunk(t *testing.T) {
	r := obstest.Record(t)
	const pause = 30 * time.Millisecond
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(pause)
		_, _ = fmt.Fprint(w, `data: {"model":"served-model","choices":[{"delta":{"content":"hel"}}]}`+"\n\n")
		w.(http.Flusher).Flush()
		time.Sleep(pause)
		_, _ = fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"lo"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2}}`+"\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	if _, err := quick(srv.URL).Stream(context.Background(), Request{Instructions: "x"}, func(string) {}); err != nil {
		t.Fatal(err)
	}
	span := oneCall(t, r)
	first, _ := obstest.Attr(span, string(semconv.GenAIResponseTimeToFirstChunkKey)).(float64)
	total := span.EndTime.Sub(span.StartTime).Seconds()
	if first < pause.Seconds() || first > total-pause.Seconds()/2 {
		t.Fatalf("first chunk after %.3fs of %.3fs", first, total)
	}
	if obstest.Attr(span, "gen_ai.response.model") != "served-model" || obstest.Attr(span, "gen_ai.usage.output_tokens") != int64(2) {
		t.Fatalf("attributes %v", span.Attributes)
	}
}

func TestCapturedContentIsRedacted(t *testing.T) {
	t.Setenv("AGENT_FACTORY_TRACE_CONTENT", "true")
	r := obstest.Record(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, plainReply) }))
	defer srv.Close()
	req := Request{Messages: []Message{{Role: "user", Content: "Refund jane@example.com with sk-ant-secretsecret please"}}}
	if _, err := quick(srv.URL).Complete(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	span := oneCall(t, r)
	in, out := fmt.Sprint(obstest.Attr(span, "gen_ai.input.messages")), fmt.Sprint(obstest.Attr(span, "gen_ai.output.messages"))
	if !strings.Contains(in, "Refund") || strings.Contains(in, "jane@") || strings.Contains(in, "sk-ant-") || !strings.Contains(out, "yes") {
		t.Fatalf("input %s output %s", in, out)
	}
	if _, err := quick(srv.URL).Complete(obs.WithoutContent(context.Background()), req); err != nil {
		t.Fatal(err)
	}
	if spans := r.Named("chat gpt-6-luna"); obstest.Attr(spans[len(spans)-1], "gen_ai.input.messages") != nil {
		t.Fatal("held-out work captured content")
	}
}

func TestFallbackSaysWhy(t *testing.T) {
	r := obstest.Record(t)
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) }))
	defer down.Close()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, plainReply) }))
	defer up.Close()
	if _, err := (&Chain{Providers: []Provider{quick(down.URL), quick(up.URL)}}).Complete(context.Background(), Request{Instructions: "x"}); err != nil {
		t.Fatal(err)
	}
	spans := r.Named("chat gpt-6-luna")
	if len(spans) != 2 || obstest.Attr(spans[1], "agent_factory.call_reason") != "fallback:provider" {
		t.Fatalf("spans %v", spans)
	}
}
