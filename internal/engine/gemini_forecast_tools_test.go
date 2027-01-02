package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/forecast"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestEveryForecastToolSchemaIsGeminiSafeOnTheWire(t *testing.T) {
	tools := toolDefs((&Factory{}).forecastBuiltinTools())
	if len(tools) != len(forecast.ToolNames()) {
		t.Fatalf("tools=%d names=%d", len(tools), len(forecast.ToolNames()))
	}

	check := func(t *testing.T, payload map[string]any, native bool) {
		t.Helper()
		seen := map[string]bool{}
		if native {
			wraps, _ := payload["tools"].([]any)
			if len(wraps) == 0 {
				t.Fatalf("native tools missing: %#v", payload)
			}
			wrap, _ := wraps[0].(map[string]any)
			decls, _ := wrap["functionDeclarations"].([]any)
			for _, item := range decls {
				decl, _ := item.(map[string]any)
				name, _ := decl["name"].(string)
				params, _ := decl["parameters"].(map[string]any)
				if problems := geminiWireProblems(params, name); len(problems) > 0 {
					t.Errorf("%s: %v", name, problems)
				}
				seen[name] = true
			}
		} else {
			list, _ := payload["tools"].([]any)
			for _, item := range list {
				tool, _ := item.(map[string]any)
				fn, _ := tool["function"].(map[string]any)
				name, _ := fn["name"].(string)
				params, _ := fn["parameters"].(map[string]any)
				if problems := geminiWireProblems(params, name); len(problems) > 0 {
					t.Errorf("%s: %v", name, problems)
				}
				seen[name] = true
			}
		}
		for _, name := range forecast.ToolNames() {
			if !seen[name] {
				t.Errorf("request body omitted %s", name)
			}
		}
	}

	t.Run("native", func(t *testing.T) {
		var got map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewDecoder(r.Body).Decode(&got)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"candidates": []map[string]any{{
					"content":      map[string]any{"parts": []map[string]string{{"text": "ok"}}},
					"finishReason": "STOP",
				}},
			})
		}))
		defer srv.Close()
		_, err := providers.NewGemini(srv.URL, "k", "gemini-3.8-flash").Complete(context.Background(), providers.Request{
			Tools:    tools,
			Messages: []providers.Message{{Role: "user", Content: "forecast"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		check(t, got, true)
	})

	t.Run("openrouter", func(t *testing.T) {
		var got map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewDecoder(r.Body).Decode(&got)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{
					"message":       map[string]any{"role": "assistant", "content": "ok"},
					"finish_reason": "stop",
				}},
			})
		}))
		defer srv.Close()
		_, err := providers.NewOpenAICompatible("openai-compatible", srv.URL, "k", "google/gemini-3.8-flash").Complete(context.Background(), providers.Request{
			Tools:    tools,
			Messages: []providers.Message{{Role: "user", Content: "forecast"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		check(t, got, false)
	})
}

func TestRecordedGeminiForecastToolCallExecutes(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "providers", "testdata", "gemini_forecast_series_tool_call.json"))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(raw)
	}))
	defer srv.Close()

	resp, err := providers.NewGemini(srv.URL, "k", "gemini-3.8-flash").Complete(context.Background(), providers.Request{
		Tools:    toolDefs((&Factory{}).forecastBuiltinTools()),
		Messages: []providers.Message{{Role: "user", Content: "forecast"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.ToolCalls) != 1 || resp.ToolCalls[0].Function.Name != forecast.ToolForecastSeries {
		t.Fatalf("parsed calls=%#v", resp.ToolCalls)
	}

	f := openTrustFactory(t)
	d := model.Domain{ID: "weekly", PatternVocab: model.PatternVocab{Tasks: []string{"forecasting"}}}
	offered := f.domainForecastTools(d)
	trace := f.executeToolCall(context.Background(), model.Case{ID: "c1", DomainID: d.ID}, d, offered, resp.ToolCalls[0], 1, nil, nil)
	if trace.IsError {
		t.Fatalf("forecast tool failed: %v", trace.Result)
	}
	row, _ := trace.Result.(map[string]any)
	if row["engine"] != forecast.EngineGoFallback {
		t.Fatalf("engine=%v result=%#v", row["engine"], trace.Result)
	}
}

func geminiWireProblems(v any, path string) []string {
	schema, ok := v.(map[string]any)
	if !ok {
		return []string{path + " is not an object"}
	}
	var problems []string
	allowed := map[string]bool{
		"type": true, "format": true, "title": true, "description": true, "nullable": true,
		"enum": true, "items": true, "maxItems": true, "minItems": true, "properties": true,
		"required": true, "minProperties": true, "maxProperties": true, "minimum": true,
		"maximum": true, "minLength": true, "maxLength": true, "pattern": true, "example": true,
		"anyOf": true, "propertyOrdering": true, "default": true, "ref": true, "defs": true,
	}
	for key := range schema {
		if !allowed[key] {
			problems = append(problems, path+" has unsupported field "+key)
		}
	}
	if typ, ok := schema["type"]; ok {
		if _, isString := typ.(string); !isString {
			problems = append(problems, path+" type is not a single string")
		}
	}
	switch schema["type"] {
	case "array":
		if _, ok := schema["items"]; !ok {
			problems = append(problems, path+" array is missing items")
		}
	case "object":
		if _, ok := schema["properties"]; !ok {
			problems = append(problems, path+" object is missing properties")
		}
	}
	if props, ok := schema["properties"].(map[string]any); ok {
		for name, child := range props {
			problems = append(problems, geminiWireProblems(child, path+"."+name)...)
		}
	}
	if items, ok := schema["items"]; ok {
		problems = append(problems, geminiWireProblems(items, path+".items")...)
	}
	if anyOf, ok := schema["anyOf"].([]any); ok {
		for i, child := range anyOf {
			problems = append(problems, geminiWireProblems(child, fmt.Sprintf("%s.anyOf[%d]", path, i))...)
		}
	}
	return problems
}
