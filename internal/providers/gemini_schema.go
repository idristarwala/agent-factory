package providers

import (
	"fmt"
	"strings"
)

// geminiSchemaKeys is the OpenAPI subset Gemini accepts on FunctionDeclaration.parameters.
// Unknown JSON Schema keywords are dropped so a 400 does not reject the whole tool list.
var geminiSchemaKeys = map[string]bool{
	"type": true, "format": true, "title": true, "description": true, "nullable": true,
	"enum": true, "items": true, "maxItems": true, "minItems": true, "properties": true,
	"required": true, "minProperties": true, "maxProperties": true, "minimum": true,
	"maximum": true, "minLength": true, "maxLength": true, "pattern": true, "example": true,
	"anyOf": true, "propertyOrdering": true, "default": true, "ref": true, "defs": true,
}

func geminiModelName(model string) bool {
	return strings.Contains(strings.ToLower(model), "gemini")
}

func needsGeminiToolSchema(kind, model string) bool {
	return kind == "gemini" || geminiModelName(model)
}

func sanitizeGeminiSchema(v any) any {
	switch t := v.(type) {
	case map[string]any:
		return sanitizeGeminiSchemaMap(t)
	case []any:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = sanitizeGeminiSchema(item)
		}
		return out
	case []string:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = item
		}
		return out
	default:
		return v
	}
}

func sanitizeGeminiSchemaMap(in map[string]any) map[string]any {
	if len(in) == 0 {
		return map[string]any{"type": "string"}
	}
	src := cloneSchemaMap(in)
	normalizeGeminiSchemaKeywords(src)

	out := make(map[string]any, len(src))
	for key, item := range src {
		switch key {
		case "type":
			if union := schemaTypeUnion(item); union != nil {
				chosen, nullable := flattenGeminiType(union)
				out["type"] = chosen
				if nullable {
					out["nullable"] = true
				}
				continue
			}
			out["type"] = item
		case "properties":
			props, _ := item.(map[string]any)
			cleaned := make(map[string]any, len(props))
			for name, child := range props {
				cleaned[name] = sanitizeGeminiSchema(child)
			}
			out["properties"] = cleaned
		case "items":
			out["items"] = sanitizeGeminiSchema(item)
		case "anyOf":
			out["anyOf"] = item
		case "defs":
			defs, _ := item.(map[string]any)
			cleaned := make(map[string]any, len(defs))
			for name, child := range defs {
				cleaned[name] = sanitizeGeminiSchema(child)
			}
			out["defs"] = cleaned
		case "enum":
			out["enum"] = sanitizeGeminiSchema(item)
		case "required", "propertyOrdering":
			out[key] = stringList(item)
		default:
			if geminiSchemaKeys[key] {
				out[key] = item
			}
		}
	}

	rewriteGeminiAnyOf(out)
	if fmt.Sprint(out["type"]) == "null" {
		out["type"] = "string"
		out["nullable"] = true
	}
	fillGeminiSchemaType(out)
	if fmt.Sprint(out["type"]) == "array" {
		if _, ok := out["items"]; !ok {
			out["items"] = map[string]any{"type": "string"}
		}
	}
	if fmt.Sprint(out["type"]) == "object" {
		if _, ok := out["properties"]; !ok {
			out["properties"] = map[string]any{}
		}
	}
	return out
}

func cloneSchemaMap(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}

func normalizeGeminiSchemaKeywords(schema map[string]any) {
	if ref, ok := schema["$ref"]; ok {
		if _, exists := schema["ref"]; !exists {
			schema["ref"] = ref
		}
		delete(schema, "$ref")
	}
	if defs, ok := schema["$defs"]; ok {
		if _, exists := schema["defs"]; !exists {
			schema["defs"] = defs
		}
		delete(schema, "$defs")
	}
	if _, hasAny := schema["anyOf"]; !hasAny {
		if oneOf, ok := schema["oneOf"]; ok {
			schema["anyOf"] = oneOf
		}
	}
	delete(schema, "oneOf")
	if constant, ok := schema["const"]; ok {
		if _, hasEnum := schema["enum"]; !hasEnum {
			schema["enum"] = []any{constant}
		}
		delete(schema, "const")
	}
	convertExclusiveBound(schema, "exclusiveMinimum", "minimum")
	convertExclusiveBound(schema, "exclusiveMaximum", "maximum")
	if _, hasItems := schema["items"]; !hasItems {
		if prefix, ok := schema["prefixItems"]; ok {
			schema["items"] = prefixItemsFallback(prefix)
		}
	}
	delete(schema, "prefixItems")
	if allOf, ok := schema["allOf"].([]any); ok && len(allOf) > 0 {
		if _, hasType := schema["type"]; !hasType {
			if first, ok := allOf[0].(map[string]any); ok {
				for key, value := range first {
					if _, exists := schema[key]; !exists {
						schema[key] = value
					}
				}
			}
		}
	}
	delete(schema, "allOf")
}

func convertExclusiveBound(schema map[string]any, exclusiveKey, inclusiveKey string) {
	raw, ok := schema[exclusiveKey]
	if !ok {
		return
	}
	delete(schema, exclusiveKey)
	switch v := raw.(type) {
	case bool:
		return
	default:
		if _, exists := schema[inclusiveKey]; !exists {
			schema[inclusiveKey] = v
		}
	}
}

func prefixItemsFallback(prefix any) any {
	list, ok := prefix.([]any)
	if !ok || len(list) == 0 {
		return map[string]any{"type": "string"}
	}
	if len(list) == 1 {
		return list[0]
	}
	return map[string]any{"anyOf": list}
}

func schemaTypeUnion(item any) []any {
	switch t := item.(type) {
	case []any:
		return t
	case []string:
		out := make([]any, len(t))
		for i, value := range t {
			out[i] = value
		}
		return out
	default:
		return nil
	}
}

func flattenGeminiType(union []any) (string, bool) {
	nullable := false
	chosen := ""
	for _, item := range union {
		text := strings.TrimSpace(fmt.Sprint(item))
		if text == "" {
			continue
		}
		if text == "null" {
			nullable = true
			continue
		}
		if chosen == "" {
			chosen = text
		}
	}
	if chosen == "" {
		chosen = "string"
	}
	return chosen, nullable
}

func geminiNullSchema(schema map[string]any) bool {
	if schema == nil {
		return false
	}
	if fmt.Sprint(schema["type"]) == "null" {
		return true
	}
	if schema["nullable"] == true && fmt.Sprint(schema["type"]) == "string" && len(schema) <= 2 {
		return true
	}
	return false
}

func rewriteGeminiAnyOf(out map[string]any) {
	rawAny, ok := out["anyOf"].([]any)
	if !ok {
		if typed, ok := out["anyOf"].([]map[string]any); ok {
			rawAny = make([]any, len(typed))
			for i, item := range typed {
				rawAny[i] = item
			}
		} else {
			return
		}
	}
	var kept []any
	nullable := false
	for _, item := range rawAny {
		m, _ := item.(map[string]any)
		if geminiNullSchema(m) {
			nullable = true
			continue
		}
		kept = append(kept, sanitizeGeminiSchema(item))
	}
	if nullable {
		out["nullable"] = true
	}
	if len(kept) == 1 {
		if only, ok := kept[0].(map[string]any); ok {
			for key, value := range only {
				if _, exists := out[key]; !exists {
					out[key] = value
				}
			}
			delete(out, "anyOf")
			return
		}
	}
	if len(kept) == 0 {
		delete(out, "anyOf")
		if _, hasType := out["type"]; !hasType {
			out["type"] = "string"
		}
		return
	}
	out["anyOf"] = kept
}

func fillGeminiSchemaType(out map[string]any) {
	if _, ok := out["type"]; ok {
		return
	}
	if _, hasProps := out["properties"]; hasProps {
		out["type"] = "object"
		return
	}
	if _, hasItems := out["items"]; hasItems {
		out["type"] = "array"
		return
	}
	if _, hasAny := out["anyOf"]; hasAny {
		return
	}
	if _, hasEnum := out["enum"]; hasEnum {
		out["type"] = "string"
		return
	}
	if _, hasRef := out["ref"]; hasRef {
		return
	}
	out["type"] = "string"
}

func stringList(v any) []any {
	switch t := v.(type) {
	case []any:
		return t
	case []string:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = item
		}
		return out
	default:
		return nil
	}
}

func geminiSafeOpenAITools(tools []ToolDef) []map[string]any {
	out := make([]map[string]any, 0, len(tools))
	for _, tool := range tools {
		params := tool.Function.Parameters
		if params == nil {
			params = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		cleaned, _ := sanitizeGeminiSchema(params).(map[string]any)
		fn := map[string]any{
			"name":       tool.Function.Name,
			"parameters": cleaned,
		}
		if tool.Function.Description != "" {
			fn["description"] = tool.Function.Description
		}
		typ := tool.Type
		if typ == "" {
			typ = "function"
		}
		out = append(out, map[string]any{"type": typ, "function": fn})
	}
	return out
}
