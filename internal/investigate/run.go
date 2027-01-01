package investigate

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/providers"
)

const maxInvestigationTurns = 8

// Result is one open investigation: findings, transcript, and budget use.
type Result struct {
	Findings   []map[string]any `json:"findings,omitempty"`
	Transcript []Call           `json:"transcript"`
	Calls      int              `json:"calls"`
	Tokens     int              `json:"tokens"`
	Audit      string           `json:"audit,omitempty"`
}

// Run asks the worker to investigate the dataset with the granted tools.
// Pack detector output is never handed to the agent as a tool result.
func (s *Session) Run(ctx context.Context, provider providers.Provider, question string, granted []string) (Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if provider == nil {
		return Result{}, fmt.Errorf("investigation needs a model")
	}
	if strings.TrimSpace(question) == "" {
		return Result{}, fmt.Errorf("question is required")
	}
	tools := grantedTools(granted)
	var transcript []Call
	messages := []providers.Message{
		{Role: "system", Content: investigationSystemPrompt(schemaOf(s.Data))},
		{Role: "user", Content: question},
	}
	var findings []map[string]any
	tokens := 0
	for turn := 0; turn < maxInvestigationTurns; turn++ {
		if err := ctx.Err(); err != nil {
			return Result{Transcript: transcript, Calls: budgetCalls(s.Budget), Tokens: tokens}, err
		}
		resp, err := provider.Complete(ctx, providers.Request{
			Purpose: "investigation", Messages: messages, Tools: tools, MaxTokens: 2000,
		})
		if err != nil {
			return Result{Transcript: transcript, Calls: budgetCalls(s.Budget), Tokens: tokens}, err
		}
		tokens += resp.Usage.TotalTokens
		if err := s.Budget.ChargeTokens(resp.Usage.TotalTokens); err != nil {
			return Result{Transcript: transcript, Calls: budgetCalls(s.Budget), Tokens: tokens, Findings: findings}, err
		}
		if len(resp.ToolCalls) == 0 {
			findings = parseFindings(resp)
			break
		}
		messages = append(messages, providers.Message{Role: "assistant", Content: resp.Text, ToolCalls: resp.ToolCalls})
		for _, call := range resp.ToolCalls {
			args := map[string]any{}
			if strings.TrimSpace(call.Function.Arguments) != "" {
				_ = json.Unmarshal([]byte(call.Function.Arguments), &args)
			}
			raw, callErr := s.Call(call.Function.Name, args)
			entry := Call{Tool: call.Function.Name, Args: args, Result: raw}
			if callErr != nil {
				entry.Error = callErr.Error()
			}
			transcript = append(transcript, entry)
			payload, _ := json.Marshal(map[string]any{"result": raw, "error": entry.Error})
			messages = append(messages, providers.Message{Role: "tool", Content: string(payload), ToolCallID: call.ID, Name: call.Function.Name})
		}
	}
	if err := AuditTranscript(transcript, nil); err != nil {
		return Result{Findings: findings, Transcript: transcript, Calls: budgetCalls(s.Budget), Tokens: tokens, Audit: err.Error()}, err
	}
	return Result{Findings: findings, Transcript: transcript, Calls: budgetCalls(s.Budget), Tokens: tokens, Audit: "passed"}, nil
}

func grantedTools(granted []string) []providers.ToolDef {
	allow := map[string]bool{ToolListTables: true}
	for _, name := range granted {
		allow[name] = true
	}
	var out []providers.ToolDef
	for _, tool := range Tools() {
		if !allow[tool.Name] {
			continue
		}
		out = append(out, providers.ToolDef{Type: "function", Function: providers.ToolFunction{Name: tool.Name, Description: tool.Description, Parameters: tool.InputSchema}})
	}
	return out
}

func investigationSystemPrompt(schema []map[string]any) string {
	raw, _ := json.Marshal(schema)
	return "You investigate a dataset. Use only the tools you were given. SQL is read-only. Scripts run in a sandbox with no network. Do not invent labels. Dataset schema: " + string(raw) + ". When finished, return JSON with key findings."
}

func parseFindings(resp providers.Response) []map[string]any {
	parsed := resp.Parsed
	if parsed == nil {
		parsed = providers.ExtractJSONObject(resp.Text)
	}
	if parsed == nil {
		return nil
	}
	raw, _ := parsed["findings"].([]any)
	var out []map[string]any
	for _, item := range raw {
		if row, ok := item.(map[string]any); ok {
			out = append(out, row)
		}
	}
	return out
}

func budgetCalls(b *Budget) int {
	if b == nil {
		return 0
	}
	return b.UsedCalls
}
