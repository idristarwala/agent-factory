package openapi

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGeneratedSpecHasNoUntypedObjectStubs(t *testing.T) {
	raw, err := os.ReadFile("openapi.json")
	if err != nil {
		raw, err = os.ReadFile(filepath.Join("..", "..", "internal", "openapi", "openapi.json"))
	}
	if err != nil {
		t.Fatal(err)
	}
	var spec map[string]any
	if err := json.Unmarshal(raw, &spec); err != nil {
		t.Fatal(err)
	}
	paths, _ := spec["paths"].(map[string]any)
	if len(paths) < 90 {
		t.Fatalf("paths=%d", len(paths))
	}
	for path, item := range paths {
		methods, _ := item.(map[string]any)
		for method, opRaw := range methods {
			op, _ := opRaw.(map[string]any)
			if body, ok := op["requestBody"].(map[string]any); ok {
				schema := contentSchema(body)
				if isUntypedObject(schema) {
					t.Errorf("%s %s requestBody is an untyped object stub", method, path)
				}
			}
			responses, _ := op["responses"].(map[string]any)
			okResp, _ := responses["200"].(map[string]any)
			if schema := contentSchema(okResp); isUntypedObject(schema) {
				t.Errorf("%s %s 200 response is an untyped object stub", method, path)
			}
		}
	}
}

func contentSchema(node map[string]any) map[string]any {
	content, _ := node["content"].(map[string]any)
	app, _ := content["application/json"].(map[string]any)
	schema, _ := app["schema"].(map[string]any)
	return schema
}

func isUntypedObject(schema map[string]any) bool {
	if schema == nil {
		return false
	}
	if _, ok := schema["$ref"]; ok {
		return false
	}
	if schema["type"] != "object" {
		return false
	}
	_, hasProps := schema["properties"]
	_, hasAddl := schema["additionalProperties"]
	return !hasProps && !hasAddl
}

func TestCheckedInSpecMatchesGenerator(t *testing.T) {
	routesRaw, err := os.ReadFile(filepath.Join("..", "api", "routes.go"))
	if err != nil {
		t.Fatal(err)
	}
	var routes []Route
	for _, line := range strings.Split(string(routesRaw), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{\"") {
			continue
		}
		line = strings.TrimSuffix(line, ",")
		parts := strings.Split(line, "\", \"")
		if len(parts) != 2 {
			continue
		}
		method := strings.TrimPrefix(parts[0], "{\"")
		path := strings.TrimSuffix(parts[1], "\"}")
		routes = append(routes, Route{Method: method, Path: path})
	}
	got, err := Generate(routes)
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile("openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatal("internal/openapi/openapi.json is stale; run go run ./cmd/openapi-gen")
	}
}
