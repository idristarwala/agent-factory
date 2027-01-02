package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/governance"
	"github.com/idristarwala/agent-factory/internal/images"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/mcp"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/store"
)

func decode[T any](raw map[string]any) (T, error) { return store.Decode[T](raw) }

const (
	maxCustomerReplyRetries = MaxCustomerReplyRetries
	customerReplyFallback   = CustomerReplyFallback
)

func customerReplyFromModel(resp providers.Response) (string, []providers.ToolCall, bool) {
	return CustomerReplyFromModel(resp)
}
func customerReplyRepairMessage() model.ChatMessage { return CustomerReplyRepairMessage() }
func isBareCustomerLabel(text string) bool          { return IsBareCustomerLabel(text) }

func harnessOf(d model.Domain) model.HarnessConfig { return HarnessOf(d) }
func cachePrefix(messages []model.ChatMessage) string {
	return CachePrefix(messages)
}
func prefixHash(prefix string) string { return PrefixHash(prefix) }
func reinjectSurvival(messages []model.ChatMessage, survival map[string]any) []model.ChatMessage {
	return ReinjectSurvival(messages, survival)
}
func loopBreakMessage(hit *LoopHit) model.ChatMessage { return LoopBreakMessage(hit) }
func repairPrompt(tool, schemaErr string) string      { return RepairPrompt(tool, schemaErr) }
func wrapUpMessage(remainingSteps, remainingTokens int, remainingCost float64) model.ChatMessage {
	return WrapUpMessage(remainingSteps, remainingTokens, remainingCost)
}
func remainingBudgetMessage(remainingSteps, remainingTokens int, remainingCost float64) model.ChatMessage {
	return RemainingBudgetMessage(remainingSteps, remainingTokens, remainingCost)
}
func shouldWrapUp(steps, maxSteps, remaining int, usage model.TokenUsage, d model.Domain) bool {
	return ShouldWrapUp(steps, maxSteps, remaining, usage, d)
}

type loopHit = LoopHit
type compactionResult = CompactionResult

func stringSlice(v any) []string {
	switch t := v.(type) {
	case []string:
		return t
	case []any:
		out := make([]string, 0, len(t))
		for _, item := range t {
			out = append(out, fmt.Sprint(item))
		}
		return out
	default:
		return nil
	}
}

func asMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return map[string]any{}
}

func anySlice(v any) []any {
	switch t := v.(type) {
	case []any:
		return append([]any{}, t...)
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

func asString(v any) string {
	if v == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(v))
}

func isEmpty(v any) bool {
	if v == nil {
		return true
	}
	switch t := v.(type) {
	case string:
		return t == ""
	case []any:
		return len(t) == 0
	default:
		return false
	}
}

func truthy(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case string:
		return t != "" && t != "false" && t != "0"
	default:
		return v != nil
	}
}

func distinctCount(v any, key string) int {
	seen := map[string]bool{}
	items, _ := v.([]any)
	if items == nil {
		if typed, ok := v.([]map[string]any); ok {
			for _, item := range typed {
				seen[fmt.Sprint(item[key])] = true
			}
			return len(seen)
		}
	}
	for _, item := range items {
		if m, ok := item.(map[string]any); ok {
			seen[fmt.Sprint(m[key])] = true
		}
	}
	return len(seen)
}

func factDocs(facts []model.Evidence) []any {
	var out []any
	for _, fact := range facts {
		if fact.Sensitivity == model.SensitivitySecret {
			continue
		}
		item := map[string]any{
			"id": fact.ID, "name": fact.Name, "status": fact.Status, "value": fact.Value,
			"source": fact.Source, "observed_at": fact.ObservedAt,
		}
		if fact.Untrusted {
			item["untrusted"] = true
		}
		if fact.Truncated || fact.Warning != "" {
			item["truncated"] = fact.Truncated
			item["complete"] = fact.Complete
			item["row_count"] = fact.RowCount
			item["warning"] = fact.Warning
			item["next_cursor"] = fact.NextCursor
		}
		out = append(out, item)
	}
	return out
}

func lessonGuidance(lessons []model.Lesson) []map[string]any {
	out := make([]map[string]any, 0, len(lessons))
	for _, lesson := range lessons {
		item := map[string]any{
			"id": lesson.ID, "statement": lesson.Statement, "scope": lesson.Scope, "effect": lesson.Effect,
		}
		if when, ok := lesson.Scope["when"]; ok && when != nil {
			item["when"] = when
		} else if lesson.Statement != "" {
			item["when"] = lesson.Statement
		}
		out = append(out, item)
	}
	return out
}

func usageCostModel(d model.Domain, usage providers.Usage, fallback float64, modelID string) float64 {
	return governance.UsageCostModel(d, usage, fallback, modelID)
}

func usageFields(u providers.Usage) map[string]any {
	if u.PromptTokens == 0 && u.CompletionTokens == 0 && u.TotalTokens == 0 && u.ReasoningTokens == 0 {
		return nil
	}
	return map[string]any{
		"prompt_tokens": u.PromptTokens, "completion_tokens": u.CompletionTokens,
		"reasoning_tokens": u.ReasoningTokens, "total_tokens": u.TotalTokens,
	}
}

func domainHasFields(d model.Domain) bool { return len(d.AnswerFields) > 0 }

func domainGovernanceMode(d model.Domain) string { return governance.DomainGovernanceMode(d) }
func deferredFallback(d model.Domain) string     { return governance.DeferredFallback(d) }
func deferredTimeout(d model.Domain) time.Duration {
	return governance.DeferredTimeout(d)
}
func withRules(instructions string, applicable []model.Lesson) string {
	return governance.WithRules(instructions, applicable)
}
func hasAuthority(person model.Person, domain model.Domain, action string) bool {
	return governance.HasAuthority(person, domain, action)
}

func memoryInterfaceEnabled(d model.Domain) bool {
	return d.Memory.Enabled || d.DecisionMemory.Enabled
}

func forecastToolsEnabled(d model.Domain) bool {
	if len(d.PatternVocab.SliceKeys) > 0 || len(d.PatternVocab.Mechanisms) > 0 {
		return true
	}
	for _, task := range d.PatternVocab.Tasks {
		if strings.EqualFold(task, "forecasting") {
			return true
		}
	}
	return false
}

func liveContext() context.Context { return context.Background() }

func stampMessage(msg model.ChatMessage, source, authority string) model.ChatMessage {
	msg.Source = source
	msg.Authority = authority
	return msg
}

func providerImages(list []model.ImageEvidence) []providers.ImagePart {
	out := make([]providers.ImagePart, 0, len(list))
	for _, img := range list {
		if !images.SafeRenderURL(img.URL) {
			continue
		}
		out = append(out, providers.ImagePart{
			URL: img.URL, MIME: img.MIME, Alt: first(first(img.Alt, img.Caption), first(img.Name, img.ID)),
		})
	}
	return out
}

func imageIDs(list []model.ImageEvidence) []string {
	out := make([]string, 0, len(list))
	for _, img := range list {
		if img.ID != "" {
			out = append(out, img.ID)
		}
	}
	return out
}

func retryReasonsFrom(c model.Case) []string {
	if c.Metadata == nil {
		return nil
	}
	return stringSlice(c.Metadata["check_retry_reasons"])
}

func answerFieldDocs(d model.Domain) []map[string]any {
	if len(d.AnswerFields) == 0 {
		return nil
	}
	out := make([]map[string]any, 0, len(d.AnswerFields))
	for _, field := range d.AnswerFields {
		out = append(out, map[string]any{
			"name": field.Name, "type": field.Type, "required": field.Required,
			"description": field.Description, "enum": field.Enum, "pattern": field.Pattern,
			"unordered": field.Unordered,
		})
	}
	return out
}

func proposalIncomplete(parsed map[string]any) bool {
	if parsed == nil || parsed["reasons"] == nil {
		return true
	}
	if fmt.Sprint(parsed["answer_kind"]) == "cannot_answer" || parsed["cannot_answer"] == true {
		return false
	}
	return parsed["answer"] == nil
}

func parsedAnswer(parsed map[string]any) any {
	if parsed == nil {
		return nil
	}
	if fmt.Sprint(parsed["answer_kind"]) == "cannot_answer" || parsed["cannot_answer"] == true {
		if parsed["answer"] == nil || fmt.Sprint(parsed["answer"]) == "" {
			return "cannot_answer"
		}
	}
	return parsed["answer"]
}

func lessonIDs(lessons []model.Lesson) []string {
	out := make([]string, 0, len(lessons))
	for _, lesson := range lessons {
		out = append(out, lesson.ID)
	}
	return out
}

func answersEqual(a, b any) bool { return learning.AnswersEqual(a, b) }

func asStructuredMap(v any) (map[string]any, bool) {
	m, ok := v.(map[string]any)
	return m, ok
}

func unique(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func jsonString(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func StreamCaseID(caseID string) string { return "cases/" + caseID }

func toolTimeout(d model.Domain, loaded LoadedDomain) time.Duration {
	seconds := d.ToolTimeoutSeconds
	if seconds <= 0 {
		seconds = loaded.ToolTimeoutSeconds
	}
	if seconds <= 0 {
		if v := strings.TrimSpace(os.Getenv("AGENT_FACTORY_TOOL_TIMEOUT")); v != "" {
			if parsed, err := time.ParseDuration(v); err == nil && parsed > 0 {
				return parsed
			}
		}
		return mcp.DefaultCallTimeout
	}
	return time.Duration(seconds * float64(time.Second))
}

func maxToolSteps(d model.Domain, loaded LoadedDomain) int {
	if d.MaxToolSteps > 0 {
		return d.MaxToolSteps
	}
	if loaded.MaxToolSteps > 0 {
		return loaded.MaxToolSteps
	}
	if v := strings.TrimSpace(os.Getenv("AGENT_FACTORY_MAX_TOOL_STEPS")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return defaultMaxToolSteps
}

func withoutEcho(result any) any {
	raw, err := json.Marshal(result)
	if err != nil {
		return result
	}
	var doc map[string]any
	if json.Unmarshal(raw, &doc) != nil {
		return result
	}
	drop := func(doc map[string]any) {
		if cutoff, ok := doc["cutoff"].(map[string]any); ok {
			delete(cutoff, "values")
		}
	}
	drop(doc)
	if inner, ok := doc["forecast"].(map[string]any); ok {
		drop(inner)
	}
	return doc
}

func citedCaseIDsFromModel(parsed map[string]any, candidates []model.MemoryCitation) []string {
	allowed := map[string]bool{}
	for _, cite := range candidates {
		allowed[cite.CaseID] = true
	}
	var out []string
	seen := map[string]bool{}
	for _, id := range stringSlice(parsed["cited_case_ids"]) {
		if !allowed[id] || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	if out == nil {
		return []string{}
	}
	return out
}

func toolSource(name string) string { return "mcp:" + name }

func taintFromWeb(c model.Case, runs []model.SpecialistRun) model.Case {
	for _, run := range runs {
		for _, trace := range run.ToolTraces {
			if trace.ToolName != toolWebSearch || trace.IsError {
				continue
			}
			c.Tainted = true
			if !contains(c.TaintSources, toolSource(toolWebSearch)) {
				c.TaintSources = append(c.TaintSources, toolSource(toolWebSearch))
			}
		}
	}
	return c
}
