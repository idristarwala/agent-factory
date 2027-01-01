package engine

import (
	"context"
	"sort"

	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

// swarmDesign is what the steward remembers about a domain it built. Cases it
// has practiced on and cases it must not see keep their side for good.
type swarmDesign struct {
	DomainID string          `json:"domain_id"`
	Input    BuildSwarmInput `json:"input"`
	Practice []LabeledCase   `json:"practice"`
	HeldOut  []LabeledCase   `json:"held_out"`
	// Unseen are the positions in Practice the steward is not shown.
	Unseen    []int              `json:"unseen,omitempty"`
	Draft     stewardDraftDomain `json:"draft"`
	TeamKept  bool               `json:"team_kept"`
	SeenCases []string           `json:"seen_cases,omitempty"`
	// TeamRules are the rules about the team this design already answers to.
	TeamRules []string `json:"team_rules,omitempty"`
	// Checks are the past answers that were questioned. Practice and HeldOut
	// hold the answer in use, and a check keeps the one that was given.
	Checks []model.AnswerCheck `json:"checks,omitempty"`
	// WebSearchAdopted is what the adopted design set web search to. A domain that
	// differs was changed by its owner, and OwnerWebSearch keeps that choice.
	WebSearchAdopted bool  `json:"web_search_adopted,omitempty"`
	OwnerWebSearch   *bool `json:"owner_web_search,omitempty"`
	// RulesCheckedAt is how many settled cases there were at the last look for rules.
	RulesCheckedAt int    `json:"rules_checked_at,omitempty"`
	UpdatedAt      string `json:"updated_at"`
}

// ownerWebSearch is the owner's choice about web search, or nil when they left
// it to the steward. It lasts through every later improvement.
func (s swarmDesign) ownerWebSearch(d model.Domain) *bool {
	if on := d.WebSearch.Enabled; on != s.WebSearchAdopted {
		return &on
	}
	return s.OwnerWebSearch
}

// allowsWebSearch says whether a domain with this design may search the web.
func (in BuildSwarmInput) allowsWebSearch(draft stewardDraftDomain) bool {
	if in.webSearch != nil {
		return *in.webSearch
	}
	return contains(draft.Tools, toolWebSearch)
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
	if err := f.requireBuilder(actorID, "ImproveSwarm"); err != nil {
		return nil, err
	}
	steward := f.ProviderFor(providers.RoleSteward)
	if steward.Name() == "offline" {
		return nil, f.refuse("ImproveSwarm", "the steward needs a model; connect a provider first")
	}
	known, err := f.loadDesign(domainID)
	if err != nil {
		return nil, err
	}
	if known.Draft.Skill == "" {
		return nil, f.refuse("ImproveSwarm", "the steward did not build domain "+domainID)
	}
	d, err := f.getDomain(domainID)
	if err != nil {
		return nil, err
	}
	design, err := f.domainCases(domainID)
	if err != nil {
		return nil, err
	}
	rules := f.activeRules(d)
	in, err := buildDefaults(design.Input)
	if err != nil {
		return nil, f.refuse("ImproveSwarm", err.Error())
	}
	in.ActorID, in.DomainID, in.Rules = actorID, domainID, ruleStatements(rules)
	// The owner may have changed these since the build.
	in.SpendingLimit, in.UnlimitedSpending, in.Governance = d.SpendingLimit, d.UnlimitedSpending, domainGovernanceMode(d)
	in.webSearch = design.ownerWebSearch(d)
	in.Cases = append(append([]LabeledCase{}, design.Practice...), design.HeldOut...)
	answers, fields, err := answerShape(in.Cases)
	if err != nil {
		return nil, f.refuse("ImproveSwarm", err.Error())
	}
	budget, err := f.BudgetSnapshot(domainID)
	if err != nil {
		return nil, err
	}
	left := d.LimitUSD() - budget["used"]
	if left <= 0 {
		return nil, f.refuse("ImproveSwarm", "the domain has used its spending limit, so nothing is left for an improvement")
	}
	run := &stewardRun{f: f, steward: steward, in: in, practice: design.Practice, heldOut: design.HeldOut, unseen: design.Unseen, maySpend: left, answers: answers, fields: fields, bestDraft: design.Draft, seen: design.SeenCases, current: design, rules: rules, checks: design.Checks, earlier: len(design.Checks)}
	run.settleWaiting()
	run.build = model.SwarmBuild{
		ID: ids.New("build"), Kind: "improve", DomainID: domainID, Goal: in.Goal, Status: model.SwarmBuildRunning, CreatedBy: actorID, CreatedAt: f.Clock.NowISO(),
		PracticeCases: len(run.practice), HeldOutCases: len(run.heldOut), Agents: design.Draft.Agents, TeamKept: design.TeamKept, Rounds: []model.SwarmBuildRound{},
		SpendingLimit: d.SpendingLimit, UnlimitedSpending: d.UnlimitedSpending, MaxTokens: in.MaxTokens,
	}
	return run, nil
}

func (r *stewardRun) improve(ctx context.Context) error {
	draft, teamKept := r.current.Draft, r.current.TeamKept
	asked := newTeamRules(r.rules, r.current.TeamRules)
	if len(usable(r.heldOut, r.checks)) == 0 && len(asked) == 0 {
		return r.unchanged("there are too few settled cases to compare designs")
	}
	current, err := r.f.stewardDomain(r.in, draft, r.answers, r.fields)
	if err != nil {
		return err
	}
	score := r.tryOut(ctx, current, teamKept, r.in.MaxRounds+1, "Checking the current design")
	if why := r.stopWhy(ctx); why != "" {
		return r.unchanged(why + "; the current design stays in use")
	}
	all := score.all()
	if err := answered(&all); err != nil {
		return err
	}
	r.checkPractice(ctx, &score)
	if all = score.all(); all.Correct == all.Total && len(asked) == 0 {
		return r.unchanged("the current design gets every practice case right")
	}
	r.best, r.bestScore = current, score
	feedback := mistakeFeedback(draft, score)
	if len(all.Misses) > 0 {
		feedback["causes"] = r.studyMistakes(ctx, draft, score)
	}
	if created := r.f.agentsCreatedDuringRuns(r.build.DomainID, draft.Agents); len(created) > 0 {
		feedback["agents_added_during_runs"] = created
	}
	if len(asked) > 0 {
		feedback["new_rules_about_the_team"] = ruleStatements(asked)
		r.best = nil
	}
	r.design(ctx, feedback)
	if why := r.stopWhy(ctx); why != "" {
		return r.unchanged(why + "; the current design stays in use")
	}
	if r.best == nil {
		return r.unchanged(first(r.build.Reason, "no new design loaded"))
	}
	if r.best == current {
		return r.unchanged(first(r.build.Reason, "no new design did better on the practice cases"))
	}
	heldOut := usable(r.heldOut, r.checks)
	if len(heldOut) == 0 {
		r.examine(ctx)
		if why := r.unfinishedTest(ctx); why != "" {
			return r.unchanged(why + "; the current design stays in use")
		}
		return r.adopt()
	}
	if err := r.prepareFinalTest(); err != nil {
		return r.unchanged(err.Error() + "; the current design stays in use")
	}
	previous := r.f.scoreDefinition(ctx, current, r.rules, r.casesForFinalTest(), teamKept)
	r.build.TotalTokens += previous.Tokens
	if why := r.stopWhy(ctx); why != "" {
		return r.unchanged(why + "; the current design stays in use")
	}
	r.build.Previous = &previous
	if err := answered(&previous); err != nil {
		return r.unchanged(err.Error() + "; the current design stays in use")
	}
	r.build.TeamKept = false
	r.examine(ctx)
	if why := r.unfinishedTest(ctx); why != "" {
		return r.unchanged(why + "; the current design stays in use")
	}
	after := *r.build.Single
	if r.build.TeamKept {
		after = *r.build.Team
	}
	if previous.Better(after) || (!after.Better(previous) && len(asked) == 0) {
		return r.unchanged("the new design did not do better on the held-back cases")
	}
	return r.adopt()
}

func (r *stewardRun) unchanged(why string) error {
	if !r.heldOutCompared {
		r.discardHeldOutScores()
	}
	r.build.Status, r.build.Reason = model.SwarmBuildReady, "unchanged: "+why
	r.build.Agents, r.build.TeamKept = r.current.Draft.Agents, r.current.TeamKept
	r.build.AnswerChecks = append([]model.AnswerCheck{}, r.checks...)
	r.build.Reason += answersSummary(r.build)
	return r.saveChecks()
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
