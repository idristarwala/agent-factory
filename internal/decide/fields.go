package decide

import (
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
)

func normalizeFieldDecisions(d model.Domain, prop model.Proposal, actorID, at string, in []model.FieldDecision) ([]model.FieldDecision, error) {
	if len(in) == 0 {
		return nil, nil
	}
	if !domainHasFields(d) {
		return nil, fmt.Errorf("field decisions require a multi-field domain")
	}
	proposed := fieldMapFromProposal(prop)
	seen := map[string]bool{}
	out := make([]model.FieldDecision, 0, len(in))
	for _, item := range in {
		name := strings.TrimSpace(item.Field)
		if name == "" || !declaredField(d, name) {
			return nil, fmt.Errorf("unknown field %s", name)
		}
		if seen[name] {
			return nil, fmt.Errorf("duplicate field decision for %s", name)
		}
		seen[name] = true
		verdict := canonicalFieldVerdict(item.Verdict)
		if verdict == "" {
			return nil, fmt.Errorf("field %s verdict must be accepted, corrected, or rejected", name)
		}
		dec := model.FieldDecision{
			Field: name, Verdict: verdict, ProposedValue: proposed[name],
			ReviewerID: actorID, Rationale: item.Rationale, DecidedAt: at,
		}
		if verdict == "corrected" {
			if item.CorrectedValue == nil {
				return nil, fmt.Errorf("corrected field %s needs a value", name)
			}
			for _, spec := range d.AnswerFields {
				if spec.Name == name {
					if err := validateFieldValue(spec, item.CorrectedValue); err != nil {
						return nil, err
					}
				}
			}
			dec.CorrectedValue = item.CorrectedValue
		}
		out = append(out, dec)
	}
	for _, spec := range d.AnswerFields {
		if spec.Required && !seen[spec.Name] {
			return nil, fmt.Errorf("missing field decision for %s", spec.Name)
		}
	}
	return out, nil
}

func anyFieldRejected(decisions []model.FieldDecision, d model.Domain) bool {
	rejected := map[string]bool{}
	for _, item := range decisions {
		if item.Verdict == "rejected" {
			rejected[item.Field] = true
		}
	}
	for _, spec := range d.AnswerFields {
		if spec.Required && rejected[spec.Name] {
			return true
		}
	}
	return len(rejected) > 0 && len(decisions) > 0 && allRejected(decisions)
}

func allRejected(decisions []model.FieldDecision) bool {
	if len(decisions) == 0 {
		return false
	}
	for _, item := range decisions {
		if item.Verdict != "rejected" {
			return false
		}
	}
	return true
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

func acceptAllFields(prop model.Proposal, actorID, at string) []model.FieldDecision {
	out := make([]model.FieldDecision, 0, len(prop.Fields))
	for _, field := range prop.Fields {
		out = append(out, model.FieldDecision{
			Field: field.Name, Verdict: "accepted", ProposedValue: field.Value,
			ReviewerID: actorID, DecidedAt: at, Rationale: "accepted with the proposal",
		})
	}
	return out
}
