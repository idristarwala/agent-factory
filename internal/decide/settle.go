package decide

import (
	"errors"
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/checks"
	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/governance"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
)

// arbiterActor settles answers in autonomous domains. It is never the agent that
// proposed the answer.
const arbiterActor = "agent:arbiter"

var errCaseMoved = errors.New("the case changed while the arbiter was deciding")

// SettleAnswer lets the arbiter settle the open answer of a case in an autonomous
// domain. A refused answer goes back to the agents with the reason. When they run
// out of attempts the case fails, which a person can reopen. A case that the
// domain says a person must decide is left alone.
func (s *Service) SettleAnswer(caseID string) (model.Case, error) {
	for {
		c, err := s.Host.GetCase(caseID)
		if err != nil || c.ProposalID == "" || !c.Condition.Open() {
			return c, err
		}
		d, err := s.Host.GetDomain(c.DomainID)
		if err != nil {
			return c, err
		}
		if governance.DomainGovernanceMode(d) != model.GovernanceAutonomous || !s.Host.ArbiterReady(d) {
			return c, nil
		}
		prop, err := s.Host.GetProposal(c.ProposalID)
		if err != nil {
			return c, err
		}
		decided, err := s.Host.Store().Find("decision", "proposal_id", prop.ID)
		if err != nil || len(decided) > 0 {
			return c, err
		}
		if held, err := s.heldForPerson(c, d, prop); err != nil || held {
			return c, err
		}
		stored, err := s.Host.Store().Find("check", "proposal_id", prop.ID)
		if err != nil || len(stored) == 0 && len(prop.CheckResults) == 0 {
			return c, err
		}
		passed, err := s.checksPassed(prop, d, stored)
		if err != nil {
			return c, err
		}
		reason := "the answer did not pass its checks"
		var receipt model.ArbiterReceipt
		if passed {
			receipt, err = s.Host.ArbitrateAnswer(c, d, prop)
			if err != nil {
				return c, err
			}
			if !receipt.Approved && !receipt.Decided {
				if receipt.Source == "model" {
					// Work is tried again later. Until then the answer stays open.
					return c, fmt.Errorf("the arbiter could not decide: %s", receipt.Reason)
				}
				return c, nil
			}
			reason = "the arbiter refused the answer: " + receipt.Reason
		}
		// The arbiter takes a while. Someone may have asked for a person since.
		if c, err = s.Host.GetCase(caseID); err != nil || c.ProposalID != prop.ID || !c.Condition.Open() {
			return c, err
		}
		if d, err = s.Host.GetDomain(c.DomainID); err != nil || governance.DomainGovernanceMode(d) != model.GovernanceAutonomous {
			return c, err
		}
		if held, err := s.heldForPerson(c, d, prop); err != nil || held {
			return c, err
		}
		if receipt.Approved {
			return s.acceptForAgent(c, d, prop, receipt)
		}
		retried, _, err := s.retryAfterChecks(c, d, []string{reason}, checks.MaxRetries)
		if err != nil {
			return c, err
		}
		if !retried {
			s.Host.Event("answer_unsettled", map[string]any{"case_id": c.ID, "proposal_id": prop.ID, "reason": reason, "actor_id": arbiterActor})
			return s.Host.SetCondition(c, model.CaseFailed, reason)
		}
	}
}

// heldForPerson says whether someone asked that a person decides this case.
func (s *Service) heldForPerson(c model.Case, d model.Domain, prop model.Proposal) (bool, error) {
	if prop.Flagged || prop.HeldForPin || prop.ProposalSetID != "" || c.CalibrationRequired || c.Tainted && d.TaintPolicy.RequireApproval {
		return true, nil
	}
	if d.PersonRequired != nil && len(d.PersonRequired.When) > 0 && personRequiredMatches(d, c, prop, s) {
		return true, nil
	}
	if d.Arbiter.ColdVerifier && prop.ColdVerifierVerdict != "confirm" && prop.ColdVerifierVerdict != "correct" {
		return true, nil
	}
	setID, err := s.Host.Store().SetIDForProposal(prop.ID)
	if err != nil || setID != "" {
		return true, err
	}
	claim, err := s.liveClaim(c.ID)
	return claim != nil, err
}

func (s *Service) acceptForAgent(c model.Case, d model.Domain, prop model.Proposal, receipt model.ArbiterReceipt) (model.Case, error) {
	now := s.Host.Clock().NowISO()
	dec := model.Decision{
		ID: ids.New("dec"), ProposalID: prop.ID, CaseID: c.ID, ActorID: arbiterActor, ActorKind: model.DecisionByAgent,
		Verdict: "accept", Comment: receipt.Reason, DecidedAt: now, ConfirmedAnswer: prop.Answer, ArbiterReceiptID: receipt.ID,
	}
	if domainHasFields(d) {
		dec.FieldDecisions = acceptAllFields(prop, arbiterActor, now)
		dec.ConfirmedAnswer = fieldMapFromProposal(prop)
	}
	if err := s.refusePinOverwrite(c, d, dec.ConfirmedAnswer, nil, true); err != nil {
		// A person pinned another value, so a person decides.
		return c, nil
	}
	_, err := s.Host.TraceDecision(c.ID, func() (model.Decision, error) {
		return s.commitDecision(preparedDecision{prop: prop, c: c, d: d, dec: dec})
	})
	var conflict *errs.Conflict
	if err != nil && !errors.Is(err, errCaseMoved) && !errors.As(err, &conflict) && !strings.Contains(err.Error(), "already decided") {
		return c, err
	}
	return s.Host.GetCase(c.ID)
}
