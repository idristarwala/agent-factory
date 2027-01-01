package providers_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/providers"
)

const tinyPNG = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="

func TestAnthropicSendsImagesSystemAndCoalescedToolResults(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"content":     []map[string]string{{"type": "text", "text": `{"answer":"complete","reasons":["ok"],"doubt":0.1,"cited_evidence":[]}`}},
			"stop_reason": "end_turn",
			"usage":       map[string]any{"input_tokens": 11, "output_tokens": 4},
		})
	}))
	defer srv.Close()
	_, err := providers.NewAnthropic(srv.URL, "k", "mock").Complete(context.Background(), providers.Request{
		Instructions: "follow the catalog policy",
		Images:       []providers.ImagePart{{URL: tinyPNG, MIME: "image/png"}},
		Messages: []providers.Message{
			{Role: "system", Content: "You are the catalog worker."},
			{Role: "user", Content: "price this sku"},
			{Role: "assistant", ToolCalls: []providers.ToolCall{
				{ID: "call_a", Type: "function", Function: providers.ToolCallFunction{Name: "lookup", Arguments: `{"id":"1"}`}},
				{ID: "call_b", Type: "function", Function: providers.ToolCallFunction{Name: "lookup", Arguments: `{"id":"2"}`}},
			}},
			{Role: "tool", ToolCallID: "call_a", Content: "one"},
			{Role: "tool", ToolCallID: "call_b", Content: "two"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(got["system"])
	system := string(raw)
	if !strings.Contains(system, "follow the catalog policy") || !strings.Contains(system, "You are the catalog worker.") {
		t.Fatalf("system=%v", got["system"])
	}
	messages, _ := got["messages"].([]any)
	if len(messages) != 3 {
		t.Fatalf("expected user, assistant, coalesced tool results; got %#v", messages)
	}
	user, _ := messages[0].(map[string]any)
	parts, _ := user["content"].([]any)
	if len(parts) < 2 {
		t.Fatalf("user content missing image: %#v", user)
	}
	image, _ := parts[1].(map[string]any)
	source, _ := image["source"].(map[string]any)
	if image["type"] != "image" || source["type"] != "base64" || source["media_type"] != "image/png" || source["data"] == "" {
		t.Fatalf("anthropic image block=%#v", image)
	}
	toolMsg, _ := messages[2].(map[string]any)
	results, _ := toolMsg["content"].([]any)
	if toolMsg["role"] != "user" || len(results) != 2 {
		t.Fatalf("parallel tool results were not coalesced: %#v", toolMsg)
	}
}

func TestGeminiSendsImagesSystemAndParsesUsageMetadata(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []map[string]any{{
				"content":      map[string]any{"parts": []map[string]string{{"text": `{"answer":"complete","reasons":["ok"],"doubt":0.1,"cited_evidence":[]}`}}},
				"finishReason": "STOP",
			}},
			"usageMetadata": map[string]any{
				"promptTokenCount": 10, "candidatesTokenCount": 6, "thoughtsTokenCount": 3, "totalTokenCount": 19,
			},
		})
	}))
	defer srv.Close()
	resp, err := providers.NewGemini(srv.URL, "k", "mock").Complete(context.Background(), providers.Request{
		Instructions: "follow the catalog policy",
		Images:       []providers.ImagePart{{URL: tinyPNG, MIME: "image/png"}},
		Messages: []providers.Message{
			{Role: "system", Content: "You are the catalog worker."},
			{Role: "user", Content: "price this sku"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	sys, _ := got["systemInstruction"].(map[string]any)
	parts, _ := sys["parts"].([]any)
	if len(parts) != 1 {
		t.Fatalf("systemInstruction=%#v", got["systemInstruction"])
	}
	first, _ := parts[0].(map[string]any)
	systemText, _ := first["text"].(string)
	if !strings.Contains(systemText, "follow the catalog policy") || !strings.Contains(systemText, "You are the catalog worker.") {
		t.Fatalf("system text=%v", first["text"])
	}
	contents, _ := got["contents"].([]any)
	if len(contents) != 1 {
		t.Fatalf("contents=%#v", contents)
	}
	user, _ := contents[0].(map[string]any)
	userParts, _ := user["parts"].([]any)
	if len(userParts) < 2 {
		t.Fatalf("gemini user parts missing image: %#v", user)
	}
	image, _ := userParts[1].(map[string]any)
	inline, _ := image["inlineData"].(map[string]any)
	if inline["mimeType"] != "image/png" || inline["data"] == "" {
		t.Fatalf("inlineData=%#v", image)
	}
	if resp.Usage.PromptTokens != 10 || resp.Usage.ReasoningTokens != 3 || resp.Usage.TotalTokens != 19 {
		t.Fatalf("usage=%#v", resp.Usage)
	}
	if resp.Usage.CompletionTokens != 9 {
		t.Fatalf("completion should include thoughts, got %#v", resp.Usage)
	}
}

func TestGeminiUsesAPIKeyHeaderAndSanitizesTools(t *testing.T) {
	var got map[string]any
	var sawKeyQuery bool
	var sawHeader string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawKeyQuery = r.URL.Query().Get("key") != ""
		sawHeader = r.Header.Get("x-goog-api-key")
		_ = json.NewDecoder(r.Body).Decode(&got)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []map[string]any{{
				"content": map[string]any{"parts": []map[string]any{{
					"functionCall":     map[string]any{"name": "lookup", "args": map[string]any{"id": "1"}},
					"thoughtSignature": "sig-1",
				}}},
				"finishReason": "STOP",
			}},
		})
	}))
	defer srv.Close()
	resp, err := providers.NewGemini(srv.URL, "secret-key", "mock").Complete(context.Background(), providers.Request{
		Tools: []providers.ToolDef{{
			Type: "function",
			Function: providers.ToolFunction{
				Name: "lookup",
				Parameters: map[string]any{
					"$schema":              "https://json-schema.org/draft/2020-12/schema",
					"type":                 "object",
					"additionalProperties": false,
					"properties": map[string]any{
						"id": map[string]any{"type": []any{"string", "null"}},
					},
				},
			},
		}},
		Messages: []providers.Message{{Role: "user", Content: "find 1"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if sawKeyQuery {
		t.Fatal("gemini key must not appear in the URL query")
	}
	if sawHeader != "secret-key" {
		t.Fatalf("x-goog-api-key=%q", sawHeader)
	}
	tools, _ := got["tools"].([]any)
	if len(tools) == 0 {
		t.Fatalf("tools missing: %#v", got)
	}
	declWrap, _ := tools[0].(map[string]any)
	decls, _ := declWrap["functionDeclarations"].([]any)
	decl, _ := decls[0].(map[string]any)
	params, _ := decl["parameters"].(map[string]any)
	if _, ok := params["$schema"]; ok {
		t.Fatal("$schema should be stripped")
	}
	if _, ok := params["additionalProperties"]; ok {
		t.Fatal("additionalProperties should be stripped")
	}
	props, _ := params["properties"].(map[string]any)
	id, _ := props["id"].(map[string]any)
	if id["type"] != "string" {
		t.Fatalf("union type not flattened: %#v", id)
	}
	if id["nullable"] != true {
		t.Fatalf("null union member not marked nullable: %#v", id)
	}
	if len(resp.ToolCalls) != 1 || resp.ToolCalls[0].ThoughtSignature != "sig-1" {
		t.Fatalf("thoughtSignature lost: %#v", resp.ToolCalls)
	}
}

func TestGeminiCoalescesFunctionResponsesAndSendsThoughtSignature(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []map[string]any{{
				"content":      map[string]any{"parts": []map[string]string{{"text": `{"answer":"complete"}`}}},
				"finishReason": "STOP",
			}},
		})
	}))
	defer srv.Close()
	_, err := providers.NewGemini(srv.URL, "k", "mock").Complete(context.Background(), providers.Request{
		Messages: []providers.Message{
			{Role: "user", Content: "go"},
			{Role: "assistant", ToolCalls: []providers.ToolCall{{
				ID: "gemini_0", Type: "function", ThoughtSignature: "sig-9",
				Function: providers.ToolCallFunction{Name: "lookup", Arguments: `{"id":"1"}`},
			}}},
			{Role: "tool", Name: "lookup", Content: "one"},
			{Role: "tool", Name: "lookup", Content: "two"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	contents, _ := got["contents"].([]any)
	if len(contents) != 3 {
		t.Fatalf("expected user, model, coalesced tool turn; got %#v", contents)
	}
	modelTurn, _ := contents[1].(map[string]any)
	parts, _ := modelTurn["parts"].([]any)
	part, _ := parts[0].(map[string]any)
	if part["thoughtSignature"] != "sig-9" {
		t.Fatalf("thoughtSignature not sent back: %#v", part)
	}
	toolTurn, _ := contents[2].(map[string]any)
	toolParts, _ := toolTurn["parts"].([]any)
	if toolTurn["role"] != "user" || len(toolParts) != 2 {
		t.Fatalf("function responses not coalesced: %#v", toolTurn)
	}
}

func TestAnthropicParsesCacheTokens(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"content":     []map[string]string{{"type": "text", "text": `{"answer":"complete"}`}},
			"stop_reason": "end_turn",
			"usage": map[string]any{
				"input_tokens": 8, "output_tokens": 3,
				"cache_creation_input_tokens": 5, "cache_read_input_tokens": 2,
			},
		})
	}))
	defer srv.Close()
	resp, err := providers.NewAnthropic(srv.URL, "k", "mock").Complete(context.Background(), providers.Request{})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Usage.CacheCreationInputTokens != 5 || resp.Usage.CacheReadInputTokens != 2 || resp.Usage.PromptTokens != 15 {
		t.Fatalf("cache usage=%#v", resp.Usage)
	}
}

func TestProviderResponseOverflowIsRejected(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(bytesRepeat('a', (16<<20)+8))
	}))
	defer srv.Close()
	_, err := providers.NewOpenAI(srv.URL, "k", "mock").Complete(context.Background(), providers.Request{})
	if err == nil || !strings.Contains(err.Error(), "exceeded") {
		t.Fatalf("expected overflow error, got %v", err)
	}
}

func bytesRepeat(b byte, n int) []byte {
	out := make([]byte, n)
	for i := range out {
		out[i] = b
	}
	return out
}
