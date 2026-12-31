package engine

import (
	"context"
	"fmt"
	"sort"

	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

// swarmDesign is what the steward remembers about a domain it built. Cases it
// has practiced on and cases it must not see keep their side for good.
type swarmDesign struct {
	DomainID  string             `json:"domain_id"`
	Input     BuildSwarmInput    `json:"input"`
	Practice  []LabeledCase      `json:"practice"`
	HeldOut   []LabeledCase      `json:"held_out"`
	Draft     stewardDraftDomain `json:"draft"`
	TeamKept  bool               `json:"team_kept"`
	SeenCases []string           `json:"seen_cases,omitempty"`
	UpdatedAt string             `json:"updated_at"`
}

// ImproveSwarm lets the steward change a team it built, using answers people
// have settled since. The new design replaces the old one only when it gets
// more held-back cases right.
func (f *Factory) ImproveSwarm(ctx context.Context, domainID, actorID string) (model.SwarmBuild, error) {
	run, err := f.prepareImprove(domainID, actorID)
	if err != nil {
		return model.SwarmBuild{}, err
	}
	return run.finish(ctx, run.improve)
}

// StartSwarmImprove is ImproveSwarm in the background.
func (f *Factory) StartSwarmImprove(domainID, actorID string) (model.SwarmBuild, error) {
	run, err := f.prepareImprove(domainID, actorID)
	if err != nil {
		return model.SwarmBuild{}, err
	}
	return run.start(run.improve)
}

func (f *Factory) prepareImprove(domainID, actorID string) (*stewardRun, error) {
	if actorID != "" && actorID != "local" {
		if _, err := f.requirePolicyActor(actorID, "ImproveSwarm"); err != nil {
			return nil, err
		}
	}
	if err := f.authorizeDefine(buildCaller(actorID)); err != nil {
		return nil, err
	}
	steward := f.ProviderFor(providers.RoleSteward)
	if steward.Name() == "offline" {
		return nil, f.refuse("ImproveSwarm", "the steward needs a model; connect a provider first")
	}
	raw, err := f.Store.Get("swarm_design", domainID)
	if err != nil {
		return nil, err
	}
	if raw == nil {
		return nil, f.refuse("ImproveSwarm", "the steward did not build domain "+domainID)
	}
	design, err := decode[swarmDesign](raw)
	if err != nil {
		return nil, err
	}
	settled, seen, err := f.settledCases(domainID, design.SeenCases)
	if err != nil {
		return nil, err
	}
	if len(settled) > 0 {
		// Saved before the steward sees a case, so its side holds even when this
		// run changes nothing or stops halfway.
		design.Practice, design.HeldOut = extendSplit(design.Practice, design.HeldOut, settled)
		design.SeenCases, design.UpdatedAt = seen, f.Clock.NowISO()
		if err := f.save("swarm_design", domainID, design); err != nil {
			return nil, err
		}
	}
	in := design.Input
	in.ActorID, in.DomainID = actorID, domainID
	in.Cases = append(append([]LabeledCase{}, design.Practice...), design.HeldOut...)
	answers, fields, err := answerShape(in.Cases)
	if err != nil {
		return nil, f.refuse("ImproveSwarm", err.Error())
	}
	run := &stewardRun{f: f, steward: steward, in: in, practice: design.Practice, heldOut: design.HeldOut, answers: answers, fields: fields, bestDraft: design.Draft, seen: seen, current: design}
	run.build = model.SwarmBuild{
		ID: ids.New("build"), Kind: "improve", DomainID: domainID, Goal: in.Goal, Status: model.SwarmBuildRunning, CreatedBy: actorID, CreatedAt: f.Clock.NowISO(),
		PracticeCases: len(run.practice), HeldOutCases: len(run.heldOut), Agents: design.Draft.Agents, TeamKept: design.TeamKept, Rounds: []model.SwarmBuildRound{},
	}
	return run, nil
}

func (r *stewardRun) improve(ctx context.Context) error {
	draft, teamKept := r.current.Draft, r.current.TeamKept
	if len(r.heldOut) == 0 {
		return r.unchanged("there are too few settled cases to compare designs")
	}
	current, err := r.f.stewardDomain(r.in, draft, r.answers, r.fields)
	if err != nil {
		return err
	}
	r.step(fmt.Sprintf("Checking the current design on %d settled cases", len(r.practice)))
	score := r.f.scoreDefinition(ctx, current, r.practice, teamKept)
	r.build.TotalTokens += score.Tokens
	if score.Correct == score.Total {
		return r.unchanged("the current design gets every practice case right")
	}
	r.best, r.bestScore = current, score
	feedback := mistakeFeedback(draft, score)
	if created := r.f.agentsCreatedDuringRuns(r.build.DomainID, draft.Agents); len(created) > 0 {
		feedback["agents_added_during_runs"] = created
	}
	r.design(ctx, feedback)
	if r.best == current {
		return r.unchanged("no new design did better on the practice cases")
	}
	previous := r.f.scoreDefinition(ctx, current, r.heldOut, teamKept)
	r.build.Previous, r.build.TotalTokens = &previous, r.build.TotalTokens+previous.Tokens
	r.build.TeamKept = false
	r.examine(ctx)
	after := *r.build.Single
	if r.build.TeamKept {
		after = *r.build.Team
	}
	if !after.Better(previous) {
		return r.unchanged("the new design did not do better on the held-back cases")
	}
	return r.adopt()
}

func (r *stewardRun) unchanged(why string) error {
	r.build.Status, r.build.Reason = model.SwarmBuildReady, "unchanged: "+why
	r.build.Agents, r.build.TeamKept = r.current.Draft.Agents, r.current.TeamKept
	return nil
}

// settledCases turns cases people have decided into labeled cases.
func (f *Factory) settledCases(domainID string, seen []string) ([]LabeledCase, []string, error) {
	rows, err := f.listKind("case")
	if err != nil {
		return nil, nil, err
	}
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
		facts, err := f.SnapshotFacts(c.SnapshotID)
		if err != nil {
			return nil, nil, err
		}
		item := LabeledCase{ID: c.ID, Input: c.Input, Expected: truth}
		for _, fact := range facts {
			item.Evidence = append(item.Evidence, InlineEvidence{Name: fact.Name, Status: fact.Status, Value: fact.Value, Source: fact.Source, Sensitivity: fact.Sensitivity})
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
