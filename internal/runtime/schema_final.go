package runtime

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/santhosh-tekuri/jsonschema/v5"
)

func ProposalSchemaFor(d model.Domain) map[string]any {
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

func ValidateProposalSchema(parsed map[string]any, schema map[string]any) error {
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

func (r *Runner) FinalizeProposalTurn(c model.Case, d model.Domain, messages []model.ChatMessage, parsed map[string]any, reply string) (map[string]any, string, error) {
	schema := ProposalSchemaFor(d)
	if len(schema) == 0 {
		return parsed, reply, nil
	}
	if parsed != nil && parsed["answer_kind"] == nil && parsed["answer"] != nil {
		parsed["answer_kind"] = parsed["answer"]
	}
	if err := ValidateProposalSchema(parsed, schema); err == nil {
		return parsed, reply, nil
	} else {
		r.host.Event("schema_repair", map[string]any{"case_id": c.ID, "reason": err.Error()})
	}
	req := providers.Request{
		Purpose: "propose", Instructions: "Return only a JSON object that matches the compiled proposal schema.",
		AllowedAnswers: append([]string{}, d.AllowedAnswers...), ConfigurationID: c.ConfigurationID,
		AnswerFields: answerFieldDocs(d), Messages: toProviderMessages(repairChatToolPairing(messages)),
		MaxTokens: r.CompletionTokenBudget(d, providers.Usage{}), JSONSchema: schema, JSONSchemaName: "agent_factory_proposal",
	}
	resp, err := r.CompleteTurnWithFallback(c, d, req)
	if err != nil {
		r.host.Event("schema_refused", map[string]any{"case_id": c.ID, "reason": err.Error()})
		return parsed, reply, err
	}
	next := resp.Parsed
	if next == nil {
		next = providers.ExtractJSONObject(resp.Text)
	}
	if next != nil && next["answer_kind"] == nil && next["answer"] != nil {
		next["answer_kind"] = next["answer"]
	}
	if err := ValidateProposalSchema(next, schema); err != nil {
		r.host.Event("schema_refused", map[string]any{"case_id": c.ID, "reason": err.Error(), "text": resp.Text})
		return next, resp.Text, r.host.Refuse("Propose", "final proposal failed compiled JSON schema: "+err.Error())
	}
	return next, first(resp.Text, reply), nil
}
