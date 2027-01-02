package steward

import (
	"context"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
)

// startTrace starts the span of a whole build or improvement.
func (r *run) startTrace(ctx context.Context) (context.Context, *obs.Span) {
	if r.build.DomainID != "" {
		ctx = obs.WithDomain(ctx, r.build.DomainID)
	}
	return obs.Start(ctx, "steward."+r.build.Kind, obs.WithAttrs(
		"agent_factory.build.id", r.build.ID,
		"agent_factory.build.practice_cases", len(r.practice),
		"agent_factory.build.held_out_cases", len(r.heldOut),
	))
}

func (r *run) endTrace(span *obs.Span) {
	if r.build.DomainID != "" {
		span.Set("domain_id", r.build.DomainID)
	}
	span.Set("agent_factory.build.status", string(r.build.Status))
	span.Set("agent_factory.rounds", len(r.build.Rounds))
	span.Set("agent_factory.cost_usd", r.build.CostUSD)
	span.Set("gen_ai.usage.total_tokens", r.build.TotalTokens)
	span.Set("agent_factory.build.team_kept", r.build.TeamKept)
	if r.build.Status == model.SwarmBuildFailed {
		span.Fail("build_failed", r.build.Reason)
	}
	span.End()
}

// startRound ends the span of the last try and starts the next one.
func (r *run) startRound(ctx context.Context, round int) context.Context {
	r.endRound()
	return r.rounds.Next(ctx, "steward.round", obs.WithAttrs("agent_factory.round", round))
}

func (r *run) endRound() {
	span := r.rounds.Span()
	if span == nil {
		return
	}
	if n := len(r.build.Rounds); n > 0 {
		record := r.build.Rounds[n-1]
		span.Set("agent_factory.team.size", len(record.Agents))
		if record.Practice != nil {
			scoreSpan(span, "practice", *record.Practice)
		}
		if record.Error != "" {
			span.Fail("design_failed", record.Error)
		}
	}
	r.rounds.End()
}

// examine runs the final test on the cases the steward has not seen. The trace
// gets the scores and never the cases or their answers.
func (r *run) examine(ctx context.Context) {
	ctx, span := obs.Start(obs.WithoutContent(ctx), "steward.final_test", obs.WithAttrs("agent_factory.holdout_used", true))
	defer span.End()
	r.finalExam(ctx)
	span.Set("agent_factory.cases.count", len(r.scoredHeldOut))
	if r.build.Single != nil {
		scoreSpan(span, "single", *r.build.Single)
	}
	if r.build.Team != nil {
		scoreSpan(span, "team", *r.build.Team)
	}
	if r.build.Previous != nil {
		scoreSpan(span, "previous", *r.build.Previous)
	}
}

// scoreSpan records how many past cases a design answered correctly.
func scoreSpan(span *obs.Span, name string, score model.SwarmScore) {
	if score.Total == 0 {
		return
	}
	span.Set("agent_factory.score."+name+".correct", score.Correct)
	span.Set("agent_factory.score."+name+".total", score.Total)
	obs.Score(span, "past_cases", name+"_accuracy", float64(score.Correct)/float64(score.Total), "")
}
