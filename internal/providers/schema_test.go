package providers_test

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestCompileAllowedAnswersSchemaIsStrict(t *testing.T) {
	schema := providers.CompileProposalSchema([]string{"complete", "incomplete", "cannot_answer"}, nil)
	if schema["additionalProperties"] != false {
		t.Fatalf("schema=%#v", schema)
	}
	props, _ := schema["properties"].(map[string]any)
	kind, _ := props["answer_kind"].(map[string]any)
	enum, _ := kind["enum"].([]any)
	if len(enum) != 3 || enum[0] != "complete" {
		t.Fatalf("enum=%#v", kind["enum"])
	}
}

func TestCompileAnswerFieldsSchemaIsStrict(t *testing.T) {
	min := 0.0
	schema := providers.CompileProposalSchema(nil, []model.AnswerField{
		{Name: "status", Type: "enum", Required: true, Enum: []string{"ok", "hold"}},
		{Name: "score", Type: "number", Min: &min},
	})
	props, _ := schema["properties"].(map[string]any)
	answer, _ := props["answer"].(map[string]any)
	anyOf, _ := answer["anyOf"].([]any)
	if len(anyOf) != 2 {
		t.Fatalf("answer=%#v", answer)
	}
	obj, _ := anyOf[0].(map[string]any)
	if obj["additionalProperties"] != false {
		t.Fatalf("answer=%#v", answer)
	}
	fields, _ := obj["properties"].(map[string]any)
	status, _ := fields["status"].(map[string]any)
	if status["type"] != "string" {
		t.Fatalf("status=%#v", status)
	}
	items, _ := props["fields"].(map[string]any)
	itemSchema, _ := items["items"].(map[string]any)
	itemProps, _ := itemSchema["properties"].(map[string]any)
	value, _ := itemProps["value"].(map[string]any)
	if _, ok := value["anyOf"]; !ok {
		t.Fatalf("fields.value must be typed: %#v", value)
	}
}

func TestAttachProposalSchema(t *testing.T) {
	req := providers.Request{AllowedAnswers: []string{"split"}}
	providers.AttachProposalSchema(&req)
	if req.JSONSchema == nil || req.JSONSchemaName == "" {
		t.Fatalf("req=%#v", req)
	}
}
