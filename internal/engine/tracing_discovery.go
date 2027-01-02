package engine

import (
	"context"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
)

// swarmRounds traces the rounds of a discovery swarm. A round in which the
// budget or the leases let no partition run still has a span that says so.
type swarmRounds struct {
	series               obs.Series
	ran, skipped, failed int
}

func (r *swarmRounds) start(ctx context.Context, round, partitions int, holdout bool) context.Context {
	r.end()
	r.ran, r.skipped, r.failed = 0, 0, 0
	return r.series.Next(ctx, "discovery.round", obs.WithAttrs(
		"agent_factory.round", round,
		"agent_factory.partitions.total", partitions,
		// Only the fact that held-back records were used is traced, never the records.
		"agent_factory.holdout_used", holdout,
	))
}

func (r *swarmRounds) note(round model.InvestigationRound, confirmed int) {
	span := r.series.Span()
	span.Set("agent_factory.findings.confirmed", confirmed)
	span.Set("agent_factory.objective_ok", round.ObjectiveOK)
	span.Set("agent_factory.critic_woke", round.CriticWoke)
	if round.CriticReason != "" {
		span.Set("agent_factory.critic_reason", round.CriticReason)
	}
	if round.ArbiterVerdict != "" {
		span.Set("agent_factory.arbiter_verdict", round.ArbiterVerdict)
	}
	if round.StopReason != "" {
		span.Set("agent_factory.stop_reason", round.StopReason)
	}
}

func (r *swarmRounds) end() {
	span := r.series.Span()
	if span == nil {
		return
	}
	span.Set("agent_factory.partitions.run", r.ran)
	span.Set("agent_factory.partitions.skipped", r.skipped)
	span.Set("agent_factory.partitions.failed", r.failed)
	r.series.End()
}

func traceInvestigation(span *obs.Span, run model.InvestigationRun) {
	span.Set("agent_factory.investigation.status", string(run.Status))
	span.Set("agent_factory.stop_reason", run.StopReason)
	span.Set("agent_factory.rounds", run.CurrentRound)
	span.Set("agent_factory.findings.confirmed", len(run.ConfirmedPatterns))
	span.Set("agent_factory.hypotheses", run.HypothesisCount)
	span.Set("agent_factory.cost_usd", run.CostUSD)
	if run.CostPerFinding > 0 {
		span.Set("agent_factory.cost_per_finding_usd", run.CostPerFinding)
	}
	if run.Status == model.InvestigationFailed {
		span.Fail("investigation_failed", run.Error)
	}
}
