package providers

import (
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
)

const proposalSchemaName = "agent_factory_proposal"

// CompileProposalSchema turns AllowedAnswers and AnswerFields into a strict
// JSON Schema object suitable for provider-native structured outputs.
func CompileProposalSchema(allowed []string, fields []model.AnswerField) map[string]any {
	if len(fields) > 0 {
		return compileFieldProposalSchema(fields)
	}
	if len(allowed) == 0 {
		return nil
	}
	answers := withCannotAnswer(allowed)
	return map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []any{"answer", "answer_kind", "reasons", "doubt", "cited_evidence"},
		"properties": map[string]any{
			"answer": map[string]any{
				"anyOf": []any{
					map[string]any{"type": "string", "enum": toAny(answers)},
					map[string]any{"type": "null"},
				},
			},
			"answer_kind":    map[string]any{"type": "string", "enum": toAny(answers)},
			"reasons":        stringArraySchema(),
			"doubt":          map[string]any{"type": "number"},
			"cited_evidence": stringArraySchema(),
		},
	}
}

// CompileProposalSchemaFromDocs compiles from the request's answer-field docs.
func CompileProposalSchemaFromDocs(allowed []string, docs []map[string]any) map[string]any {
	fields := make([]model.AnswerField, 0, len(docs))
	for _, doc := range docs {
		field := model.AnswerField{
			Name:        strings.TrimSpace(fmtString(doc["name"])),
			Type:        strings.TrimSpace(fmtString(doc["type"])),
			Description: strings.TrimSpace(fmtString(doc["description"])),
			Pattern:     strings.TrimSpace(fmtString(doc["pattern"])),
			Enum:        stringSliceAny(doc["enum"]),
		}
		if req, ok := doc["required"].(bool); ok {
			field.Required = req
		}
		if field.Name == "" {
			continue
		}
		fields = append(fields, field)
	}
	return CompileProposalSchema(allowed, fields)
}

// AttachProposalSchema fills Request.JSONSchema when the domain declared answers.
func AttachProposalSchema(req *Request) {
	if req == nil || req.JSONSchema != nil {
		return
	}
	schema := CompileProposalSchemaFromDocs(req.AllowedAnswers, req.AnswerFields)
	if schema == nil {
		return
	}
	req.JSONSchema = schema
	if req.JSONSchemaName == "" {
		req.JSONSchemaName = proposalSchemaName
	}
}

func compileFieldProposalSchema(fields []model.AnswerField) map[string]any {
	answerProps := map[string]any{}
	required := []any{}
	fieldNames := []any{}
	valueUnion := []any{}
	seenValue := map[string]bool{}
	for _, field := range fields {
		name := strings.TrimSpace(field.Name)
		if name == "" {
			continue
		}
		valueSchema := fieldValueSchema(field)
		answerProps[name] = valueSchema
		// OpenAI strict mode requires every property to be listed as required.
		required = append(required, name)
		if !field.Required {
			answerProps[name] = nullableSchema(valueSchema)
		}
		fieldNames = append(fieldNames, name)
		key := schemaKey(valueSchema)
		if !seenValue[key] {
			seenValue[key] = true
			valueUnion = append(valueUnion, valueSchema)
		}
	}
	if len(valueUnion) == 0 {
		valueUnion = append(valueUnion, map[string]any{"type": "string"})
	}
	valueUnion = append(valueUnion, map[string]any{"type": "null"})
	answerObject := map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             required,
		"properties":           answerProps,
	}
	return map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []any{"answer", "answer_kind", "fields", "reasons", "doubt", "cited_evidence"},
		"properties": map[string]any{
			"answer_kind": map[string]any{
				"type": "string",
				"enum": []any{"structured", "cannot_answer"},
			},
			"answer": map[string]any{
				"anyOf": []any{answerObject, map[string]any{"type": "null"}},
			},
			"fields": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type":                 "object",
					"additionalProperties": false,
					"required":             []any{"name", "value", "reason", "cited_evidence"},
					"properties": map[string]any{
						"name":           map[string]any{"type": "string", "enum": fieldNames},
						"value":          map[string]any{"anyOf": valueUnion},
						"reason":         map[string]any{"type": "string"},
						"cited_evidence": stringArraySchema(),
					},
				},
			},
			"reasons":        stringArraySchema(),
			"doubt":          map[string]any{"type": "number"},
			"cited_evidence": stringArraySchema(),
		},
	}
}

func fieldValueSchema(field model.AnswerField) map[string]any {
	schema := map[string]any{}
	if field.Description != "" {
		schema["description"] = field.Description
	}
	switch strings.ToLower(strings.TrimSpace(field.Type)) {
	case "number":
		schema["type"] = "number"
		if field.Min != nil {
			schema["minimum"] = *field.Min
		}
		if field.Max != nil {
			schema["maximum"] = *field.Max
		}
	case "boolean":
		schema["type"] = "boolean"
	case "enum":
		schema["type"] = "string"
		schema["enum"] = toAny(field.Enum)
	case "list", "array":
		schema["type"] = "array"
		schema["items"] = map[string]any{"type": "string"}
		if len(field.Enum) > 0 {
			schema["items"] = map[string]any{"type": "string", "enum": toAny(field.Enum)}
		}
	default:
		schema["type"] = "string"
		if len(field.Enum) > 0 {
			schema["enum"] = toAny(field.Enum)
		}
		if field.Pattern != "" {
			schema["pattern"] = field.Pattern
		}
	}
	return schema
}

func nullableSchema(schema map[string]any) map[string]any {
	return map[string]any{
		"anyOf": []any{schema, map[string]any{"type": "null"}},
	}
}

func withCannotAnswer(allowed []string) []string {
	out := make([]string, 0, len(allowed)+1)
	seen := map[string]bool{}
	for _, item := range allowed {
		item = strings.TrimSpace(item)
		if item == "" || seen[item] {
			continue
		}
		seen[item] = true
		out = append(out, item)
	}
	if !seen["cannot_answer"] {
		out = append(out, "cannot_answer")
	}
	return out
}

func schemaKey(schema map[string]any) string {
	return strings.TrimSpace(fmtString(schema["type"])) + "|" + strings.Join(stringSliceAny(schema["enum"]), ",")
}

func stringArraySchema() map[string]any {
	return map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
}

func fmtString(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func stringSliceAny(v any) []string {
	switch t := v.(type) {
	case []string:
		return append([]string{}, t...)
	case []any:
		out := make([]string, 0, len(t))
		for _, item := range t {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

// formatWithTools reports whether the answer format goes along with the tools.
// Gateways are left out, because they pass it to models that may not take both.
func (p *httpProvider) formatWithTools(req Request) bool {
	if len(req.Tools) == 0 || req.JSONSchema == nil || req.WebSearch {
		return false
	}
	return p.kind == "anthropic" || p.name == "openai" || p.grokReasons() || (p.kind == "gemini" && ofFamily(p.model, "gemini-3", "gemini-4"))
}

func nativeJSONSchema(req Request) map[string]any {
	if req.JSONSchema == nil {
		return nil
	}
	name := req.JSONSchemaName
	if name == "" {
		name = proposalSchemaName
	}
	return map[string]any{
		"name":   name,
		"strict": true,
		"schema": req.JSONSchema,
	}
}
