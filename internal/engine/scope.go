package engine

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/predicate"
)

func sortStrings(keys []string) { sort.Strings(keys) }

type scopeLookup struct {
	CaseID   string
	Input    map[string]any
	Metadata map[string]any
	Facts    []model.Evidence
}

type fieldHit struct {
	found   bool
	unknown bool
	value   any
}

func (f *Factory) scopeLookup(caseID string, facts []model.Evidence) scopeLookup {
	lookup := scopeLookup{CaseID: caseID, Facts: facts}
	if caseID == "" {
		return lookup
	}
	c, err := f.getCase(caseID)
	if err != nil {
		return lookup
	}
	lookup.Input = c.Input
	lookup.Metadata = c.Metadata
	return lookup
}

func (f *Factory) lessonApplies(lesson model.Lesson, caseID string, facts []model.Evidence) bool {
	return scopeAppliesLookup(lesson.Scope, f.scopeLookup(caseID, facts)) == "applies"
}

func scopeApplies(scope map[string]any, facts []model.Evidence, caseID string) string {
	return scopeAppliesLookup(scope, scopeLookup{CaseID: caseID, Facts: facts})
}

func scopeAppliesLookup(scope map[string]any, lookup scopeLookup) string {
	if scope == nil {
		return "does_not_apply"
	}
	if composedScope(scope) {
		return composedScopeApplies(scope, lookup)
	}
	kind, _ := scope["kind"].(string)
	targetCase, _ := scope["case_id"].(string)
	if targetCase == "" && scope["case_id"] != nil {
		targetCase = fmt.Sprint(scope["case_id"])
	}
	field, _ := scope["field"].(string)

	if kind == "case" || (kind == "" && targetCase != "") {
		if targetCase == "" || lookup.CaseID == "" || targetCase != lookup.CaseID {
			return "does_not_apply"
		}
		if field == "" {
			return "applies"
		}
		return fieldScopeApplies(scope, lookup)
	}
	if kind == "all" || kind == "domain" {
		return "applies"
	}
	if kind == "field" || kind == "field_equals" || kind == "condition" || field != "" {
		if field == "" {
			return "does_not_apply"
		}
		return fieldScopeApplies(scope, lookup)
	}
	return "does_not_apply"
}

func fieldScopeApplies(scope map[string]any, lookup scopeLookup) string {
	field, _ := scope["field"].(string)
	if field == "" {
		return "does_not_apply"
	}
	kind, _ := scope["kind"].(string)
	hit := resolveField(field, lookup)
	when := conditionWhen(scope)

	if hit.unknown && !hit.found {
		return "cannot_tell"
	}

	switch {
	case kind == "condition" && (when == "missing" || when == "absent"):
		if hit.found {
			return "does_not_apply"
		}
		return "applies"
	case kind == "condition" && when == "empty":
		if !hit.found {
			return "does_not_apply"
		}
		if isEmptyScopeValue(hit.value) {
			return "applies"
		}
		return "does_not_apply"
	case kind == "condition" && (when == "present" || when == "nonempty"):
		if hit.found && !isEmptyScopeValue(hit.value) {
			return "applies"
		}
		if !hit.found {
			return "cannot_tell"
		}
		return "does_not_apply"
	}

	if !hit.found {
		return "cannot_tell"
	}

	expected, hasEquals := scope["equals"]
	needsEquals := kind == "field_equals" || (hasEquals && expected != nil)
	if kind == "field_equals" && (!hasEquals || expected == nil) {
		if _, hasValue := scope["value"]; hasValue {
			expected = scope["value"]
			hasEquals = true
			needsEquals = true
		} else {
			return "cannot_tell"
		}
	}
	if !needsEquals {
		return "applies"
	}
	if scopeValuesEqual(hit.value, expected) {
		return "applies"
	}
	return "does_not_apply"
}

func conditionWhen(scope map[string]any) string {
	for _, key := range []string{"when", "condition", "check"} {
		if v, ok := scope[key]; ok && v != nil {
			return strings.ToLower(strings.TrimSpace(fmt.Sprint(v)))
		}
	}
	return ""
}

func resolveField(field string, lookup scopeLookup) fieldHit {
	field = strings.TrimSpace(field)
	if field == "" {
		return fieldHit{}
	}
	unknown := false
	if strings.Contains(field, ".") {
		parts := strings.Split(field, ".")
		if hit := lookupObservationPath(lookup.Facts, parts); hit.found || hit.unknown {
			return hit
		}
		for _, fact := range lookup.Facts {
			if skipFact(fact) {
				continue
			}
			if fact.Status == model.EvidenceUnknown || fact.Status == model.EvidenceFailed {
				unknown = true
				continue
			}
			if fact.Status != model.EvidencePresent {
				continue
			}
			if value, ok := walkPath(fact.Value, parts); ok {
				return fieldHit{found: true, value: value}
			}
		}
		if unknown {
			return fieldHit{unknown: true}
		}
		if hit := lookupMapPath(lookup.Input, parts); hit.found {
			return hit
		}
		if hit := lookupMapPath(lookup.Metadata, parts); hit.found {
			return hit
		}
		return fieldHit{}
	}

	for _, fact := range lookup.Facts {
		if skipFact(fact) || fact.Name != field {
			continue
		}
		switch fact.Status {
		case model.EvidencePresent:
			return fieldHit{found: true, value: fact.Value}
		case model.EvidenceUnknown, model.EvidenceFailed:
			unknown = true
		case model.EvidenceAbsent:
			// The source answered that there is none, so keep looking.
		}
	}

	for _, fact := range lookup.Facts {
		if skipFact(fact) {
			continue
		}
		if fact.Status == model.EvidenceUnknown || fact.Status == model.EvidenceFailed {
			unknown = true
			continue
		}
		if fact.Status != model.EvidencePresent {
			continue
		}
		if value, ok := findNestedKey(fact.Value, field); ok {
			return fieldHit{found: true, value: value}
		}
	}
	if unknown {
		return fieldHit{unknown: true}
	}
	if hit := lookupMapField(lookup.Input, field); hit.found {
		return hit
	}
	if hit := lookupMapField(lookup.Metadata, field); hit.found {
		return hit
	}
	if strings.Contains(field, ".") {
		parts := strings.Split(field, ".")
		if hit := lookupMapPath(lookup.Input, parts); hit.found {
			return hit
		}
		if hit := lookupMapPath(lookup.Metadata, parts); hit.found {
			return hit
		}
	}
	if hit := findNestedKeyInMap(lookup.Input, field); hit.found {
		return hit
	}
	if hit := findNestedKeyInMap(lookup.Metadata, field); hit.found {
		return hit
	}
	return fieldHit{unknown: unknown}
}

func lookupObservationPath(facts []model.Evidence, parts []string) fieldHit {
	if len(parts) == 0 {
		return fieldHit{}
	}
	unknown := false
	for _, fact := range facts {
		if skipFact(fact) || fact.Name != parts[0] {
			continue
		}
		if fact.Status == model.EvidenceUnknown || fact.Status == model.EvidenceFailed {
			unknown = true
			continue
		}
		if fact.Status != model.EvidencePresent {
			continue
		}
		if len(parts) == 1 {
			return fieldHit{found: true, value: fact.Value}
		}
		if value, ok := walkPath(fact.Value, parts[1:]); ok {
			return fieldHit{found: true, value: value}
		}
		return fieldHit{}
	}
	return fieldHit{unknown: unknown}
}

func lookupMapField(m map[string]any, field string) fieldHit {
	if len(m) == 0 {
		return fieldHit{}
	}
	if strings.Contains(field, ".") {
		if value, ok := walkPath(m, strings.Split(field, ".")); ok {
			return fieldHit{found: true, value: value}
		}
		return fieldHit{}
	}
	if value, ok := m[field]; ok {
		return fieldHit{found: true, value: value}
	}
	return fieldHit{}
}

func lookupMapPath(m map[string]any, parts []string) fieldHit {
	if value, ok := walkPath(m, parts); ok {
		return fieldHit{found: true, value: value}
	}
	return fieldHit{}
}

func findNestedKeyInMap(m map[string]any, key string) fieldHit {
	if value, ok := findNestedKey(m, key); ok {
		return fieldHit{found: true, value: value}
	}
	return fieldHit{}
}

func skipFact(fact model.Evidence) bool {
	return fact.Sensitivity == model.SensitivitySecret || fact.Removed
}

func composedScope(scope map[string]any) bool {
	if scope == nil {
		return false
	}
	for _, key := range []string{"all", "any", "not", "every", "some", "count", "distinct", "op"} {
		if _, ok := scope[key]; ok {
			return true
		}
	}
	return false
}

func composedScopeApplies(scope map[string]any, lookup scopeLookup) string {
	expr, err := predicate.Parse(scope)
	if err != nil {
		return "does_not_apply"
	}
	ctx := predicate.Context{
		Input: lookup.Input, CaseID: lookup.CaseID, Compat: true, ScopeMode: true,
		Evidence: evidenceMap(lookup.Facts), Facts: predicateFacts(lookup.Facts),
	}
	if listings, ok := ctx.Evidence["listings"]; ok {
		if items, ok := listings.([]any); ok {
			ctx.Listings = items
		}
	}
	got := predicate.Eval(expr, ctx)
	if got.Unknown {
		return "cannot_tell"
	}
	if got.OK {
		return "applies"
	}
	return "does_not_apply"
}

func evidenceMap(facts []model.Evidence) map[string]any {
	out := map[string]any{}
	for _, fact := range facts {
		if skipFact(fact) || fact.Status != model.EvidencePresent {
			continue
		}
		out[fact.Name] = fact.Value
	}
	return out
}

func predicateFacts(facts []model.Evidence) []predicate.Fact {
	out := make([]predicate.Fact, 0, len(facts))
	for _, fact := range facts {
		out = append(out, predicate.Fact{
			Name: fact.Name, Status: string(fact.Status), Value: fact.Value,
			Removed: fact.Removed, Secret: fact.Sensitivity == model.SensitivitySecret,
		})
	}
	return out
}

func parseJSONValue(v any) any {
	s, ok := v.(string)
	if !ok {
		return v
	}
	trimmed := strings.TrimSpace(s)
	if trimmed == "" || (trimmed[0] != '{' && trimmed[0] != '[') {
		return v
	}
	var parsed any
	if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
		return v
	}
	return parsed
}

func walkPath(v any, parts []string) (any, bool) {
	cur := parseJSONValue(v)
	for _, part := range parts {
		cur = parseJSONValue(cur)
		switch node := cur.(type) {
		case map[string]any:
			next, ok := node[part]
			if !ok {
				return nil, false
			}
			cur = next
		case []any:
			if idx, err := strconv.Atoi(part); err == nil {
				if idx < 0 || idx >= len(node) {
					return nil, false
				}
				cur = node[idx]
				continue
			}
			found := false
			for _, item := range node {
				if value, ok := walkPath(item, []string{part}); ok {
					cur = value
					found = true
					break
				}
			}
			if !found {
				return nil, false
			}
		default:
			return nil, false
		}
	}
	return cur, true
}

func findNestedKey(v any, key string) (any, bool) {
	v = parseJSONValue(v)
	switch node := v.(type) {
	case map[string]any:
		if value, ok := node[key]; ok {
			return value, true
		}
		keys := make([]string, 0, len(node))
		for childKey := range node {
			keys = append(keys, childKey)
		}
		sortStrings(keys)
		for _, childKey := range keys {
			if value, ok := findNestedKey(node[childKey], key); ok {
				return value, true
			}
		}
	case []any:
		for _, item := range node {
			if value, ok := findNestedKey(item, key); ok {
				return value, true
			}
		}
	}
	return nil, false
}

func isEmptyScopeValue(v any) bool {
	if v == nil {
		return true
	}
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t) == ""
	case []any:
		return len(t) == 0
	case map[string]any:
		return len(t) == 0
	default:
		return false
	}
}

func scopeValuesEqual(got, expected any) bool {
	if isEmptyScopeValue(got) && isEmptyScopeValue(expected) {
		return true
	}
	return fmt.Sprint(got) == fmt.Sprint(expected)
}
