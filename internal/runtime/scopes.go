package runtime

import (
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
)

func specialistOwnsAnything(spec model.SpecialistTemplate) bool {
	return len(spec.Owns) > 0 || len(spec.MustNotTouch) > 0
}

func ValidateSpecialistOwnership(specs []model.SpecialistTemplate) error {
	owned := map[string]string{}
	for _, spec := range specs {
		id := first(spec.ID, spec.Role)
		for _, key := range spec.Owns {
			key = strings.TrimSpace(key)
			if key == "" {
				continue
			}
			if prev, ok := owned[key]; ok && prev != id {
				return fmt.Errorf("overlapping ownership of %q between %s and %s", key, prev, id)
			}
			owned[key] = id
		}
		for _, key := range spec.MustNotTouch {
			key = strings.TrimSpace(key)
			if key == "" {
				continue
			}
			if owner, ok := owned[key]; ok && owner == id {
				return fmt.Errorf("specialist %s cannot own and must_not_touch %q", id, key)
			}
		}
	}
	return nil
}

func contributionKeys(answer any) []string {
	switch typed := answer.(type) {
	case map[string]any:
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		return keys
	default:
		return nil
	}
}

func (r *Runner) ValidateSpecialistContribution(c model.Case, d model.Domain, spec model.SpecialistTemplate, run model.SpecialistRun, dryRun bool) error {
	if !specialistOwnsAnything(spec) {
		return nil
	}
	keys := contributionKeys(run.Answer)
	if len(keys) == 0 && run.Answer != nil {
		// Single-value answers are in scope only when the specialist owns "answer" or has no owns list.
		if len(spec.Owns) > 0 && !contains(spec.Owns, "answer") {
			diag := fmt.Sprintf("specialist %s wrote answer outside owns %v", first(spec.ID, spec.Role), spec.Owns)
			_, _ = r.AppendBoard(c, d, first(spec.ID, spec.Role), first(spec.Role, spec.ID), model.BoardKindChallenge, diag, nil, nil, model.TokenUsage{}, dryRun)
			return r.host.Refuse("Propose", diag)
		}
	}
	owned := map[string]bool{}
	for _, key := range spec.Owns {
		owned[key] = true
	}
	protected := map[string]bool{}
	for _, key := range spec.MustNotTouch {
		protected[key] = true
	}
	var problems []string
	for _, key := range keys {
		if protected[key] {
			problems = append(problems, fmt.Sprintf("%s must_not_touch %s", first(spec.ID, spec.Role), key))
		}
		if len(owned) > 0 && !owned[key] {
			problems = append(problems, fmt.Sprintf("%s wrote out-of-scope key %s", first(spec.ID, spec.Role), key))
		}
	}
	if len(problems) == 0 {
		return nil
	}
	diag := strings.Join(problems, "; ")
	_, _ = r.AppendBoard(c, d, first(spec.ID, spec.Role), first(spec.Role, spec.ID), model.BoardKindChallenge, "ownership conflict: "+diag, nil, nil, model.TokenUsage{}, dryRun)
	r.host.Event("ownership_conflict", map[string]any{"case_id": c.ID, "specialist": first(spec.ID, spec.Role), "detail": diag})
	return r.host.Refuse("Propose", "ownership conflict: "+diag)
}

func mergeOwnedAnswers(runs []model.SpecialistRun, specs []model.SpecialistTemplate) (map[string]any, error) {
	byRole := map[string]model.SpecialistTemplate{}
	for _, spec := range specs {
		byRole[first(spec.Role, spec.ID)] = spec
		byRole[first(spec.ID, spec.Role)] = spec
	}
	merged := map[string]any{}
	owners := map[string]string{}
	scoped := false
	for _, run := range runs {
		spec := byRole[run.Role]
		if !specialistOwnsAnything(spec) {
			continue
		}
		scoped = true
		values, ok := asStructuredMap(run.Answer)
		if !ok {
			if contains(spec.Owns, "answer") {
				if prev, exists := owners["answer"]; exists {
					return nil, fmt.Errorf("overlapping write of answer by %s and %s", prev, run.Role)
				}
				merged["answer"] = run.Answer
				owners["answer"] = run.Role
			}
			continue
		}
		for key, value := range values {
			if contains(spec.MustNotTouch, key) {
				return nil, fmt.Errorf("%s must_not_touch %s", run.Role, key)
			}
			if len(spec.Owns) > 0 && !contains(spec.Owns, key) {
				return nil, fmt.Errorf("%s wrote out-of-scope key %s", run.Role, key)
			}
			if prev, exists := owners[key]; exists {
				return nil, fmt.Errorf("overlapping write of %s by %s and %s", key, prev, run.Role)
			}
			merged[key] = value
			owners[key] = run.Role
		}
	}
	if !scoped {
		return nil, nil
	}
	return merged, nil
}

func unwrapOwnedAnswer(merged map[string]any, hasFields bool) any {
	if merged == nil {
		return nil
	}
	if !hasFields && len(merged) == 1 {
		if answer, ok := merged["answer"]; ok {
			return answer
		}
	}
	return merged
}

func scopedBrief(spec model.SpecialistTemplate) string {
	var b strings.Builder
	b.WriteString("You are specialist ")
	b.WriteString(first(spec.Role, spec.ID))
	b.WriteString(". ")
	b.WriteString(spec.Prompt)
	if len(spec.Owns) > 0 {
		b.WriteString(" You own only: ")
		b.WriteString(strings.Join(spec.Owns, ", "))
		b.WriteString(".")
	}
	if len(spec.MustNotTouch) > 0 {
		b.WriteString(" You must not touch: ")
		b.WriteString(strings.Join(spec.MustNotTouch, ", "))
		b.WriteString(".")
	}
	if len(spec.DoneCriteria) > 0 {
		b.WriteString(" Done when: ")
		b.WriteString(strings.Join(spec.DoneCriteria, "; "))
		b.WriteString(".")
	}
	if spec.Reports == model.ReportsFinding {
		b.WriteString(" Use only the tools you are given. Report your finding to the coordinator.")
		return b.String()
	}
	b.WriteString(" Use only the tools you are given. Return JSON with keys answer, reasons, doubt, cited_evidence.")
	return b.String()
}

func (r *Runner) ProposalSetOwnershipConflict(proposalIDs []string) error {
	for _, proposalID := range proposalIDs {
		prop, err := r.host.GetProposal(proposalID)
		if err != nil {
			return err
		}
		c, err := r.host.GetCase(prop.CaseID)
		if err != nil {
			return err
		}
		messages, err := r.host.Store().ListBoardMessages(c.ID)
		if err != nil {
			return err
		}
		for _, msg := range messages {
			if msg.Kind == model.BoardKindChallenge && strings.Contains(strings.ToLower(msg.Body), "ownership conflict") {
				return r.host.Refuse("set", "proposal set assembly refused: "+msg.Body)
			}
		}
	}
	return nil
}
