package engine

import (
	"fmt"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func factDocs(facts []model.Evidence) []any {
	var out []any
	for _, fact := range facts {
		if fact.Sensitivity == model.SensitivitySecret {
			continue
		}
		out = append(out, map[string]any{
			"id": fact.ID, "name": fact.Name, "status": fact.Status, "value": fact.Value,
			"source": fact.Source, "observed_at": fact.ObservedAt,
		})
	}
	return out
}

func (f *Factory) candidateLessons(cfg model.Configuration, caseID string) []model.Lesson {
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
	all, _ := f.Store.All("lesson")
	for _, raw := range all {
		lesson, err := decode[model.Lesson](raw)
		if err != nil || seen[lesson.ID] {
			continue
		}
		if lesson.State == model.LessonOnTrial && contains(lesson.TrialCaseIDs, caseID) {
			candidates = append(candidates, lesson)
			seen[lesson.ID] = true
		}
	}
	return candidates
}

func (f *Factory) applicableLessons(cfg model.Configuration, caseID string, facts []model.Evidence) []model.Lesson {
	var out []model.Lesson
	for _, lesson := range f.candidateLessons(cfg, caseID) {
		if learningScope(lesson, facts, caseID) == "applies" {
			out = append(out, lesson)
		}
	}
	return out
}

func (f *Factory) activeLessonStatements(cfg model.Configuration, caseID string, facts []model.Evidence) []string {
	var lessons []string
	for _, lesson := range f.applicableLessons(cfg, caseID, facts) {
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

func (f *Factory) applyLessons(caseID string, cfg model.Configuration, facts []model.Evidence, answer any) (any, []string) {
	current := answer
	var applied []string
	live := f.liveWorker()
	abstain := fmt.Sprint(answer) == "cannot_answer" && incompleteEvidence(facts)
	for _, lesson := range f.candidateLessons(cfg, caseID) {
		if learningScope(lesson, facts, caseID) != "applies" {
			continue
		}
		if effect, ok := lesson.Effect["answer"]; ok && effect != nil {
			if live {
				// Live LLM workers keep their own answer. Lessons are prompt guidance only.
				applied = append(applied, lesson.ID)
				continue
			}
			current = effect
			applied = append(applied, lesson.ID)
		}
	}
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

func learningScope(lesson model.Lesson, facts []model.Evidence, caseID string) string {
	return scopeApplies(lesson.Scope, facts, caseID)
}

func scopeApplies(scope map[string]any, facts []model.Evidence, caseID string) string {
	if scope == nil {
		return "does_not_apply"
	}
	kind, _ := scope["kind"].(string)
	targetCase, _ := scope["case_id"].(string)
	if targetCase == "" && scope["case_id"] != nil {
		targetCase = fmt.Sprint(scope["case_id"])
	}
	field, _ := scope["field"].(string)

	if kind == "case" || (kind == "" && targetCase != "") {
		if targetCase == "" || caseID == "" || targetCase != caseID {
			return "does_not_apply"
		}
		if field == "" {
			return "applies"
		}
		return fieldScopeApplies(scope, facts)
	}
	if kind == "all" || kind == "domain" {
		return "applies"
	}
	if kind == "field" || field != "" {
		if field == "" {
			return "does_not_apply"
		}
		return fieldScopeApplies(scope, facts)
	}
	// Empty field / unknown / unspecified scope is never a wildcard match.
	return "does_not_apply"
}

func fieldScopeApplies(scope map[string]any, facts []model.Evidence) string {
	field, _ := scope["field"].(string)
	if field == "" {
		return "does_not_apply"
	}
	var match *model.Evidence
	for i := range facts {
		if facts[i].Name == field {
			match = &facts[i]
			break
		}
	}
	if match == nil || match.Status != model.EvidencePresent {
		return "cannot_tell"
	}
	expected, has := scope["equals"]
	if !has || expected == nil {
		return "applies"
	}
	if fmt.Sprint(match.Value) == fmt.Sprint(expected) {
		return "applies"
	}
	return "does_not_apply"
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
