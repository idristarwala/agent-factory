package providers_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestAnthropicNativeMemoryToolPassThrough(t *testing.T) {
	var payload map[string]any
	var beta string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		beta = r.Header.Get("anthropic-beta")
		_ = json.NewDecoder(r.Body).Decode(&payload)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"content":     []map[string]string{{"type": "text", "text": `{"answer":"complete","reasons":["ok"],"doubt":0.1,"cited_evidence":[]}`}},
			"stop_reason": "end_turn",
		})
	}))
	defer srv.Close()
	_, err := providers.NewAnthropic(srv.URL, "k", "mock").Complete(context.Background(), providers.Request{
		Tools: []providers.ToolDef{{Type: "memory_20250818", Function: providers.ToolFunction{Name: "memory"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	tools, _ := payload["tools"].([]any)
	if len(tools) != 1 {
		t.Fatalf("tools=%#v", payload["tools"])
	}
	tool := tools[0].(map[string]any)
	if tool["type"] != "memory_20250818" || tool["name"] != "memory" {
		t.Fatalf("native memory tool=%#v", tool)
	}
	if _, ok := tool["input_schema"]; ok {
		t.Fatalf("native memory tool must omit input_schema: %#v", tool)
	}
	if beta == "" {
		t.Fatal("expected anthropic-beta memory header")
	}
}

func TestOpenAICompatibleMemoryToolUsesFlatSchema(t *testing.T) {
	var payload map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&payload)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]any{"content": `{"answer":"complete","reasons":["ok"],"doubt":0.1,"cited_evidence":[]}`}}},
		})
	}))
	defer srv.Close()
	schema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"command": map[string]any{"type": "string"},
			"path":    map[string]any{"type": "string"},
		},
		"required":             []any{"command"},
		"additionalProperties": false,
	}
	_, err := providers.NewOpenAI(srv.URL, "k", "mock").Complete(context.Background(), providers.Request{
		Tools: []providers.ToolDef{{Type: "function", Function: providers.ToolFunction{Name: "memory", Description: "virtual memory", Parameters: schema}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	tools, _ := payload["tools"].([]any)
	if len(tools) != 1 {
		t.Fatalf("tools=%#v", payload["tools"])
	}
}
