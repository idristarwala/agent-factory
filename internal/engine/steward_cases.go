package engine

import (
	"sort"

	"github.com/idristarwala/agent-factory/internal/model"
)

// settledCases turns cases people have decided, and in autonomous mode cases
// with a verified outcome, into labeled cases.
func (f *Factory) settledCases(domainID string, seen []string) ([]LabeledCase, []string, error) {
	rows, err := f.listKind("case")
	if err != nil {
		return nil, nil, err
	}
	d, err := f.getDomain(domainID)
	if err != nil {
		return nil, nil, err
	}
	agentsDecide := domainGovernanceMode(d) == model.GovernanceAutonomous
	var out []LabeledCase
	for _, raw := range rows {
		c, err := decode[model.Case](raw)
		if err != nil || c.DomainID != domainID || c.SnapshotID == "" || contains(seen, c.ID) {
			continue
		}
		truth, ok := f.groundTruth(c, AssessOptions{IncludeProposed: false})
		if !ok {
			continue
		}
		_, outcomes, _ := f.lessons().OutcomeTruth(c, AssessOptions{})
		if agentsDecide && len(outcomes) == 0 && f.lessons().ReservedCase(c.ID) && !f.lessons().PersonDecided(c) {
			continue
		}
		facts, err := f.SnapshotFacts(c.SnapshotID)
		if err != nil {
			return nil, nil, err
		}
		item := LabeledCase{ID: c.ID, Input: c.Input, Metadata: c.Metadata, Expected: truth, Outcomes: outcomes}
		for _, fact := range facts {
			item.Evidence = append(item.Evidence, InlineEvidence{Name: fact.Name, Status: fact.Status, Value: fact.Value, Source: fact.Source, Sensitivity: fact.Sensitivity})
		}
		item, _ = takeImages(item)
		// The stored copies are what the answer was decided on.
		if stored := f.caseImages(c); len(stored) > 0 {
			item.Images = stored
		}
		out = append(out, item)
		seen = append(seen, c.ID)
	}
	return out, seen, nil
}

// agentsCreatedDuringRuns lists agents the coordinator added for single cases,
// most used first, so the steward can make a useful one permanent.
func (f *Factory) agentsCreatedDuringRuns(domainID string, team []model.SpecialistTemplate) []map[string]any {
	traces, err := f.ListSpecialistTraces("", domainID)
	if err != nil {
		return nil
	}
	known := map[string]bool{}
	for _, agent := range team {
		known[first(agent.Role, agent.ID)] = true
	}
	uses, prompts := map[string]int{}, map[string]string{}
	for _, trace := range traces {
		if f.readTheWeb(model.Case{ID: trace.CaseID}) {
			continue
		}
		for _, run := range trace.Runs {
			if !known[run.Role] {
				uses[run.Role]++
				prompts[run.Role] = run.Prompt
			}
		}
	}
	roles := make([]string, 0, len(uses))
	for role := range uses {
		roles = append(roles, role)
	}
	sort.Slice(roles, func(i, j int) bool {
		if uses[roles[i]] != uses[roles[j]] {
			return uses[roles[i]] > uses[roles[j]]
		}
		return roles[i] < roles[j]
	})
	var out []map[string]any
	for i, role := range roles {
		if i == 5 {
			break
		}
		out = append(out, map[string]any{"role": role, "prompt": prompts[role], "cases": uses[role]})
	}
	return out
}
