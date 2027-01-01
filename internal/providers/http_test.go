package providers_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestDefaultMaxTokensOnCompatibleRequest(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		writeOpenAI(w, `{"answer":"complete","reasons":["ok"],"doubt":0.1,"cited_evidence":[]}`)
	}))
	defer srv.Close()
	_, err := providers.NewOpenAICompatible("openai-compatible", srv.URL, "k", "mock").Complete(context.Background(), providers.Request{})
	if err != nil {
		t.Fatal(err)
	}
	if got["max_tokens"] != float64(8192) {
		t.Fatalf("max_tokens=%v", got["max_tokens"])
	}
	if _, ok := got["reasoning_effort"]; ok {
		t.Fatal("reasoning_effort should be omitted when unset")
	}
	if _, ok := got["reasoning"]; ok {
		t.Fatal("reasoning should be omitted when unset")
	}
	rf, _ := got["response_format"].(map[string]any)
	if rf["type"] != "json_object" {
		t.Fatalf("response_format=%v", got["response_format"])
	}
}

func TestMaxTokensAndReasoningOverrides(t *testing.T) {
	t.Setenv("AGENT_FACTORY_MAX_TOKENS", "700")
	t.Setenv("OPENAI_COMPATIBLE_MAX_TOKENS", "512")
	t.Setenv("OPENAI_COMPATIBLE_REASONING_EFFORT", "low")
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		writeOpenAI(w, `{"answer":"complete","reasons":["ok"],"doubt":0.1,"cited_evidence":[]}`)
	}))
	defer srv.Close()
	_, err := providers.NewOpenAICompatible("openai-compatible", srv.URL, "k", "mock").Complete(context.Background(), providers.Request{})
	if err != nil {
		t.Fatal(err)
	}
	if got["max_tokens"] != float64(512) {
		t.Fatalf("provider override lost: %v", got["max_tokens"])
	}
	if got["reasoning_effort"] != "low" {
		t.Fatalf("reasoning_effort=%v", got["reasoning_effort"])
	}
}

func TestGlobalMaxTokensOverride(t *testing.T) {
	t.Setenv("AGENT_FACTORY_MAX_TOKENS", "800")
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		writeOpenAI(w, `{"answer":"complete","reasons":["ok"],"doubt":0.1,"cited_evidence":[]}`)
	}))
	defer srv.Close()
	_, err := providers.NewOpenAI(srv.URL, "k", "mock").Complete(context.Background(), providers.Request{})
	if err != nil {
		t.Fatal(err)
	}
	if got["max_tokens"] != float64(800) {
		t.Fatalf("max_tokens=%v", got["max_tokens"])
	}
}

func TestInvalidMaxTokensFailsFast(t *testing.T) {
	t.Setenv("AGENT_FACTORY_MAX_TOKENS", "0")
	if err := providers.ValidateEnv(); err == nil {
		t.Fatal("expected invalid max tokens")
	}
	t.Setenv("AGENT_FACTORY_MAX_TOKENS", "nope")
	if err := providers.ValidateEnv(); err == nil {
		t.Fatal("expected non-numeric max tokens to fail")
	}
}

func TestAnthropicAndGeminiSendMaxTokens(t *testing.T) {
	var anthropic, gemini map[string]any
	a := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&anthropic)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"content":     []map[string]string{{"type": "text", "text": `{"answer":"complete","reasons":["ok"],"doubt":0.1,"cited_evidence":[]}`}},
			"stop_reason": "end_turn",
		})
	}))
	defer a.Close()
	g := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gemini)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []map[string]any{{
				"content":      map[string]any{"parts": []map[string]string{{"text": `{"answer":"complete","reasons":["ok"],"doubt":0.1,"cited_evidence":[]}`}}},
				"finishReason": "STOP",
			}},
		})
	}))
	defer g.Close()
	if _, err := providers.NewAnthropic(a.URL, "k", "mock").Complete(context.Background(), providers.Request{}); err != nil {
		t.Fatal(err)
	}
	if _, err := providers.NewGemini(g.URL, "k", "mock").Complete(context.Background(), providers.Request{}); err != nil {
		t.Fatal(err)
	}
	if anthropic["max_tokens"] != float64(8192) {
		t.Fatalf("anthropic max_tokens=%v", anthropic["max_tokens"])
	}
	cfg, _ := gemini["generationConfig"].(map[string]any)
	if cfg["maxOutputTokens"] != float64(8192) {
		t.Fatalf("gemini maxOutputTokens=%v", cfg)
	}
}

func TestErrorBodySurfacedAndSanitized(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(402)
		_, _ = io.WriteString(w, `{"error":"requires more credits","api_key":"super-secret-key"}`)
	}))
	defer srv.Close()
	_, err := providers.NewOpenAICompatible("openai-compatible", srv.URL, "super-secret-key", "mock").Complete(context.Background(), providers.Request{})
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "402") || !strings.Contains(err.Error(), "requires more credits") {
		t.Fatalf("missing diagnostics: %v", err)
	}
	if strings.Contains(err.Error(), "super-secret-key") {
		t.Fatal("api key leaked")
	}
}

func TestUsageParsedFromCompatibleResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{
				"message":       map[string]string{"content": `{"answer":"complete","reasons":["ok"],"doubt":0.1,"cited_evidence":[]}`},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{
				"prompt_tokens": 12, "completion_tokens": 8, "total_tokens": 20,
				"completion_tokens_details": map[string]any{"reasoning_tokens": 5},
			},
		})
	}))
	defer srv.Close()
	resp, err := providers.NewOpenAICompatible("openai-compatible", srv.URL, "k", "mock").Complete(context.Background(), providers.Request{})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Usage.PromptTokens != 12 || resp.Usage.CompletionTokens != 8 || resp.Usage.TotalTokens != 20 || resp.Usage.ReasoningTokens != 5 {
		t.Fatalf("usage=%#v", resp.Usage)
	}
}

func TestReasoningModelUsesHigherDefaultMaxTokens(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		writeOpenAI(w, `{"answer":"complete","reasons":["ok"],"doubt":0.1,"cited_evidence":[]}`)
	}))
	defer srv.Close()
	if _, err := providers.NewOpenAI(srv.URL, "k", "o3-mini").Complete(context.Background(), providers.Request{}); err != nil {
		t.Fatal(err)
	}
	if got["max_completion_tokens"] != float64(16384) {
		t.Fatalf("reasoning max_completion_tokens=%v", got["max_completion_tokens"])
	}
}

func TestTruncatedCompletionRetriesWithEscalatedMaxTokens(t *testing.T) {
	var calls atomic.Int32
	var second map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if calls.Add(1) == 1 {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{
					"message":       map[string]string{"content": `{"answer":"comp`},
					"finish_reason": "length",
				}},
				"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 8192, "total_tokens": 8202, "completion_tokens_details": map[string]any{"reasoning_tokens": 8000}},
			})
			return
		}
		second = body
		writeOpenAI(w, `{"answer":"complete","reasons":["ok"],"doubt":0.1,"cited_evidence":[]}`)
	}))
	defer srv.Close()
	resp, err := providers.NewOpenAI(srv.URL, "k", "mock").Complete(context.Background(), providers.Request{})
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls=%d", calls.Load())
	}
	if second["max_tokens"] != float64(16384) {
		t.Fatalf("escalated max_tokens=%v", second["max_tokens"])
	}
	if resp.Parsed["answer"] != "complete" || resp.Truncated {
		t.Fatalf("retry response %#v", resp)
	}
}

func TestSkipTruncationRetryDoesNotEscalateAgain(t *testing.T) {
	var calls atomic.Int32
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_ = json.NewDecoder(r.Body).Decode(&got)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{
				"message":       map[string]string{"content": `{"answer":"comp`},
				"finish_reason": "length",
			}},
			"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 64, "total_tokens": 74},
		})
	}))
	defer srv.Close()
	resp, err := providers.NewOpenAI(srv.URL, "k", "mock").Complete(context.Background(), providers.Request{
		MaxTokens: 1024, ReasoningEffort: "none", SkipTruncationRetry: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("recovery must not escalate tokens again, calls=%d", calls.Load())
	}
	if !resp.Truncated {
		t.Fatalf("expected truncated response, got %#v", resp)
	}
	if got["max_tokens"] != float64(1024) {
		t.Fatalf("max_tokens=%v", got["max_tokens"])
	}
	if got["reasoning_effort"] != "none" {
		t.Fatalf("reasoning_effort=%v", got["reasoning_effort"])
	}
}

func TestRetryAfterHTTPDateThenSuccess(t *testing.T) {
	t.Setenv("AGENT_FACTORY_RETRY_BASE", "1ms")
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", time.Now().Add(20*time.Millisecond).UTC().Format(http.TimeFormat))
			w.WriteHeader(429)
			_, _ = io.WriteString(w, "slow down")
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

func TestRetryCancelDuringBackoff(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "5")
		w.WriteHeader(429)
		_, _ = io.WriteString(w, "limited")
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	started := time.Now()
	_, err := providers.NewOpenAI(srv.URL, "k", "mock").Complete(ctx, providers.Request{})
	if err == nil {
		t.Fatal("expected cancellation during Retry-After wait")
	}
	if time.Since(started) > 2*time.Second {
		t.Fatalf("backoff ignored context: %s", time.Since(started))
	}
}

func TestRetryAfterOn429ThenSuccess(t *testing.T) {
	t.Setenv("AGENT_FACTORY_RETRY_BASE", "1ms")
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(429)
			_, _ = io.WriteString(w, "slow down")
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
	if calls.Load() != 2 {
		t.Fatalf("calls=%d", calls.Load())
	}
}

func TestTransient503Recovery(t *testing.T) {
	t.Setenv("AGENT_FACTORY_RETRY_BASE", "1ms")
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(503)
			_, _ = io.WriteString(w, "unavailable")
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

func TestRetryExhaustionAndCancel(t *testing.T) {
	t.Setenv("AGENT_FACTORY_RETRY_BASE", "1ms")
	t.Setenv("AGENT_FACTORY_HTTP_RETRIES", "2")
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(429)
		_, _ = io.WriteString(w, "still limited")
	}))
	defer srv.Close()
	_, err := providers.NewOpenAI(srv.URL, "k", "mock").Complete(context.Background(), providers.Request{})
	if err == nil || !strings.Contains(err.Error(), "429") {
		t.Fatalf("expected exhausted 429, got %v", err)
	}
	if calls.Load() != 3 {
		t.Fatalf("calls=%d", calls.Load())
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = providers.NewOpenAI(srv.URL, "k", "mock").Complete(ctx, providers.Request{})
	if err == nil {
		t.Fatal("cancelled context should stop")
	}
}

func TestResponseFormatFallback(t *testing.T) {
	var calls atomic.Int32
	var second map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if calls.Add(1) == 1 {
			w.WriteHeader(400)
			_, _ = io.WriteString(w, `{"error":"response_format json_object is not supported"}`)
			return
		}
		second = body
		writeOpenAI(w, `{"answer":"complete","reasons":["ok"],"doubt":0.1,"cited_evidence":[]}`)
	}))
	defer srv.Close()
	if _, err := providers.NewOpenAI(srv.URL, "k", "mock").Complete(context.Background(), providers.Request{}); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls=%d", calls.Load())
	}
	if _, ok := second["response_format"]; ok {
		t.Fatal("fallback request still sent response_format")
	}
}

func TestTimeoutConfiguration(t *testing.T) {
	t.Setenv("AGENT_FACTORY_HTTP_TIMEOUT", "2m")
	if err := providers.ValidateEnv(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OPENAI_COMPATIBLE_TIMEOUT", "45")
	if err := providers.ValidateEnv(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_FACTORY_HTTP_TIMEOUT", "never")
	if err := providers.ValidateEnv(); err == nil {
		t.Fatal("invalid timeout should fail")
	}
}

func TestJSONExtractor(t *testing.T) {
	cases := []string{
		"{\"answer\":\"split\",\"reasons\":[\"ok\"],\"doubt\":0.1,\"cited_evidence\":[]}",
		"```json\n{\"answer\":\"split\",\"reasons\":[\"ok\"],\"doubt\":0.1,\"cited_evidence\":[]}\n```",
		"Here is the result:\n{\"answer\":\"split\",\"reasons\":[\"has {brace} inside\"],\"doubt\":0.1,\"cited_evidence\":[]}\nThanks",
		"reasoning...\n```\n{\"nested\":{\"answer\":\"split\"},\"answer\":\"split\",\"reasons\":[\"ok\"],\"doubt\":0.1,\"cited_evidence\":[]}\n```",
	}
	for _, text := range cases {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeOpenAI(w, text)
		}))
		resp, err := providers.NewOpenAI(srv.URL, "k", "mock").Complete(context.Background(), providers.Request{})
		srv.Close()
		if err != nil {
			t.Fatalf("%s: %v", text, err)
		}
		if resp.Parsed == nil || resp.Parsed["answer"] != "split" {
			t.Fatalf("failed to extract from %q: %#v", text, resp.Parsed)
		}
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeOpenAI(w, `{"answer":"split","reasons":["truncated"`)
	}))
	defer srv.Close()
	resp, err := providers.NewOpenAI(srv.URL, "k", "mock").Complete(context.Background(), providers.Request{})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Parsed != nil {
		t.Fatalf("truncated json should not parse: %#v", resp.Parsed)
	}
}

func TestRoleRoutingAndFallback(t *testing.T) {
	base := providers.NewOffline()
	roles := providers.BindRoles(base)
	if roles.For("worker").Name() != "offline" || roles.For("steward").Name() != "offline" || roles.For("judge").Name() != "offline" {
		t.Fatal("unset roles should fall back to the default provider")
	}
	t.Setenv("AGENT_FACTORY_WORKER_PROVIDER", "offline")
	t.Setenv("AGENT_FACTORY_STEWARD_PROVIDER", "openai-compatible")
	t.Setenv("AGENT_FACTORY_STEWARD_MODEL", "steward-model")
	t.Setenv("AGENT_FACTORY_STEWARD_BASE_URL", "http://127.0.0.1:9")
	t.Setenv("AGENT_FACTORY_JUDGE_MODEL", "judge-model")
	t.Setenv("OPENAI_COMPATIBLE_BASE_URL", "http://127.0.0.1:9")
	live := providers.NewOpenAICompatible("openai-compatible", "http://127.0.0.1:9", "k", "global-model")
	roles = providers.BindRoles(live)
	if roles.For("worker").Name() != "offline" {
		t.Fatalf("worker=%s", roles.For("worker").Name())
	}
	if providers.ModelOf(roles.For("steward")) != "steward-model" {
		t.Fatalf("steward model=%s", providers.ModelOf(roles.For("steward")))
	}
	if providers.ModelOf(roles.For("judge")) != "judge-model" {
		t.Fatalf("judge model=%s", providers.ModelOf(roles.For("judge")))
	}
	if providers.ModelOf(roles.For("arbiter")) != "judge-model" {
		t.Fatalf("unset arbiter should use the judge route, got %s", providers.ModelOf(roles.For("arbiter")))
	}
	t.Setenv("AGENT_FACTORY_ARBITER_MAX_TOKENS", "2000")
	roles = providers.BindRoles(live)
	if providers.ModelOf(roles.For("arbiter")) != "judge-model" {
		t.Fatalf("arbiter max tokens alone changed the model to %s", providers.ModelOf(roles.For("arbiter")))
	}
	t.Setenv("AGENT_FACTORY_JUDGE_HEADERS", `{"X-Gateway-Key":"judge-gateway"}`)
	var gotHeader, gotModel string
	headerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHeader = r.Header.Get("X-Gateway-Key")
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotModel, _ = body["model"].(string)
		writeOpenAI(w, `{"verdict":"approve","reason":"ok","confidence":0.9}`)
	}))
	defer headerSrv.Close()
	t.Setenv("AGENT_FACTORY_JUDGE_BASE_URL", headerSrv.URL)
	roles = providers.BindRoles(live)
	if _, err := roles.For("arbiter").Complete(context.Background(), providers.Request{}); err != nil {
		t.Fatal(err)
	}
	if gotHeader != "judge-gateway" || gotModel != "judge-model" {
		t.Fatalf("arbiter dropped the judge route: header %q model %q", gotHeader, gotModel)
	}
	t.Setenv("AGENT_FACTORY_JUDGE_HEADERS", "")
	t.Setenv("AGENT_FACTORY_JUDGE_BASE_URL", "")
	t.Setenv("AGENT_FACTORY_ARBITER_MAX_TOKENS", "")
	t.Setenv("AGENT_FACTORY_ARBITER_MODEL", "arbiter-model")
	roles = providers.BindRoles(live)
	if providers.ModelOf(roles.For("arbiter")) != "arbiter-model" {
		t.Fatalf("arbiter model=%s", providers.ModelOf(roles.For("arbiter")))
	}
	if providers.ModelOf(roles.For("judge")) != "judge-model" {
		t.Fatalf("judge changed when arbiter was set: %s", providers.ModelOf(roles.For("judge")))
	}
	var called string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		called, _ = body["model"].(string)
		writeOpenAI(w, `{"verdict":"approve","reason":"ok","confidence":0.9}`)
	}))
	defer srv.Close()
	t.Setenv("AGENT_FACTORY_ARBITER_PROVIDER", "openai-compatible")
	t.Setenv("AGENT_FACTORY_ARBITER_BASE_URL", srv.URL)
	t.Setenv("AGENT_FACTORY_ARBITER_API_KEY", "k")
	t.Setenv("AGENT_FACTORY_ARBITER_MODEL", "arbiter-model")
	roles = providers.BindRoles(live)
	if _, err := roles.For("arbiter").Complete(context.Background(), providers.Request{}); err != nil {
		t.Fatal(err)
	}
	if called != "arbiter-model" {
		t.Fatalf("arbiter called %q", called)
	}
	if roles.For("unknown").Name() != live.Name() {
		t.Fatal("unknown role should use default")
	}
}

func TestDefaultTimeoutIsNinetySeconds(t *testing.T) {
	if providers.DefaultTimeout != 90*time.Second {
		t.Fatalf("timeout=%s", providers.DefaultTimeout)
	}
	if providers.DefaultReadTimeout != 180*time.Second {
		t.Fatalf("read timeout=%s", providers.DefaultReadTimeout)
	}
}

func TestOpenAICompatibleSendsToolsAndParsesToolCalls(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{
				"message": map[string]any{
					"role": "assistant", "content": nil,
					"tool_calls": []map[string]any{{
						"id": "call_1", "type": "function",
						"function": map[string]any{"name": "lookup", "arguments": `{"id":"1"}`},
					}},
				},
				"finish_reason": "tool_calls",
			}},
			"usage": map[string]any{"prompt_tokens": 9, "completion_tokens": 3, "total_tokens": 12},
		})
	}))
	defer srv.Close()
	resp, err := providers.NewOpenAICompatible("openai-compatible", srv.URL, "k", "mock").Complete(context.Background(), providers.Request{
		Instructions: "use tools",
		Tools:        []providers.ToolDef{{Type: "function", Function: providers.ToolFunction{Name: "lookup", Description: "read", Parameters: map[string]any{"type": "object"}}}},
		Messages:     []providers.Message{{Role: "user", Content: "find 1"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got["tools"] == nil {
		t.Fatalf("tools missing from payload: %#v", got)
	}
	if _, ok := got["response_format"]; ok {
		t.Fatal("tool calls should omit json_object response_format")
	}
	if len(resp.ToolCalls) != 1 || resp.ToolCalls[0].Function.Name != "lookup" {
		t.Fatalf("tool calls=%#v", resp.ToolCalls)
	}
	if resp.Usage.TotalTokens != 12 {
		t.Fatalf("usage=%#v", resp.Usage)
	}
}

func TestProviderSendsPairedSequentialToolHistory(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		writeOpenAI(w, `{"answer":"complete","reasons":["ok"],"doubt":0.1,"cited_evidence":[]}`)
	}))
	defer srv.Close()
	_, err := providers.NewOpenAICompatible("openai-compatible", srv.URL, "k", "mistralai/mistral-5-flash").Complete(context.Background(), providers.Request{
		Purpose: "turn",
		Messages: []providers.Message{
			{Role: "user", Content: "exchange"},
			{Role: "assistant", ToolCalls: []providers.ToolCall{{ID: "c2", Type: "function", Function: providers.ToolCallFunction{Name: "get_order", Arguments: "{}"}}}},
			{Role: "tool", Name: "get_order", ToolCallID: "c2", Content: "order"},
			{Role: "assistant", ToolCalls: []providers.ToolCall{{ID: "c3", Type: "function", Function: providers.ToolCallFunction{Name: "get_product", Arguments: "{}"}}}},
			{Role: "tool", Name: "get_product", ToolCallID: "c3", Content: "product"},
			{Role: "assistant", Content: "confirm?"},
			{Role: "user", Content: "yes"},
		},
		Tools: []providers.ToolDef{{Type: "function", Function: providers.ToolFunction{Name: "get_order"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	messages, _ := got["messages"].([]any)
	if err := mistralPairingError(messages); err != "" {
		t.Fatalf("provider sent unpaired history: %s %#v", err, messages)
	}
}

func TestRetryUnexpectedEOFThenSuccess(t *testing.T) {
	t.Setenv("AGENT_FACTORY_RETRY_BASE", "1ms")
	t.Setenv("AGENT_FACTORY_HTTP_RETRIES", "2")
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			hj, ok := w.(http.Hijacker)
			if !ok {
				t.Fatal("hijack unsupported")
			}
			conn, _, err := hj.Hijack()
			if err != nil {
				t.Fatal(err)
			}
			_, _ = conn.Write([]byte("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 80\r\n\r\n{"))
			_ = conn.Close()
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
		t.Fatalf("unexpected EOF was not retried, calls=%d", calls.Load())
	}
}

func mistralPairingError(messages []any) string {
	i := 0
	for i < len(messages) {
		msg, _ := messages[i].(map[string]any)
		role, _ := msg["role"].(string)
		if role == "system" {
			i++
			continue
		}
		calls, _ := msg["tool_calls"].([]any)
		if role == "assistant" && len(calls) > 0 {
			want := map[string]bool{}
			for _, item := range calls {
				call, _ := item.(map[string]any)
				id, _ := call["id"].(string)
				want[id] = true
			}
			i++
			for i < len(messages) {
				next, _ := messages[i].(map[string]any)
				if next["role"] != "tool" {
					break
				}
				id, _ := next["tool_call_id"].(string)
				delete(want, id)
				i++
			}
			if len(want) > 0 {
				return "Not the same number of function calls and responses"
			}
			continue
		}
		if role == "tool" {
			return "orphan tool result"
		}
		i++
	}
	return ""
}

func writeOpenAI(w http.ResponseWriter, content string) {
	_ = json.NewEncoder(w).Encode(map[string]any{
		"choices": []map[string]any{{
			"message":       map[string]string{"content": content},
			"finish_reason": "stop",
		}},
	})
}

func TestPatienceOutlastsTheProviderTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(300 * time.Millisecond)
		writeOpenAI(w, `{"answer":"complete","reasons":["ok"],"doubt":0.1,"cited_evidence":[]}`)
	}))
	defer srv.Close()
	t.Setenv("AGENT_FACTORY_HTTP_TIMEOUT", "100ms")
	p := providers.NewOpenAICompatible("openai-compatible", srv.URL, "k", "patience-mock")
	if _, err := p.Complete(context.Background(), providers.Request{}); err == nil {
		t.Fatal("a slow reply should time out")
	}
	if _, err := p.Complete(context.Background(), providers.Request{Patience: 10 * time.Second}); err != nil {
		t.Fatalf("a patient call timed out: %v", err)
	}
}
