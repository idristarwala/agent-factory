package decide

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/idristarwala/agent-factory/internal/checks"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/predicate"
)

func domainHasFields(d model.Domain) bool {
	return len(d.AnswerFields) > 0
}

func fieldMapFromProposal(prop model.Proposal) map[string]any {
	out := map[string]any{}
	for _, field := range prop.Fields {
		out[field.Name] = field.Value
	}
	if len(out) == 0 {
		if m, ok := prop.Answer.(map[string]any); ok {
			for k, v := range m {
				out[k] = v
			}
		}
	}
	return out
}

func parseFieldProposals(d model.Domain, parsed map[string]any, defaultCited []string) ([]model.FieldProposal, map[string]any, error) {
	byName := map[string]model.FieldProposal{}
	if raw, ok := parsed["fields"]; ok {
		for _, m := range fieldDocMaps(raw) {
			name := strings.TrimSpace(fmt.Sprint(m["name"]))
			if name == "" {
				continue
			}
			cited := stringSlice(m["cited_evidence"])
			if cited == nil {
				cited = append([]string{}, defaultCited...)
			}
			byName[name] = model.FieldProposal{
				Name: name, Value: m["value"], Reason: strings.TrimSpace(fmt.Sprint(zeroAny(m["reason"]))),
				CitedEvidence: cited,
			}
		}
	}
	if answerMap, ok := parsed["answer"].(map[string]any); ok {
		for name, value := range answerMap {
			if _, exists := byName[name]; exists {
				continue
			}
			byName[name] = model.FieldProposal{Name: name, Value: value, CitedEvidence: append([]string{}, defaultCited...)}
		}
	}
	out := make([]model.FieldProposal, 0, len(d.AnswerFields))
	values := map[string]any{}
	for _, spec := range d.AnswerFields {
		field, ok := byName[spec.Name]
		if !ok {
			if spec.Required {
				return nil, nil, fmt.Errorf("missing field %s", spec.Name)
			}
			continue
		}
		if err := validateFieldValue(spec, field.Value); err != nil {
			return nil, nil, err
		}
		if field.Reason == "" {
			field.Reason = "proposed " + spec.Name
		}
		out = append(out, field)
		values[spec.Name] = field.Value
	}
	for name := range byName {
		if !declaredField(d, name) {
			return nil, nil, fmt.Errorf("unknown field %s", name)
		}
	}
	return out, values, nil
}

func declaredField(d model.Domain, name string) bool {
	for _, spec := range d.AnswerFields {
		if spec.Name == name {
			return true
		}
	}
	return false
}

func validateFieldValue(spec model.AnswerField, value any) error {
	if spec.Required && emptyValue(value) {
		return fmt.Errorf("field %s is required", spec.Name)
	}
	if emptyValue(value) && !spec.Required {
		return nil
	}
	switch strings.ToLower(strings.TrimSpace(spec.Type)) {
	case "number":
		n, ok := numericValue(value)
		if !ok {
			return fmt.Errorf("field %s must be a number", spec.Name)
		}
		if spec.Min != nil && n < *spec.Min {
			return fmt.Errorf("field %s is below min", spec.Name)
		}
		if spec.Max != nil && n > *spec.Max {
			return fmt.Errorf("field %s is above max", spec.Name)
		}
	case "boolean":
		if _, ok := value.(bool); !ok {
			text := strings.ToLower(fmt.Sprint(value))
			if text != "true" && text != "false" {
				return fmt.Errorf("field %s must be a boolean", spec.Name)
			}
		}
	case "enum":
		got := fmt.Sprint(value)
		if !contains(spec.Enum, got) {
			return fmt.Errorf("field %s is not in the allowed set", spec.Name)
		}
	case "list", "array":
		if _, ok := value.([]any); !ok {
			if _, ok := value.([]string); !ok {
				return fmt.Errorf("field %s must be a list", spec.Name)
			}
		}
	}
	if len(spec.Enum) > 0 && spec.Type != "enum" {
		got := fmt.Sprint(value)
		if !contains(spec.Enum, got) {
			return fmt.Errorf("field %s is not in the allowed set", spec.Name)
		}
	}
	if spec.Pattern != "" {
		re, err := regexp.Compile(spec.Pattern)
		if err != nil {
			return fmt.Errorf("field %s has an invalid pattern", spec.Name)
		}
		if !re.MatchString(fmt.Sprint(value)) {
			return fmt.Errorf("field %s does not match the required pattern", spec.Name)
		}
	}
	return nil
}

func emptyValue(v any) bool {
	if v == nil {
		return true
	}
	if s, ok := v.(string); ok {
		return strings.TrimSpace(s) == ""
	}
	return false
}

func numericValue(v any) (float64, bool) {
	switch t := v.(type) {
	case float64:
		return t, true
	case float32:
		return float64(t), true
	case int:
		return float64(t), true
	case int64:
		return float64(t), true
	case json.Number:
		f, err := t.Float64()
		return f, err == nil
	default:
		var f float64
		_, err := fmt.Sscan(fmt.Sprint(v), &f)
		return f, err == nil
	}
}

func answersEqual(a, b any) bool {
	return learning.AnswersEqual(a, b)
}

func asStructuredMap(v any) (map[string]any, bool) {
	switch t := v.(type) {
	case map[string]any:
		return t, true
	default:
		return nil, false
	}
}

func scalarEqual(a, b any) bool {
	if af, aok := numericValue(a); aok {
		if bf, bok := numericValue(b); bok {
			return af == bf
		}
	}
	return fmt.Sprint(a) == fmt.Sprint(b)
}

func confirmedFieldMap(prop model.Proposal, decisions []model.FieldDecision) map[string]any {
	values := fieldMapFromProposal(prop)
	out := map[string]any{}
	for k, v := range values {
		out[k] = v
	}
	for _, dec := range decisions {
		switch canonicalFieldVerdict(dec.Verdict) {
		case "corrected":
			out[dec.Field] = dec.CorrectedValue
		case "rejected":
			delete(out, dec.Field)
		}
	}
	return out
}

func canonicalFieldVerdict(verdict string) string {
	switch strings.ToLower(strings.TrimSpace(verdict)) {
	case "accept", "accepted":
		return "accepted"
	case "correct", "corrected":
		return "corrected"
	case "reject", "rejected":
		return "rejected"
	default:
		return ""
	}
}

func checkContext(prop model.Proposal, c model.Case, facts []model.Evidence) checks.Context {
	evidence := map[string]any{}
	for _, fact := range facts {
		if fact.Status == model.EvidencePresent && fact.Sensitivity != model.SensitivitySecret {
			evidence[fact.Name] = fact.Value
		}
	}
	input := map[string]any{}
	for k, v := range c.Input {
		input[k] = v
	}
	for k, v := range c.Metadata {
		if _, exists := input[k]; !exists {
			input[k] = v
		}
	}
	predFacts := make([]predicate.Fact, 0, len(facts))
	for _, fact := range facts {
		pf := predicate.Fact{Name: fact.Name, Status: string(fact.Status), Value: fact.Value}
		if fact.Sensitivity == model.SensitivitySecret {
			// A check may ask whether a secret is there, never what it is.
			pf.Secret, pf.Value = true, nil
		}
		predFacts = append(predFacts, pf)
	}
	return checks.Context{Answer: prop.Answer, Fields: fieldMapFromProposal(prop), Input: input, Evidence: evidence, Facts: predFacts}
}

func (s *Service) applyOfflineFieldRules(d model.Domain, facts []model.Evidence, lessons []string, input map[string]any) (map[string]any, []model.FieldProposal, []any) {
	values := map[string]any{}
	for _, rule := range d.OfflineRules {
		raw, ok := rule["fields"].(map[string]any)
		if !ok {
			continue
		}
		when, _ := rule["when"].(string)
		if when == "" || when == "default" || s.offlineWhenMatches(rule, facts, lessons) {
			for k, v := range raw {
				values[k] = v
			}
			break
		}
	}
	if len(values) == 0 {
		for _, spec := range d.AnswerFields {
			if input != nil {
				if v, ok := input[spec.Name]; ok {
					values[spec.Name] = v
					continue
				}
			}
			for _, fact := range facts {
				if fact.Name == spec.Name && fact.Status == model.EvidencePresent {
					values[spec.Name] = fact.Value
				}
			}
			if _, ok := values[spec.Name]; !ok && len(spec.Enum) > 0 {
				values[spec.Name] = spec.Enum[0]
			}
		}
	}
	cited := []string{}
	for _, fact := range facts {
		if fact.Sensitivity != model.SensitivitySecret {
			cited = append(cited, fact.ID)
		}
	}
	fields := make([]model.FieldProposal, 0, len(d.AnswerFields))
	for _, spec := range d.AnswerFields {
		value, ok := values[spec.Name]
		if !ok {
			continue
		}
		fields = append(fields, model.FieldProposal{
			Name: spec.Name, Value: value, Reason: "offline rule for " + spec.Name, CitedEvidence: cited,
		})
	}
	return values, fields, []any{"offline structured fields"}
}

func (s *Service) offlineWhenMatches(rule map[string]any, facts []model.Evidence, lessons []string) bool {
	when, _ := rule["when"].(string)
	answer, reasons := s.Host.ApplyOfflineRules([]map[string]any{rule, {"when": "default", "answer": ""}}, facts, lessons, []string{"_offline_"})
	_ = reasons
	if when == "default" {
		return true
	}
	return answer != "" && answer != "_offline_"
}

func (s *Service) refreshSnapshotForRetry(c model.Case) error {
	facts, err := s.Host.SnapshotFacts(c.SnapshotID)
	if err != nil {
		return err
	}
	if len(facts) == 0 {
		_, err := s.Host.Observe(c.ID, nil)
		return err
	}
	records := make([]InlineEvidence, 0, len(facts))
	for _, fact := range facts {
		records = append(records, InlineEvidence{
			Name: fact.Name, Status: fact.Status, Value: fact.Value, Source: fact.Source,
			Sensitivity: fact.Sensitivity, Provenance: first(fact.Provenance, "retry snapshot"),
		})
	}
	_, err = s.Host.ObserveRecords(c.ID, records)
	return err
}

func zeroAny(v any) any {
	if v == nil {
		return ""
	}
	return v
}

func fieldDocMaps(raw any) []map[string]any {
	switch t := raw.(type) {
	case []map[string]any:
		return t
	case []any:
		out := make([]map[string]any, 0, len(t))
		for _, item := range t {
			if m, ok := item.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	default:
		return nil
	}
}

func annotateAdjustedReason(reason, annotation string) string {
	reason = strings.TrimSpace(reason)
	annotation = strings.TrimSpace(annotation)
	if annotation == "" {
		return reason
	}
	if reason == "" {
		return annotation
	}
	if strings.Contains(strings.ToLower(reason), strings.ToLower(annotation)) {
		return reason
	}
	return reason + "; " + annotation
}

func syncParsedFieldsWithAnswer(d model.Domain, parsed map[string]any, answer any, annotation string) {
	if parsed == nil {
		return
	}
	parsed["answer"] = answer
	values, ok := asStructuredMap(answer)
	if !ok {
		return
	}
	docs := fieldDocMaps(parsed["fields"])
	out := make([]any, 0, len(d.AnswerFields)+len(docs))
	seen := map[string]bool{}
	for _, item := range docs {
		name := strings.TrimSpace(fmt.Sprint(item["name"]))
		if name == "" || seen[name] {
			continue
		}
		copied := map[string]any{}
		for k, v := range item {
			copied[k] = v
		}
		if next, exists := values[name]; exists && !answersEqual(copied["value"], next) {
			copied["value"] = next
			copied["reason"] = annotateAdjustedReason(strings.TrimSpace(fmt.Sprint(zeroAny(copied["reason"]))), annotation)
		}
		out = append(out, copied)
		seen[name] = true
	}
	for _, spec := range d.AnswerFields {
		if seen[spec.Name] {
			continue
		}
		value, exists := values[spec.Name]
		if !exists {
			continue
		}
		cited := parsed["cited_evidence"]
		out = append(out, map[string]any{
			"name": spec.Name, "value": value, "reason": annotation, "cited_evidence": cited,
		})
		seen[spec.Name] = true
	}
	if len(out) > 0 {
		parsed["fields"] = out
	}
}

func collectCited(fields []model.FieldProposal, fallback []string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(id string) {
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		out = append(out, id)
	}
	for _, id := range fallback {
		add(id)
	}
	for _, field := range fields {
		for _, id := range field.CitedEvidence {
			add(id)
		}
	}
	return out
}

func mergeFieldEffect(current, effect any) any {
	base, _ := asStructuredMap(current)
	if base == nil {
		base = map[string]any{}
	} else {
		copied := map[string]any{}
		for k, v := range base {
			copied[k] = v
		}
		base = copied
	}
	switch t := effect.(type) {
	case map[string]any:
		for k, v := range t {
			base[k] = v
		}
	}
	return base
}

func correctionFields(values map[string]any) []any {
	out := make([]any, 0, len(values))
	for name, value := range values {
		out = append(out, map[string]any{"name": name, "value": value, "reason": "authorized human correction"})
	}
	return out
}

func fieldAnswerDocs(fields []model.FieldProposal) []map[string]any {
	out := make([]map[string]any, 0, len(fields))
	for _, field := range fields {
		out = append(out, map[string]any{
			"name": field.Name, "value": field.Value, "reason": field.Reason, "cited_evidence": field.CitedEvidence,
		})
	}
	return out
}
