package engine

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"sync"

	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func (f *Factory) rolePrompt(domainID, role string) string {
	loaded := f.loadedDomain(domainID)
	if loaded.RolePrompts == nil {
		return ""
	}
	if text := strings.TrimSpace(loaded.RolePrompts[role]); text != "" {
		return text
	}
	if role == "arbiter" {
		return strings.TrimSpace(loaded.RolePrompts["verifier"])
	}
	return ""
}

func (f *Factory) withRolePrompt(domainID, role, instructions string) string {
	if prompt := f.rolePrompt(domainID, role); prompt != "" {
		if strings.TrimSpace(instructions) == "" {
			return prompt
		}
		return strings.TrimSpace(instructions) + "\n" + prompt
	}
	return instructions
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

func (f *Factory) candidateLessons(ctx context.Context, cfg model.Configuration, caseID string) []model.Lesson {
	var candidates []model.Lesson
	seen := map[string]bool{}
	for _, id := range cfg.ActiveLessonIDs {
		lesson, err := f.getLesson(id)
		if err != nil || lesson.State != model.LessonActive {
			continue
		}
		candidates = append(candidates, lesson)
		seen[lesson.ID] = true
	}
	all, _ := f.Store.Find("lesson", "state", string(model.LessonOnTrial))
	for _, raw := range all {
		lesson, err := decode[model.Lesson](raw)
		if err != nil || seen[lesson.ID] {
			continue
		}
		if contains(lesson.TrialCaseIDs, caseID) {
			candidates = append(candidates, lesson)
			seen[lesson.ID] = true
		}
	}
	return f.filterLessonsAsOf(ctx, candidates)
}

func (f *Factory) applicableLessons(ctx context.Context, cfg model.Configuration, caseID string, facts []model.Evidence) []model.Lesson {
	var out []model.Lesson
	for _, lesson := range f.candidateLessons(ctx, cfg, caseID) {
		if f.lessonApplies(lesson, caseID, facts) {
			out = append(out, lesson)
		}
	}
	return out
}

func (f *Factory) activeLessonStatements(ctx context.Context, cfg model.Configuration, caseID string, facts []model.Evidence) []string {
	var lessons []string
	for _, lesson := range f.applicableLessons(ctx, cfg, caseID, facts) {
		lessons = append(lessons, lesson.Statement)
	}
	return lessons
}

func lessonGuidance(lessons []model.Lesson) []map[string]any {
	out := make([]map[string]any, 0, len(lessons))
	for _, lesson := range lessons {
		item := map[string]any{
			"id":        lesson.ID,
			"statement": lesson.Statement,
			"scope":     lesson.Scope,
			"effect":    lesson.Effect,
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

func (f *Factory) liveWorker() bool {
	return f.ProviderFor("worker").Name() != "offline"
}

func (f *Factory) applyLessons(ctx context.Context, caseID string, cfg model.Configuration, facts []model.Evidence, answer any) (any, []string) {
	current := answer
	var applied []string
	live := f.liveWorker()
	abstain := fmt.Sprint(answer) == "cannot_answer" && incompleteEvidence(facts)
	applicable := []model.Lesson{}
	for _, lesson := range f.candidateLessons(ctx, cfg, caseID) {
		if f.lessonApplies(lesson, caseID, facts) {
			applicable = append(applicable, lesson)
		}
	}
	for _, lesson := range settleLessonOrder(applicable) {
		applied = append(applied, lesson.ID)
		if live {
			// Live LLM workers keep their own answer. Lessons are prompt guidance only.
			continue
		}
		if effect, ok := lesson.Effect["fields"]; ok && effect != nil {
			current = mergeFixedFieldEffect(current, effect)
			continue
		}
		if effect, ok := lesson.Effect["answer"]; ok && effect != nil && !learning.HasNumericAdjustment(lesson.Effect) {
			current = effect
		}
	}
	ordered := settleLessonOrder(applicable)
	current, _ = applyNumericLessonAdjustments(current, ordered, applied)
	if live && abstain {
		return "cannot_answer", applied
	}
	return current, applied
}

func incompleteEvidence(facts []model.Evidence) bool {
	for _, fact := range facts {
		if fact.Status == model.EvidenceFailed || fact.Status == model.EvidenceAbsent || fact.Status == model.EvidenceUnknown {
			return true
		}
	}
	return false
}

func contains(list []string, item string) bool {
	for _, s := range list {
		if s == item {
			return true
		}
	}
	return false
}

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

func asFloat(v any) float64 {
	switch t := v.(type) {
	case float64:
		return t
	case float32:
		return float64(t)
	case int:
		return float64(t)
	case int64:
		return float64(t)
	default:
		return 0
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

func floatMap(v any) map[string][]float64 {
	out := map[string][]float64{}
	switch t := v.(type) {
	case map[string][]float64:
		return t
	case map[string]any:
		for id, raw := range t {
			out[id] = floatSlice(raw)
		}
	}
	return out
}

func floatSlice(v any) []float64 {
	switch t := v.(type) {
	case []float64:
		return append([]float64{}, t...)
	case []any:
		out := make([]float64, 0, len(t))
		for _, item := range t {
			out = append(out, asFloat(item))
		}
		return out
	default:
		return nil
	}
}

func stringFromMap(in map[string]any, key string) string {
	if in == nil {
		return ""
	}
	v, ok := in[key]
	if !ok || v == nil {
		return ""
	}
	s, _ := v.(string)
	return s
}

func first(v, fallback string) string {
	if v == "" || v == "<nil>" {
		return fallback
	}
	return v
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

func actionAmount(content map[string]any) float64 {
	if content == nil {
		return 0
	}
	for _, key := range []string{"amount", "value", "cost"} {
		if v, ok := content[key]; ok {
			if n := asFloat(v); n != 0 {
				return n
			}
			if s, ok := v.(string); ok {
				var n float64
				_, _ = fmt.Sscanf(s, "%f", &n)
				if n != 0 {
					return n
				}
			}
		}
	}
	return 0
}

func usageCost(d model.Domain, usage providers.Usage, fallback float64) float64 {
	return usageCostModel(d, usage, fallback, "")
}

func (f *Factory) usageCostFor(d model.Domain, usage providers.Usage, fallback float64, provider providers.Provider) float64 {
	return usageCostModel(d, usage, fallback, providers.ModelOf(provider))
}

func usageCostModel(d model.Domain, usage providers.Usage, fallback float64, modelID string) float64 {
	if fee := usage.ToolUSD; fee > 0 {
		usage.ToolUSD = 0
		return fee + usageCostModel(d, usage, fallback, modelID)
	}
	total := usage.TotalTokens
	if total == 0 {
		// OpenAI completion_tokens already includes reasoning_tokens.
		total = usage.PromptTokens + usage.CompletionTokens
	}
	if total == 0 && usage.CostUSD == 0 {
		return fallback
	}
	promptRate := d.UnitCosts["prompt_token"]
	completionRate := d.UnitCosts["completion_token"]
	tokenRate := d.UnitCosts["token"]
	if promptRate == 0 && completionRate == 0 && tokenRate == 0 {
		if reported := usage.CostUSD; reported > 0 {
			rest := usage.Unpriced
			if rest.Total == 0 {
				return reported
			}
			return reported + usageCostModel(d, providers.Usage{PromptTokens: rest.Prompt, CompletionTokens: rest.Completion, TotalTokens: rest.Total, AdjustUSD: usage.AdjustUSD}, 0, modelID)
		}
		if catalogPrompt, catalogCompletion, ok := providers.TokenRatesUSD(modelID); ok {
			return math.Max(0, float64(usage.PromptTokens)*catalogPrompt+float64(usage.CompletionTokens)*catalogCompletion+usage.AdjustUSD)
		}
		warnUnpriced(modelID)
		tokenRate = 0.0001
	}
	if tokenRate > 0 && promptRate == 0 && completionRate == 0 {
		return float64(total) * tokenRate
	}
	return float64(usage.PromptTokens)*promptRate + float64(usage.CompletionTokens)*completionRate
}

var unpricedModels sync.Map

// warnUnpriced says once per model that its cost is a high placeholder.
func warnUnpriced(modelID string) {
	if modelID == "" {
		return
	}
	if _, seen := unpricedModels.LoadOrStore(modelID, true); !seen {
		slog.Warn("model has no known price, counting $100 per million tokens; set unit_costs in the domain", "model", modelID)
	}
}

func usageFields(u providers.Usage) map[string]any {
	if u.PromptTokens == 0 && u.CompletionTokens == 0 && u.TotalTokens == 0 && u.ReasoningTokens == 0 {
		return nil
	}
	return map[string]any{
		"prompt_tokens":     u.PromptTokens,
		"completion_tokens": u.CompletionTokens,
		"reasoning_tokens":  u.ReasoningTokens,
		"total_tokens":      u.TotalTokens,
	}
}
