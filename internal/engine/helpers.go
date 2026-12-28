package engine

import (
	"fmt"

	"github.com/idristarwala/agent-factory/internal/model"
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

func (f *Factory) activeLessonStatements(cfg model.Configuration, caseID string) []string {
	var lessons []string
	for _, id := range cfg.ActiveLessonIDs {
		lesson, err := f.getLesson(id)
		if err == nil && lesson.State == model.LessonActive {
			lessons = append(lessons, lesson.Statement)
		}
	}
	all, _ := f.Store.All("lesson")
	for _, raw := range all {
		lesson, err := decode[model.Lesson](raw)
		if err != nil {
			continue
		}
		if lesson.State == model.LessonOnTrial && contains(lesson.TrialCaseIDs, caseID) && !contains(lessons, lesson.Statement) {
			lessons = append(lessons, lesson.Statement)
		}
	}
	return lessons
}

func (f *Factory) applyLessons(caseID string, cfg model.Configuration, facts []model.Evidence, answer any) (any, []string) {
	current := answer
	var applied []string
	var candidates []model.Lesson
	for _, id := range cfg.ActiveLessonIDs {
		if lesson, err := f.getLesson(id); err == nil {
			candidates = append(candidates, lesson)
		}
	}
	all, _ := f.Store.All("lesson")
	for _, raw := range all {
		lesson, err := decode[model.Lesson](raw)
		if err == nil && lesson.State == model.LessonOnTrial && contains(lesson.TrialCaseIDs, caseID) {
			candidates = append(candidates, lesson)
		}
	}
	live := f.ProviderFor("worker").Name() != "offline"
	abstain := fmt.Sprint(answer) == "cannot_answer" && incompleteEvidence(facts)
	for _, lesson := range candidates {
		if learningScope(lesson, facts) != "applies" {
			continue
		}
		if effect, ok := lesson.Effect["answer"]; ok && effect != nil {
			if live && (broadScope(lesson.Scope) || abstain) {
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

func broadScope(scope map[string]any) bool {
	kind, _ := scope["kind"].(string)
	return kind == "" || kind == "all" || kind == "domain" || kind == "unknown"
}

func incompleteEvidence(facts []model.Evidence) bool {
	for _, fact := range facts {
		if fact.Status == model.EvidenceFailed || fact.Status == model.EvidenceAbsent || fact.Status == model.EvidenceUnknown {
			return true
		}
	}
	return false
}

func learningScope(lesson model.Lesson, facts []model.Evidence) string {
	return scopeApplies(lesson.Scope, facts)
}

func scopeApplies(scope map[string]any, facts []model.Evidence) string {
	kind, _ := scope["kind"].(string)
	if kind == "" || kind == "all" || kind == "domain" || kind == "unknown" {
		return "applies"
	}
	field, _ := scope["field"].(string)
	if field == "" {
		return "applies"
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
	if !has || expected == nil || fmt.Sprint(match.Value) == fmt.Sprint(expected) {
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
