package investigate

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/discovery"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/providers"
)

const (
	// maxInvestigationTurns is a backstop. The call, token, and cost limits of the
	// run usually end it first.
	maxInvestigationTurns = 24
	maxAnswerTokens       = 4000
	lastTurnNotice        = "This is your last turn. Return JSON with your findings now, and call no more tools. Use an empty list if nothing stands out."
)

// Result is one open investigation: findings, transcript, and budget use.
type Result struct {
	Findings   []map[string]any `json:"findings,omitempty"`
	Transcript []Call           `json:"transcript"`
	Calls      int              `json:"calls"`
	Tokens     int              `json:"tokens"`
	CostUSD    float64          `json:"cost_usd,omitempty"`
	Audit      string           `json:"audit,omitempty"`
	Incomplete bool             `json:"incomplete,omitempty"`
	Warning    string           `json:"warning,omitempty"`
	Turns      int              `json:"turns,omitempty"`
	Answered   bool             `json:"answered,omitempty"`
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
	s.Granted = append([]string{}, granted...)
	tools := toolDefs(s.offeredTools())
	var transcript []Call
	messages := []providers.Message{
		{Role: "system", Content: discovery.WithGuidance(investigationSystemPrompt(schemaOf(s.Data)), s.Guidance)},
		{Role: "user", Content: question},
	}
	var findings []map[string]any
	tokens := 0
	cost := 0.0
	answered := false
	readable := false
	retried := false
	turns := 0
	var traced obs.Series
	defer traced.End()
	turns, begun, reached := maxInvestigationTurns, time.Now(), ""
	if s.Own.Turns > 0 {
		turns = s.Own.Turns
	}
	for turn := 0; turn < turns; turn++ {
		if err := ctx.Err(); err != nil {
			return Result{Transcript: transcript, Calls: budgetCalls(s.Budget), Tokens: tokens, CostUSD: cost}, err
		}
		if s.Own.Reached != nil {
			if reached = s.Own.Reached(tokens, cost, time.Since(begun).Seconds()); reached != "" {
				break
			}
		}
		if s.Own.Turns > 0 && turn == turns-1 && turn > 0 {
			// The last turn is for the report, or the agent's work would be lost.
			tools = nil
			messages = append(messages, providers.Message{Role: "user", Content: "This is your last turn. Do not call tools. Return JSON with the findings you have."})
		}
		ctx := traced.Next(ctx, "investigation.turn", obs.WithAttrs("agent_factory.turn", turn+1))
		if s.Budget.WouldExceedTokens(2000) {
			return Result{Transcript: transcript, Calls: budgetCalls(s.Budget), Tokens: tokens, CostUSD: cost, Findings: findings}, fmt.Errorf("investigation token budget exhausted")
		}
		if s.Spend != nil {
			if err := s.Spend.BeforeCall(2000); err != nil {
				return Result{Transcript: transcript, Calls: budgetCalls(s.Budget), Tokens: tokens, CostUSD: cost, Findings: findings}, err
			}
		}
		if turn == maxInvestigationTurns-1 {
			messages = append(messages, providers.Message{Role: "user", Content: lastTurnNotice})
		}
		resp, err := provider.Complete(ctx, providers.Request{
			Purpose: "investigation", Messages: messages, Tools: tools, MaxTokens: maxAnswerTokens,
			Temperature: s.Temperature, TemperatureSet: s.Temperature != nil, Seed: s.Seed,
		})
		if err != nil {
			return Result{Transcript: transcript, Calls: budgetCalls(s.Budget), Tokens: tokens, CostUSD: cost}, err
		}
		turns++
		tokens += resp.Usage.TotalTokens
		callCost := resp.Usage.CostUSD
		if s.Spend != nil {
			recorded, spendErr := s.Spend.AfterCall(resp.Usage.TotalTokens, callCost)
			if recorded > 0 {
				callCost = recorded
			}
			if spendErr != nil {
				cost += callCost
				return Result{Transcript: transcript, Calls: budgetCalls(s.Budget), Tokens: tokens, CostUSD: cost, Findings: findings}, spendErr
			}
		}
		cost += callCost
		if err := s.Budget.ChargeTokens(resp.Usage.TotalTokens); err != nil {
			return Result{Transcript: transcript, Calls: budgetCalls(s.Budget), Tokens: tokens, CostUSD: cost, Findings: findings}, err
		}
		if len(resp.ToolCalls) == 0 {
			parsed, ok := parseFindings(resp)
			if !ok {
				if !retried {
					retried = true
					messages = append(messages, providers.Message{Role: "assistant", Content: resp.Text})
					messages = append(messages, providers.Message{Role: "user", Content: "Return JSON with a findings list. Use an empty list if nothing stands out."})
					continue
				}
				answered = false
				break
			}
			findings = parsed
			answered = true
			readable = true
			break
		}
		messages = append(messages, providers.Message{Role: "assistant", Content: resp.Text, ToolCalls: resp.ToolCalls})
		for _, call := range resp.ToolCalls {
			args := map[string]any{}
			if strings.TrimSpace(call.Function.Arguments) != "" {
				_ = json.Unmarshal([]byte(call.Function.Arguments), &args)
			}
			raw, callErr := s.tracedCall(ctx, call.Function.Name, args)
			shown := PromptResult(raw)
			entry := Call{Tool: call.Function.Name, Args: args, Result: shown}
			if callErr != nil {
				entry.Error = callErr.Error()
			} else if got, outside := raw.(OutsideResult); outside {
				entry.Result, entry.Untrusted = got.Text, true
				if got.Failed {
					entry.Result, entry.Error = nil, got.Text
				}
			}
			transcript = append(transcript, entry)
			payload, _ := json.Marshal(forPrompt(raw, shown, entry.Error))
			messages = append(messages, providers.Message{Role: "tool", Content: string(payload), ToolCallID: call.ID, Name: call.Function.Name})
		}
	}
	hidden := []string{}
	if s.Data != nil {
		hidden = s.Data.HiddenColumns()
	}
	result := Result{Findings: findings, Transcript: transcript, Calls: budgetCalls(s.Budget), Tokens: tokens, CostUSD: cost, Turns: turns, Answered: answered && readable}
	if !answered || !readable {
		result.Incomplete = true
		result.Warning = "the investigation ended without a readable findings list"
		if reached != "" {
			result.Warning = "the agent stopped at its own limit (" + reached + ") before it reported"
		}
	}
	if hiddenNote := hiddenWarning(hidden); hiddenNote != "" {
		result.Warning = strings.TrimSpace(result.Warning + " " + hiddenNote)
	}
	if err := AuditTranscript(transcript, s.Canaries, hidden); err != nil {
		result.Audit = err.Error()
		return result, err
	}
	result.Audit = "passed"
	return result, nil
}

// offeredTools are the built-in tools the agent was granted, then its MCP tools.
func (s *Session) offeredTools() []Tool {
	allow := map[string]bool{ToolListTables: true}
	for _, name := range s.Granted {
		allow[name] = true
	}
	var out []Tool
	for _, tool := range Tools() {
		if allow[tool.Name] {
			out = append(out, tool)
		}
	}
	if s.Outside != nil {
		out = append(out, s.Outside.Tools()...)
	}
	return out
}

func toolDefs(tools []Tool) []providers.ToolDef {
	out := make([]providers.ToolDef, 0, len(tools))
	for _, tool := range tools {
		out = append(out, providers.ToolDef{Type: "function", Function: providers.ToolFunction{Name: tool.Name, Description: tool.Description, Parameters: tool.InputSchema}})
	}
	return out
}

func investigationSystemPrompt(schema []map[string]any) string {
	raw, _ := json.Marshal(schema)
	return "You investigate a dataset. Use only the tools you were given. SQL is read-only. Scripts run in a sandbox with no network. Do not invent labels. Dataset schema: " + string(raw) + ". When finished, return JSON with key findings."
}

func parseFindings(resp providers.Response) ([]map[string]any, bool) {
	parsed := resp.Parsed
	if parsed == nil {
		parsed = providers.ExtractJSONObject(resp.Text)
	}
	if parsed == nil {
		return nil, false
	}
	raw, ok := parsed["findings"].([]any)
	if !ok {
		return nil, false
	}
	var out []map[string]any
	for _, item := range raw {
		if row, ok := item.(map[string]any); ok {
			row["verified"] = false
			row["status"] = "unverified"
			out = append(out, row)
		}
	}
	return out, true
}

func budgetCalls(b *Budget) int {
	if b == nil {
		return 0
	}
	return b.Calls()
}

func hiddenWarning(hidden []string) string {
	if len(hidden) == 0 {
		return ""
	}
	return "hidden columns: " + strings.Join(hidden, ", ")
}
