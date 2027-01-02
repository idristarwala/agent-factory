package steward

import (
	"context"
	"fmt"

	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
)

// Design is what the steward remembers about a domain it built. A case it has
// practiced on is never held back later. A held-back case becomes practice once
// an improvement was decided on it, or once newer cases are held back instead.
type Design struct {
	DomainID string          `json:"domain_id"`
	Input    BuildSwarmInput `json:"input"`
	Practice []Case          `json:"practice"`
	HeldOut  []Case          `json:"held_out"`
	// Aside are cases that would leak on either side, see split.
	Aside []Case `json:"aside,omitempty"`
	// Retired are held-back cases of an entity split that decided an improvement.
	Retired []Case `json:"retired,omitempty"`
	// HoldoutUses says which improvement used up which held-back cases.
	HoldoutUses []learning.HoldoutUse `json:"holdout_uses,omitempty"`
	// Unseen are the positions in Practice the steward is not shown.
	Unseen    []int    `json:"unseen,omitempty"`
	Draft     Draft    `json:"draft"`
	TeamKept  bool     `json:"team_kept"`
	SeenCases []string `json:"seen_cases,omitempty"`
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

// OwnerChoice is the owner's choice about web search, or nil when they left
// it to the steward. It lasts through every later improvement.
func (s Design) OwnerChoice(d model.Domain) *bool {
	return s.ownerWebSearch(d)
}

func (s Design) ownerWebSearch(d model.Domain) *bool {
	if on := d.WebSearch.Enabled; on != s.WebSearchAdopted {
		return &on
	}
	return s.OwnerWebSearch
}

// allowsWebSearch says whether a domain with this design may search the web.
// AllowsWebSearch says whether a domain with this design may search the web.
func (in BuildSwarmInput) AllowsWebSearch(draft Draft) bool {
	return in.allowsWebSearch(draft)
}

func (in BuildSwarmInput) allowsWebSearch(draft Draft) bool {
	if in.webSearch != nil {
		return *in.webSearch
	}
	return contains(draft.Tools, toolWebSearch)
}

// ImproveSwarm lets the steward change a team it built, using answers people
// have settled since. The new design replaces the old one only when it gets
// more held-back cases right.
func (b *Builder) ImproveSwarm(ctx context.Context, domainID, actorID string) (model.SwarmBuild, error) {
	run, err := b.prepareImprove(domainID, actorID)
	if err != nil {
		return model.SwarmBuild{}, err
	}
	return run.finish(ctx, run.improve)
}

// StartSwarmImprove is ImproveSwarm in the background.
func (b *Builder) StartSwarmImprove(domainID, actorID string) (model.SwarmBuild, error) {
	run, err := b.prepareImprove(domainID, actorID)
	if err != nil {
		return model.SwarmBuild{}, err
	}
	return run.start(run.improve)
}

func (b *Builder) prepareImprove(domainID, actorID string) (*run, error) {
	if err := b.host.RequireBuilder(actorID, "ImproveSwarm"); err != nil {
		return nil, err
	}
	steward := b.host.StewardProvider()
	if steward.Name() == "offline" {
		return nil, b.host.Refuse("ImproveSwarm", "the steward needs a model; connect a provider first")
	}
	known, err := b.host.LoadDesign(domainID)
	if err != nil {
		return nil, err
	}
	if known.Draft.Skill == "" {
		return nil, b.host.Refuse("ImproveSwarm", "the steward did not build domain "+domainID)
	}
	d, err := b.host.GetDomain(domainID)
	if err != nil {
		return nil, err
	}
	design, err := b.host.DomainCases(domainID)
	if err != nil {
		return nil, err
	}
	rules := b.host.ActiveRules(d)
	in, err := buildDefaults(design.Input)
	if err != nil {
		return nil, b.host.Refuse("ImproveSwarm", err.Error())
	}
	in.ActorID, in.DomainID, in.Rules = actorID, domainID, ruleStatements(rules)
	// The owner may have changed these since the build.
	in.SpendingLimit, in.UnlimitedSpending, in.Governance = d.SpendingLimit, d.UnlimitedSpending, domainGovernanceMode(d)
	in.webSearch = design.ownerWebSearch(d)
	in.Cases = append(append([]Case{}, design.Practice...), design.HeldOut...)
	answers, fields, err := AnswerShape(in.Cases)
	if err != nil {
		return nil, b.host.Refuse("ImproveSwarm", err.Error())
	}
	budget, err := b.host.BudgetSnapshot(domainID)
	if err != nil {
		return nil, err
	}
	left := d.LimitUSD() - budget["used"]
	if left <= 0 {
		return nil, b.host.Refuse("ImproveSwarm", "the domain has used its spending limit, so nothing is left for an improvement")
	}
	run := &run{host: b.host, steward: steward, in: in, practice: design.Practice, heldOut: design.HeldOut, aside: design.Aside, unseen: design.Unseen, maySpend: left, answers: answers, fields: fields, bestDraft: design.Draft, seen: design.SeenCases, current: design, rules: rules, checks: design.Checks, earlier: len(design.Checks)}
	run.adviseOnHeldOut()
	run.settleWaiting()
	run.build = model.SwarmBuild{
		ID: ids.New("build"), Kind: "improve", DomainID: domainID, Goal: in.Goal, Status: model.SwarmBuildRunning, CreatedBy: actorID, CreatedAt: b.host.NowISO(),
		PracticeCases: len(run.practice), HeldOutCases: len(run.heldOut), Agents: design.Draft.Agents, TeamKept: design.TeamKept, Rounds: []model.SwarmBuildRound{},
		SpendingLimit: d.SpendingLimit, UnlimitedSpending: d.UnlimitedSpending, MaxTokens: in.MaxTokens,
	}
	run.noteOutcomes()
	if run.build.TrackRecord, err = b.host.OutcomeTrackRecord(domainID); err != nil {
		return nil, err
	}
	return run, nil
}

func (r *run) improve(ctx context.Context) error {
	draft, teamKept := r.current.Draft, r.current.TeamKept
	asked := newTeamRules(r.rules, r.current.TeamRules)
	if fresh := len(usable(r.heldOut, r.checks)); len(asked) > 0 {
		// A person's rule about the team decides without a comparison.
	} else if len(r.current.HoldoutUses) > 0 && fresh < minFinalTestCases {
		return r.unchanged(fmt.Sprintf("the earlier held-back cases already decided an improvement, and a new one needs %d that did not; there are %d", minFinalTestCases, fresh))
	} else if fresh == 0 {
		return r.unchanged("there are too few settled cases to compare designs")
	}
	current, err := r.host.StewardDomain(r.in, draft, r.answers, r.fields)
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
	if all = score.all(); all.Correct == all.Total && len(asked) == 0 && !disappointing(r.build.TrackRecord) {
		return r.unchanged("the current design gets every practice case right")
	}
	r.best, r.bestScore = current, score
	feedback := mistakeFeedback(draft, score)
	if len(all.Misses) > 0 {
		feedback["causes"] = r.studyMistakes(ctx, draft, score)
	}
	if created := r.host.AgentsCreatedDuringRuns(r.build.DomainID, draft.Agents); len(created) > 0 {
		feedback["agents_added_during_runs"] = created
	}
	if len(r.build.TrackRecord) > 0 {
		feedback["results_of_discovered_problems"] = trackBrief(r.build.TrackRecord)
	}
	if len(asked) > 0 {
		feedback["new_rules_about_the_team"] = ruleStatements(asked)
		r.best = nil
	}
	if all.Correct == all.Total {
		// No design can do better on practice, so the held-back cases decide.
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
	previous := r.host.ScoreDefinition(ctx, current, r.rules, r.casesForFinalTest(), teamKept)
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

func (r *run) unchanged(why string) error {
	if !r.heldOutCompared {
		r.discardHeldOutScores()
	}
	r.build.Status, r.build.Reason = model.SwarmBuildReady, "unchanged: "+why
	r.build.Agents, r.build.TeamKept = r.current.Draft.Agents, r.current.TeamKept
	r.build.AnswerChecks = append([]model.AnswerCheck{}, r.checks...)
	r.build.Reason += answersSummary(r.build)
	return r.saveFindings()
}
