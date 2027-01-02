package governance

import (
	"context"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
)

// ArbitrateDestructive asks the arbiter whether a destructive action may run.
func (s *Service) ArbitrateDestructive(ctx context.Context, c model.Case, d model.Domain, proposal destructiveProposal) error {
	_, err := s.tracedArbitrate(ctx, c, d, proposal)
	return err
}

// tracedArbitrate asks the arbiter inside its own review step.
func (s *Service) tracedArbitrate(ctx context.Context, c model.Case, d model.Domain, proposal destructiveProposal) (model.ArbiterReceipt, error) {
	if ctx == nil {
		ctx = s.callContext(c.ID)
	}
	ctx, span := obs.StartStep(ctx, "review.arbiter", obs.WithAttrs("agent_factory.review.role", "arbiter", "agent_factory.review.subject", proposal.Subject))
	defer span.End()
	traced := *s
	traced.arbiterSpan = span
	return traced.arbitrate(ctx, c, d, proposal)
}

// traceReceipt says what the arbiter decided and whether a model decided it.
func traceReceipt(span *obs.Span, receipt model.ArbiterReceipt) {
	span.Set("agent_factory.review.verdict", receipt.Verdict)
	span.Set("agent_factory.review.source", receipt.Source)
	span.Set("agent_factory.review.model_called", receipt.Source == "model")
	span.Set("agent_factory.review.receipt_id", receipt.ID)
	subject := "destructive_action"
	if receipt.Policy == model.ArbiterPolicyAnswer {
		subject = "answer"
	}
	obs.Score(span, "arbiter", subject, receipt.Approved, receipt.Verdict)
	if receipt.Source == "fail_closed" {
		span.Fail("review_not_run", receipt.Reason)
	}
}

// ReviewProposedAction runs the fresh-context critic when the action is costly or irreversible.
func (s *Service) ReviewProposedAction(c model.Case, d model.Domain, action model.Action, content map[string]any, toolName, plan string) (model.CriticReview, error) {
	_, span := obs.StartStep(s.callContext(c.ID), "review.critic", obs.WithAttrs("agent_factory.review.role", "critic"))
	defer span.End()
	review, err := s.reviewProposedAction(c, d, action, content, toolName, plan)
	if err != nil {
		span.FailErr(err)
		return review, err
	}
	// The critic compares the action with the recorded facts. It has no model.
	span.Set("agent_factory.review.model_called", false)
	span.Set("agent_factory.review.trigger", review.Trigger)
	span.Set("agent_factory.review.verdict", review.Decision)
	span.Set("agent_factory.review.evidence_resolved", review.VerificationOK)
	span.Set("agent_factory.review.standing_objection", review.StandingObjection)
	if review.Trigger != "" {
		obs.Score(span, "critic", "proposed_action", review.Decision == model.CriticDecisionAllow, review.Decision)
	}
	return review, nil
}

// ApproveCriticReview records a reviewer approval so a routed action may proceed.
func (s *Service) ApproveCriticReview(id, actorID string) (model.CriticReview, error) {
	known, _ := s.GetCriticReview(id)
	_, span := obs.StartStep(s.callContext(known.CaseID), "approval.resolve", obs.WithAttrs("agent_factory.approval.kind", "critic"))
	defer span.End()
	review, err := s.approveCriticReview(id, actorID)
	span.FailErr(err)
	if err == nil {
		span.Set("agent_factory.approval.decision", "approved")
	}
	return review, err
}
