package learning

import (
	"fmt"
	"sort"
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
)

// DomainFieldNames returns the answer-field and evidence-source names a lesson
// may legally mention.
func DomainFieldNames(d model.Domain) []string {
	seen := map[string]bool{}
	var out []string
	add := func(name string) {
		name = strings.TrimSpace(name)
		if name == "" || seen[strings.ToLower(name)] {
			return
		}
		seen[strings.ToLower(name)] = true
		out = append(out, name)
	}
	for _, field := range d.AnswerFields {
		add(field.Name)
	}
	for _, src := range d.Sources {
		add(fmt.Sprint(src["name"]))
	}
	sort.Strings(out)
	return out
}

// UnknownLessonField returns a field named by the reading that the domain does
// not declare. An empty result means every named field is known.
func UnknownLessonField(reading Reading, fields []string) string {
	known := map[string]bool{}
	for _, name := range fields {
		known[strings.ToLower(strings.TrimSpace(name))] = true
	}
	if reading.Scope != nil {
		if field, _ := reading.Scope["field"].(string); strings.TrimSpace(field) != "" {
			if !known[strings.ToLower(strings.TrimSpace(field))] {
				return field
			}
		}
	}
	if reading.Effect != nil {
		if raw, ok := reading.Effect["fields"].(map[string]any); ok {
			for name := range raw {
				if strings.TrimSpace(name) != "" && !known[strings.ToLower(strings.TrimSpace(name))] {
					return name
				}
			}
		}
		if field, _ := reading.Effect["field"].(string); strings.TrimSpace(field) != "" {
			if !known[strings.ToLower(strings.TrimSpace(field))] {
				return field
			}
		}
	}
	return ""
}

// QuestionForUnknownField asks the speaker to name a real domain field.
func QuestionForUnknownField(field string, fields []string) string {
	if len(fields) == 0 {
		return "This lesson names field " + field + ", which is not in this domain. Which field did you mean?"
	}
	return "This lesson names field " + field + ", which is not in this domain. Which of these fields did you mean? " + strings.Join(fields, ", ")
}
