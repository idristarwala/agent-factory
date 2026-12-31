package providers_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/providers"
)

// forecastSeriesSchema is the live forecasting shape: object parameters whose
// series fields are arrays with no items. Gemini 3 rejects that with
// "properties[values].items: missing field".
func forecastSeriesSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"values":        map[string]any{"type": "array"},
			"history":       map[string]any{"type": "array"},
			"inventory":     map[string]any{"type": "array", "description": "Stock for the same periods."},
			"horizon":       map[string]any{"type": "integer"},
			"period":        map[string]any{"type": "integer"},
			"model":         map[string]any{"type": "string"},
			"backend":       map[string]any{"type": "string"},
			"as_of":         map[string]any{"type": "string"},
			"cutoff_index":  map[string]any{"type": "integer"},
			"refuse_future": map[string]any{"type": "boolean"},
			"quantiles":     map[string]any{"type": "array"},
			"values_from":   map[string]any{"type": "string"},
		},
	}
}

func forecastToolDef() providers.ToolDef {
	return providers.ToolDef{
		Type: "function",
		Function: providers.ToolFunction{
			Name:        "forecast_series",
			Description: "Forecast a series with a labeled engine.",
			Parameters:  forecastSeriesSchema(),
		},
	}
}

func TestGeminiNativeForecastToolRequestUsesAcceptedSchema(t *testing.T) {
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
		Tools:    []providers.ToolDef{forecastToolDef()},
		Messages: []providers.Message{{Role: "user", Content: "forecast"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	params := nativeGeminiToolParams(t, got, "forecast_series")
	if problems := geminiSchemaProblems(params, "forecast_series"); len(problems) > 0 {
		t.Fatalf("native Gemini request body is not in Gemini's accepted subset: %v\nschema=%s", problems, mustJSON(params))
	}
}

func TestOpenRouterGeminiForecastToolRequestUsesAcceptedSchema(t *testing.T) {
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
		Tools:    []providers.ToolDef{forecastToolDef()},
		Messages: []providers.Message{{Role: "user", Content: "forecast"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	params := openAIToolParams(t, got, "forecast_series")
	if problems := geminiSchemaProblems(params, "forecast_series"); len(problems) > 0 {
		t.Fatalf("OpenRouter Gemini request body is not in Gemini's accepted subset: %v\nschema=%s", problems, mustJSON(params))
	}
}

func TestOpenAICompatibleNonGeminiKeepsOriginalForecastSchema(t *testing.T) {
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

	original := forecastSeriesSchema()
	_, err := providers.NewOpenAICompatible("openai-compatible", srv.URL, "k", "openai/gpt-6").Complete(context.Background(), providers.Request{
		Tools:    []providers.ToolDef{forecastToolDef()},
		Messages: []providers.Message{{Role: "user", Content: "forecast"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	params := openAIToolParams(t, got, "forecast_series")
	values, _ := params["properties"].(map[string]any)["values"].(map[string]any)
	if _, hasItems := values["items"]; hasItems {
		t.Fatalf("non-Gemini schema was rewritten: %#v", values)
	}
	if values["type"] != original["properties"].(map[string]any)["values"].(map[string]any)["type"] {
		t.Fatalf("non-Gemini type changed: %#v", values)
	}
}

func TestRecordedGeminiForecastToolCallParses(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "gemini_forecast_series_tool_call.json"))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(raw)
	}))
	defer srv.Close()

	resp, err := providers.NewGemini(srv.URL, "k", "gemini-3.8-flash").Complete(context.Background(), providers.Request{
		Tools:    []providers.ToolDef{forecastToolDef()},
		Messages: []providers.Message{{Role: "user", Content: "forecast the series"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.ToolCalls) != 1 {
		t.Fatalf("tool calls=%d", len(resp.ToolCalls))
	}
	call := resp.ToolCalls[0]
	if call.Function.Name != "forecast_series" {
		t.Fatalf("name=%q", call.Function.Name)
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(call.Function.Arguments), &args); err != nil {
		t.Fatal(err)
	}
	if args["horizon"] != 2.0 && args["horizon"] != 2 {
		t.Fatalf("args=%#v", args)
	}
}

func nativeGeminiToolParams(t *testing.T, payload map[string]any, name string) map[string]any {
	t.Helper()
	tools, _ := payload["tools"].([]any)
	if len(tools) == 0 {
		t.Fatalf("tools missing: %#v", payload)
	}
	wrap, _ := tools[0].(map[string]any)
	decls, _ := wrap["functionDeclarations"].([]any)
	for _, item := range decls {
		decl, _ := item.(map[string]any)
		if decl["name"] == name {
			params, _ := decl["parameters"].(map[string]any)
			return params
		}
	}
	t.Fatalf("tool %s missing: %#v", name, decls)
	return nil
}

func openAIToolParams(t *testing.T, payload map[string]any, name string) map[string]any {
	t.Helper()
	tools, _ := payload["tools"].([]any)
	for _, item := range tools {
		tool, _ := item.(map[string]any)
		fn, _ := tool["function"].(map[string]any)
		if fn["name"] == name {
			params, _ := fn["parameters"].(map[string]any)
			return params
		}
	}
	t.Fatalf("tool %s missing: %#v", name, payload["tools"])
	return nil
}

func geminiSchemaProblems(v any, path string) []string {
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
			problems = append(problems, geminiSchemaProblems(child, path+"."+name)...)
		}
	}
	if items, ok := schema["items"]; ok {
		problems = append(problems, geminiSchemaProblems(items, path+".items")...)
	}
	if anyOf, ok := schema["anyOf"].([]any); ok {
		for i, child := range anyOf {
			problems = append(problems, geminiSchemaProblems(child, fmt.Sprintf("%s.anyOf[%d]", path, i))...)
		}
	}
	return problems
}

func mustJSON(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}
