package engine

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/santhosh-tekuri/jsonschema/v5"
)

func proposalSchemaFor(d model.Domain) map[string]any {
	req := providers.Request{
		AllowedAnswers: append([]string{}, d.AllowedAnswers...),
		AnswerFields:   answerFieldDocs(d),
	}
	providers.AttachProposalSchema(&req)
	return req.JSONSchema
}

func stripUnknownProposalKeys(parsed map[string]any, schema map[string]any) map[string]any {
	if parsed == nil {
		return nil
	}
	props, _ := schema["properties"].(map[string]any)
	if len(props) == 0 {
		return parsed
	}
	out := map[string]any{}
	for key, value := range parsed {
		if _, ok := props[key]; ok {
			out[key] = value
		}
	}
	return out
}

func validateProposalSchema(parsed map[string]any, schema map[string]any) error {
	if len(schema) == 0 {
		return nil
	}
	if parsed == nil {
		return fmt.Errorf("final proposal is not a JSON object")
	}
	parsed = stripUnknownProposalKeys(parsed, schema)
	raw, err := json.Marshal(schema)
	if err != nil {
		return err
	}
	compiler := jsonschema.NewCompiler()
	if err := compiler.AddResource("proposal.json", strings.NewReader(string(raw))); err != nil {
		return err
	}
	compiled, err := compiler.Compile("proposal.json")
	if err != nil {
		return err
	}
	if err := compiled.Validate(parsed); err != nil {
		return fmt.Errorf("schema validation failed: %w", err)
	}
	return nil
}

func (f *Factory) finalizeProposalTurn(c model.Case, d model.Domain, messages []model.ChatMessage, parsed map[string]any, reply string) (map[string]any, string, error) {
	schema := proposalSchemaFor(d)
	if len(schema) == 0 {
		return parsed, reply, nil
	}
	if parsed != nil && parsed["answer_kind"] == nil && parsed["answer"] != nil {
		parsed["answer_kind"] = parsed["answer"]
	}
	if err := validateProposalSchema(parsed, schema); err == nil {
		return parsed, reply, nil
	} else {
		f.event("schema_repair", map[string]any{"case_id": c.ID, "reason": err.Error()})
	}
	req := providers.Request{
		Purpose: "propose", Instructions: "Return only a JSON object that matches the compiled proposal schema.",
		AllowedAnswers: append([]string{}, d.AllowedAnswers...), ConfigurationID: c.ConfigurationID,
		AnswerFields: answerFieldDocs(d), Messages: toProviderMessages(repairChatToolPairing(messages)),
		MaxTokens: f.completionTokenBudget(d, providers.Usage{}), JSONSchema: schema, JSONSchemaName: "agent_factory_proposal",
	}
	resp, err := f.completeTurnWithFallback(c, d, req)
	if err != nil {
		f.event("schema_refused", map[string]any{"case_id": c.ID, "reason": err.Error()})
		return parsed, reply, err
	}
	next := resp.Parsed
	if next == nil {
		next = providers.ExtractJSONObject(resp.Text)
	}
	if next != nil && next["answer_kind"] == nil && next["answer"] != nil {
		next["answer_kind"] = next["answer"]
	}
	if err := validateProposalSchema(next, schema); err != nil {
		f.event("schema_refused", map[string]any{"case_id": c.ID, "reason": err.Error(), "text": resp.Text})
		return next, resp.Text, f.refuse("Propose", "final proposal failed compiled JSON schema: "+err.Error())
	}
	return next, first(resp.Text, reply), nil
}
