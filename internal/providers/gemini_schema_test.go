package providers

import "testing"

func TestSanitizeGeminiSchemaConvertsForecastingKeywords(t *testing.T) {
	original := map[string]any{
		"$schema":              "https://json-schema.org/draft/2020-12/schema",
		"type":                 "object",
		"additionalProperties": false,
		"properties": map[string]any{
			"values": map[string]any{"type": "array"},
			"horizon": map[string]any{
				"type":             []any{"integer", "null"},
				"exclusiveMinimum": 0,
			},
			"model": map[string]any{"const": "holt_winters"},
			"mode": map[string]any{
				"oneOf": []any{
					map[string]any{"type": "string"},
					map[string]any{"type": "null"},
				},
			},
			"note": map[string]any{},
		},
	}
	got := sanitizeGeminiSchema(original).(map[string]any)
	if _, ok := original["$schema"]; !ok {
		t.Fatal("sanitizer mutated the original schema")
	}
	if _, ok := got["$schema"]; ok {
		t.Fatalf("$schema remained: %#v", got)
	}
	if _, ok := got["additionalProperties"]; ok {
		t.Fatalf("additionalProperties remained: %#v", got)
	}
	props := got["properties"].(map[string]any)
	values := props["values"].(map[string]any)
	if values["type"] != "array" {
		t.Fatalf("values=%#v", values)
	}
	items, _ := values["items"].(map[string]any)
	if items["type"] != "string" {
		t.Fatalf("missing items were not filled: %#v", values)
	}
	horizon := props["horizon"].(map[string]any)
	if horizon["type"] != "integer" || horizon["nullable"] != true {
		t.Fatalf("type union not flattened to nullable: %#v", horizon)
	}
	if _, ok := horizon["exclusiveMinimum"]; ok {
		t.Fatalf("exclusiveMinimum remained: %#v", horizon)
	}
	if horizon["minimum"] != 0 {
		t.Fatalf("exclusiveMinimum was not converted: %#v", horizon)
	}
	model := props["model"].(map[string]any)
	if _, ok := model["const"]; ok {
		t.Fatalf("const remained: %#v", model)
	}
	enum, _ := model["enum"].([]any)
	if len(enum) != 1 || enum[0] != "holt_winters" {
		t.Fatalf("const was not converted to enum: %#v", model)
	}
	mode := props["mode"].(map[string]any)
	if _, ok := mode["oneOf"]; ok {
		t.Fatalf("oneOf remained: %#v", mode)
	}
	if mode["nullable"] != true || mode["type"] != "string" {
		t.Fatalf("oneOf null was not rewritten: %#v", mode)
	}
	note := props["note"].(map[string]any)
	if note["type"] != "string" {
		t.Fatalf("empty object=%#v", note)
	}
}

func TestSanitizeGeminiSchemaFillsObjectProperties(t *testing.T) {
	got := sanitizeGeminiSchema(map[string]any{"type": "object"}).(map[string]any)
	props, ok := got["properties"].(map[string]any)
	if !ok {
		t.Fatalf("object properties missing: %#v", got)
	}
	if len(props) != 0 {
		t.Fatalf("properties=%#v", props)
	}
}
