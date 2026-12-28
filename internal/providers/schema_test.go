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
	answer, _ := props["answer"].(map[string]any)
	enum, _ := answer["enum"].([]any)
	if len(enum) != 3 || enum[0] != "complete" {
		t.Fatalf("enum=%#v", answer["enum"])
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
	if answer["additionalProperties"] != false {
		t.Fatalf("answer=%#v", answer)
	}
	fields, _ := answer["properties"].(map[string]any)
	status, _ := fields["status"].(map[string]any)
	if status["type"] != "string" {
		t.Fatalf("status=%#v", status)
	}
}

func TestAttachProposalSchema(t *testing.T) {
	req := providers.Request{AllowedAnswers: []string{"split"}}
	providers.AttachProposalSchema(&req)
	if req.JSONSchema == nil || req.JSONSchemaName == "" {
		t.Fatalf("req=%#v", req)
	}
}
