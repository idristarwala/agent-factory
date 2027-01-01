package steward

import (
	"context"
	"encoding/json"

	"github.com/idristarwala/agent-factory/internal/model"
)

// ResumeSwarmBuild continues a build that stopped before its final test.
// The new spending limit must be higher than what the build already spent,
// and that prior spend counts toward the new limit.
func (b *Builder) ResumeSwarmBuild(ctx context.Context, id, actorID string, spendingLimit float64) (model.SwarmBuild, error) {
	run, err := b.prepareResume(id, actorID, spendingLimit)
	if err != nil {
		return model.SwarmBuild{}, err
	}
	return run.finish(ctx, run.create)
}

func (b *Builder) prepareResume(id, actorID string, spendingLimit float64) (*run, error) {
	if err := b.host.RequireBuilder(actorID, "BuildSwarm"); err != nil {
		return nil, err
	}
	raw, err := b.host.Get("swarm_build", id)
	if err != nil {
		return nil, err
	}
	if raw == nil {
		return nil, b.host.Refuse("BuildSwarm", "unknown build "+id)
	}
	build, err := decode[model.SwarmBuild](raw)
	if err != nil {
		return nil, err
	}
	if build.Kind != "" && build.Kind != "build" {
		return nil, b.host.Refuse("BuildSwarm", "only a build can be resumed")
	}
	if build.Status == model.SwarmBuildReady && build.Single != nil {
		return nil, b.host.Refuse("BuildSwarm", "build "+id+" already finished")
	}
	if build.Resume == nil || len(build.Resume.Practice)+len(build.Resume.HeldOut) == 0 && build.Resume.Input == nil {
		return nil, b.host.Refuse("BuildSwarm", "build "+id+" has no saved progress to resume")
	}
	spent := build.CostUSD
	if build.Resume.SpentUSD > spent {
		spent = build.Resume.SpentUSD
	}
	if spendingLimit <= spent {
		return nil, b.host.Refuse("BuildSwarm", "the new spending limit must be higher than what this build already spent")
	}
	if err := CheckBuildSpendingLimit(spendingLimit); err != nil {
		return nil, b.host.Refuse("BuildSwarm", err.Error())
	}
	in, err := inputFromResume(build.Resume)
	if err != nil {
		return nil, b.host.Refuse("BuildSwarm", err.Error())
	}
	in.ActorID = actorID
	in.SpendingLimit = spendingLimit
	in.UnlimitedSpending = false
	in, err = buildDefaults(in)
	if err != nil {
		return nil, b.host.Refuse("BuildSwarm", err.Error())
	}
	answers, fields, err := AnswerShape(in.Cases)
	if err != nil {
		return nil, b.host.Refuse("BuildSwarm", err.Error())
	}
	practice, err := casesFromResume(build.Resume.Practice)
	if err != nil {
		return nil, err
	}
	heldOut, err := casesFromResume(build.Resume.HeldOut)
	if err != nil {
		return nil, err
	}
	if len(practice) == 0 && len(heldOut) == 0 {
		practice, heldOut = splitPastCases(in.Cases)
	}
	trial, err := casesFromResume(build.Resume.Trial)
	if err != nil {
		return nil, err
	}
	steward := b.host.StewardProvider()
	if steward.Name() == "offline" {
		return nil, b.host.Refuse("BuildSwarm", "the steward needs a model; connect a provider first")
	}
	build.Rounds = finishedRounds(build.Rounds)
	build.Status = model.SwarmBuildRunning
	build.Reason = ""
	build.Step = ""
	build.FinishedAt = ""
	build.SpendingLimit = spendingLimit
	build.Single, build.Team = nil, nil
	run := &run{
		host: b.host, steward: steward, in: in, practice: practice, heldOut: heldOut,
		unseen: build.Resume.Unseen, maySpend: in.limitUSD(), answers: answers, fields: fields,
		build: build, trial: trial, caseUSD: build.Resume.CaseUSD, feedback: build.Resume.Feedback,
		priorSpent: spent, charged: build.Resume.ChargedUSD, resuming: true,
		nextRound: nextDesignRound(build.Rounds),
	}
	if run.unseen == nil {
		run.unseen = HideCases(practice, nil, 0)
	}
	if build.Resume.BestDraft != nil {
		draft, err := draftFromResume(build.Resume.BestDraft)
		if err != nil {
			return nil, err
		}
		def, err := b.host.StewardDomain(in, draft, answers, fields)
		if err != nil {
			return nil, err
		}
		run.best, run.bestDraft = def, draft
		if build.Resume.BestShown != nil {
			run.bestScore.shown = *build.Resume.BestShown
		}
		if build.Resume.BestUnseen != nil {
			run.bestScore.unseen = *build.Resume.BestUnseen
		}
	}
	if build.DomainID != "" {
		if d, err := b.host.GetDomain(build.DomainID); err == nil {
			d.SpendingLimit = spendingLimit
			d.UnlimitedSpending = false
			if err := b.host.Save("domain", d.ID, d); err != nil {
				return nil, err
			}
			if run.charged == 0 {
				run.charged = spent
			}
		}
	}
	return run, nil
}

func (r *run) saveCheckpoint() {
	if r == nil || r.build.Kind == "improve" {
		return
	}
	if r.build.Status == model.SwarmBuildReady && r.build.Single != nil {
		r.build.Resume = nil
		return
	}
	resume := &model.SwarmBuildResume{
		Input: inputMap(r.in), Practice: caseMaps(r.practice), HeldOut: caseMaps(r.heldOut),
		Trial: caseMaps(r.trial), Unseen: append([]int{}, r.unseen...), Feedback: r.feedback,
		CaseUSD: r.caseUSD, NextRound: r.nextRound, ChargedUSD: r.charged,
	}
	if r.budget != nil {
		resume.SpentUSD = r.budget.Total()
	} else {
		resume.SpentUSD = r.build.CostUSD
	}
	if r.best != nil {
		resume.BestDraft = draftMap(r.bestDraft)
		shown, unseen := r.bestScore.shown, r.bestScore.unseen
		resume.BestShown, resume.BestUnseen = &shown, &unseen
	}
	r.build.Resume = resume
}

func finishedRounds(rounds []model.SwarmBuildRound) []model.SwarmBuildRound {
	out := make([]model.SwarmBuildRound, 0, len(rounds))
	for _, round := range rounds {
		if round.Practice == nil {
			continue
		}
		out = append(out, round)
	}
	return out
}

func nextDesignRound(rounds []model.SwarmBuildRound) int {
	next := 1
	for _, round := range rounds {
		if round.Practice != nil && round.Round >= next {
			next = round.Round + 1
		}
	}
	return next
}

func inputMap(in BuildSwarmInput) map[string]any {
	raw, _ := json.Marshal(in)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return out
}

func inputFromResume(resume *model.SwarmBuildResume) (BuildSwarmInput, error) {
	var in BuildSwarmInput
	raw, err := json.Marshal(resume.Input)
	if err != nil {
		return in, err
	}
	err = json.Unmarshal(raw, &in)
	return in, err
}

func caseMaps(cases []Case) []map[string]any {
	if len(cases) == 0 {
		return nil
	}
	out := make([]map[string]any, 0, len(cases))
	for _, item := range cases {
		raw, _ := json.Marshal(item)
		var row map[string]any
		_ = json.Unmarshal(raw, &row)
		out = append(out, row)
	}
	return out
}

func casesFromResume(rows []map[string]any) ([]Case, error) {
	if len(rows) == 0 {
		return nil, nil
	}
	raw, err := json.Marshal(rows)
	if err != nil {
		return nil, err
	}
	var cases []Case
	err = json.Unmarshal(raw, &cases)
	return cases, err
}

func draftMap(draft Draft) map[string]any {
	raw, _ := json.Marshal(draft)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return out
}

func draftFromResume(row map[string]any) (Draft, error) {
	var draft Draft
	raw, err := json.Marshal(row)
	if err != nil {
		return draft, err
	}
	err = json.Unmarshal(raw, &draft)
	return draft, err
}
