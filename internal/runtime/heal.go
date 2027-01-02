package runtime

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/santhosh-tekuri/jsonschema/v5"
)

type LoopHit struct {
	Kind   string
	Count  int
	Sample string
}

// DetectLoops finds repeated identical, oscillating, or error tool-call loops.
func DetectLoops(traces []model.ToolTrace, window, repeats int) *LoopHit {
	if window <= 0 {
		window = 6
	}
	if repeats <= 0 {
		repeats = 3
	}
	if len(traces) < repeats {
		return nil
	}
	if len(traces) > window {
		traces = traces[len(traces)-window:]
	}
	if hit := errorLoop(traces, repeats); hit != nil {
		return hit
	}
	if hit := identicalLoop(traces, repeats); hit != nil {
		return hit
	}
	return oscillatingLoop(traces)
}

func traceKey(t model.ToolTrace) string {
	b, _ := json.Marshal(t.Arguments)
	return t.ToolName + "|" + string(b)
}

func identicalLoop(traces []model.ToolTrace, repeats int) *LoopHit {
	if len(traces) < repeats {
		return nil
	}
	last := traceKey(traces[len(traces)-1])
	count := 0
	for i := len(traces) - 1; i >= 0; i-- {
		if traceKey(traces[i]) != last {
			break
		}
		count++
	}
	if count >= repeats {
		return &LoopHit{Kind: "identical", Count: count, Sample: traces[len(traces)-1].ToolName}
	}
	return nil
}

func oscillatingLoop(traces []model.ToolTrace) *LoopHit {
	if len(traces) < 4 {
		return nil
	}
	a := traceKey(traces[len(traces)-4])
	b := traceKey(traces[len(traces)-3])
	c := traceKey(traces[len(traces)-2])
	d := traceKey(traces[len(traces)-1])
	if a != b && a == c && b == d {
		return &LoopHit{Kind: "oscillating", Count: 4, Sample: traces[len(traces)-1].ToolName}
	}
	return nil
}

func errorLoop(traces []model.ToolTrace, repeats int) *LoopHit {
	if len(traces) < repeats {
		return nil
	}
	count := 0
	name := traces[len(traces)-1].ToolName
	for i := len(traces) - 1; i >= 0; i-- {
		if !traces[i].IsError || traces[i].ToolName != name {
			break
		}
		count++
	}
	if count >= repeats {
		return &LoopHit{Kind: "error", Count: count, Sample: name}
	}
	return nil
}

func LoopBreakMessage(hit *LoopHit) model.ChatMessage {
	return model.ChatMessage{
		Role: "user", Name: "loop_break",
		Content: fmt.Sprintf("DetectLoops: %s loop on tool %s repeated %d times. Stop repeating this call. Choose a different tool or return the best evidence-backed answer now.", hit.Kind, hit.Sample, hit.Count),
	}
}

var trailingComma = regexp.MustCompile(`,(\s*[}\]])`)

// RepairToolArguments mechanically repairs minor JSON/schema mismatches.
func RepairToolArguments(raw string, schema map[string]any) (map[string]any, string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		raw = "{}"
	}
	repaired := raw
	args, err := decodeArgs(repaired)
	if err != nil {
		repaired = trailingComma.ReplaceAllString(repaired, "$1")
		repaired = strings.ReplaceAll(repaired, "'", `"`)
		if !strings.HasPrefix(strings.TrimSpace(repaired), "{") {
			repaired = "{" + repaired + "}"
		}
		args, err = decodeArgs(repaired)
		if err != nil {
			return nil, repaired, fmt.Errorf("malformed JSON arguments: %w", err)
		}
	}
	args = coerceSchemaTypes(args, schema)
	args = wrapMissingKeys(args, schema)
	if schemaErr := validateAgainstSchema(args, schema); schemaErr != nil {
		return args, repaired, schemaErr
	}
	out, _ := json.Marshal(args)
	return args, string(out), nil
}

func decodeArgs(raw string) (map[string]any, error) {
	var out map[string]any
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = map[string]any{}
	}
	return out, nil
}

func coerceSchemaTypes(args map[string]any, schema map[string]any) map[string]any {
	props, _ := schema["properties"].(map[string]any)
	if props == nil {
		return args
	}
	out := map[string]any{}
	for k, v := range args {
		out[k] = v
		spec, _ := props[k].(map[string]any)
		if spec == nil {
			continue
		}
		want, _ := spec["type"].(string)
		s, isString := v.(string)
		if !isString {
			continue
		}
		switch want {
		case "integer":
			if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil {
				out[k] = n
			}
		case "number":
			if n, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil {
				out[k] = n
			}
		case "boolean":
			switch strings.ToLower(strings.TrimSpace(s)) {
			case "true":
				out[k] = true
			case "false":
				out[k] = false
			}
		}
	}
	return out
}

func wrapMissingKeys(args map[string]any, schema map[string]any) map[string]any {
	required := stringList(schema["required"])
	if len(required) != 1 {
		return args
	}
	key := required[0]
	if _, ok := args[key]; ok {
		return args
	}
	props, _ := schema["properties"].(map[string]any)
	spec, _ := props[key].(map[string]any)
	if spec == nil {
		return args
	}
	if typ, _ := spec["type"].(string); typ == "object" {
		return map[string]any{key: args}
	}
	return args
}

func stringList(v any) []string {
	switch items := v.(type) {
	case []string:
		return items
	case []any:
		var out []string
		for _, item := range items {
			out = append(out, fmt.Sprint(item))
		}
		return out
	default:
		return nil
	}
}

func validateAgainstSchema(args map[string]any, schema map[string]any) error {
	if len(schema) == 0 {
		return nil
	}
	raw, err := json.Marshal(schema)
	if err != nil {
		return err
	}
	compiler := jsonschema.NewCompiler()
	if err := compiler.AddResource("schema.json", strings.NewReader(string(raw))); err != nil {
		return err
	}
	compiled, err := compiler.Compile("schema.json")
	if err != nil {
		return err
	}
	if err := compiled.Validate(args); err != nil {
		return fmt.Errorf("schema validation failed: %w", err)
	}
	return nil
}

func RepairPrompt(tool, schemaErr string) string {
	return fmt.Sprintf("RepairToolArguments: tool %s arguments failed validation: %s. Retry the same tool with valid JSON that matches the schema.", tool, schemaErr)
}

// IsModelRefusal reports safety/policy refusals, empty outputs, and reasoning exhaustion.
func IsModelRefusal(resp providers.Response, err error) bool {
	if err != nil {
		if pe, ok := err.(*providers.ProviderError); ok {
			switch pe.Kind {
			case providers.ErrAuth:
				return false
			case providers.ErrRate, providers.ErrTimeout, providers.ErrProvider, providers.ErrInvalid:
				return true
			}
		}
		return true
	}
	if resp.Failed {
		reason := strings.ToLower(resp.FailureReason)
		return strings.Contains(reason, "refus") || strings.Contains(reason, "policy") || strings.Contains(reason, "safety") || reason != ""
	}
	finish := strings.ToLower(strings.TrimSpace(resp.FinishReason))
	if finish == "content_filter" || finish == "refusal" {
		return true
	}
	if len(resp.ToolCalls) == 0 && strings.TrimSpace(resp.Text) == "" {
		return true
	}
	if resp.Usage.ReasoningTokens > 0 && strings.TrimSpace(resp.Text) == "" && len(resp.ToolCalls) == 0 {
		return true
	}
	text := strings.ToLower(strings.TrimSpace(resp.Text))
	for _, needle := range []string{
		"i can't assist", "i cannot assist", "i'm unable to", "i am unable to",
		"against my guidelines", "as an ai", "i must refuse", "cannot comply",
	} {
		if strings.Contains(text, needle) {
			return true
		}
	}
	return false
}

func WrapUpMessage(remainingSteps, remainingTokens int, remainingCost float64) model.ChatMessage {
	return model.ChatMessage{
		Role: "user", Name: "wrap_up",
		Content: fmt.Sprintf("WrapUpAtLimits: remaining tool steps=%d tokens=%d cost=%.4f. Stop gathering new facts. Synthesize the best evidence-backed proposal or answer now, citing evidence IDs you already have.", remainingSteps, remainingTokens, remainingCost),
	}
}

func RemainingBudgetMessage(remainingSteps, remainingTokens int, remainingCost float64) model.ChatMessage {
	return model.ChatMessage{
		Role: "system", Name: "remaining_budget",
		Content: fmt.Sprintf("ReportRemainingBudget: steps=%d tokens=%d cost=%.4f", remainingSteps, remainingTokens, remainingCost),
	}
}

func (r *Runner) FallbackProvider(d model.Domain) providers.Provider {
	if r.host.FallbackProvider() != nil {
		return r.host.ChargeProvider(r.host.FallbackProvider())
	}
	h := HarnessOf(d)
	if h.FallbackProvider != "" || h.FallbackModel != "" {
		return r.host.ChargeProvider(providers.FallbackFromEnv())
	}
	return r.host.ChargeProvider(providers.FallbackFromEnv())
}

func (r *Runner) CompleteTurnWithFallback(c model.Case, d model.Domain, req providers.Request) (providers.Response, error) {
	resp, err := r.host.CompleteTurnCase(c.ID, d, req)
	if !IsModelRefusal(resp, err) {
		return resp, err
	}
	fallback := r.FallbackProvider(d)
	if fallback == nil {
		return resp, err
	}
	if !r.host.CanAffordRetry(d, c, firstCost(d), resp.Usage) {
		r.host.Event("model_fallback_skipped", map[string]any{"case_id": c.ID, "reason": "budget"})
		return resp, err
	}
	r.host.Event("model_fallback", map[string]any{
		"case_id": c.ID, "from": providers.ModelOf(r.host.WorkerProvider()),
		"to": providers.ModelOf(fallback), "reason": fallbackReason(resp, err),
	})
	next, nextErr := fallback.Complete(providers.WithCallReason(r.host.CallContext(c.ID), "fallback:refusal"), req)
	body := map[string]any{"role": "worker", "provider": fallback.Name(), "model": providers.ModelOf(fallback), "purpose": "fallback"}
	r.host.Event("model_call", body)
	if resp.Usage != (providers.Usage{}) {
		next.Usage = providers.AddUsage(resp.Usage, next.Usage)
	}
	return next, nextErr
}

func firstCost(d model.Domain) float64 {
	cost := d.UnitCosts["propose"]
	if cost == 0 {
		return 1
	}
	return cost
}

func fallbackReason(resp providers.Response, err error) string {
	if err != nil {
		return err.Error()
	}
	if resp.Failed {
		return first(resp.FailureReason, "failed")
	}
	if resp.FinishReason != "" {
		return resp.FinishReason
	}
	if strings.TrimSpace(resp.Text) == "" {
		return "empty_output"
	}
	return "refusal"
}

func ShouldWrapUp(steps, maxSteps, remaining int, usage model.TokenUsage, d model.Domain) bool {
	if remaining <= 0 {
		remaining = 2
	}
	if maxSteps > remaining && steps >= maxSteps-remaining && steps < maxSteps {
		return true
	}
	if d.SpecialistPolicy.MaxTotalTokens > 0 {
		used := usage.TotalTokens
		if used == 0 {
			used = usage.PromptTokens + usage.CompletionTokens
		}
		if used >= int(float64(d.SpecialistPolicy.MaxTotalTokens)*0.85) {
			return true
		}
	}
	return false
}
