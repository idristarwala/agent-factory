package decide

import (
	"database/sql"
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
)

type SetMemberInput struct {
	ItemID   string           `json:"item_id"`
	Related  []string         `json:"related"`
	Kind     string           `json:"kind"`
	Evidence []InlineEvidence `json:"evidence"`
	Input    map[string]any   `json:"input"`
	Metadata map[string]any   `json:"metadata"`
}

type CreateSetInput struct {
	DomainID    string           `json:"domain_id"`
	Title       string           `json:"title"`
	Manifest    string           `json:"manifest"`
	ProposalIDs []string         `json:"proposal_ids"`
	Members     []SetMemberInput `json:"members"`
}

func (s *Service) ListProposalSets(domainID string) ([]model.ProposalSet, error) {
	return s.Host.Store().ListProposalSets(domainID)
}

func (s *Service) ProposalSetView(setID string) (map[string]any, error) {
	set, err := s.Host.Store().GetProposalSet(setID)
	if err != nil {
		return nil, err
	}
	if set == nil {
		return nil, s.Host.Refuse("set", "unknown proposal set")
	}
	members := make([]map[string]any, 0, len(set.ProposalIDs))
	for _, proposalID := range set.ProposalIDs {
		members = append(members, s.Host.Explain(proposalID))
	}
	return map[string]any{"set": set, "members": members, "generated_by_model": false}, nil
}

func (s *Service) CreateProposalSet(in CreateSetInput) (model.ProposalSet, error) {
	d, err := s.Host.GetDomain(in.DomainID)
	if err != nil {
		return model.ProposalSet{}, err
	}
	proposalIDs := append([]string{}, in.ProposalIDs...)
	if len(in.Members) > 0 {
		for _, member := range in.Members {
			if strings.TrimSpace(member.ItemID) == "" {
				return model.ProposalSet{}, s.Host.Refuse("set", "each set member needs an item_id")
			}
			auto := false
			c, err := s.Host.AdmitCase(AdmitOptions{
				DomainID: d.ID, ItemID: member.ItemID, Related: member.Related, Kind: member.Kind,
				Evidence: member.Evidence, Input: member.Input, Metadata: member.Metadata, AutoAdvance: &auto,
				Unattended: true,
			})
			if err != nil {
				return model.ProposalSet{}, err
			}
			if c.SnapshotID == "" {
				if _, err := s.Host.Observe(c.ID, nil); err != nil {
					return model.ProposalSet{}, err
				}
			}
			prop, err := s.Host.Propose(c.ID, "")
			if err != nil {
				return model.ProposalSet{}, err
			}
			if _, err := s.Check(prop.ID, nil); err != nil {
				return model.ProposalSet{}, err
			}
			proposalIDs = append(proposalIDs, prop.ID)
		}
	}
	if len(proposalIDs) < 2 {
		return model.ProposalSet{}, s.Host.Refuse("set", "a proposal set needs at least two related proposals")
	}
	if err := s.Host.ProposalSetOwnershipConflict(proposalIDs); err != nil {
		return model.ProposalSet{}, err
	}
	set := model.ProposalSet{
		ID: ids.New("set"), DomainID: d.ID, Title: first(in.Title, "Related records"),
		State: model.SetOpen, Manifest: in.Manifest, CreatedAt: s.Host.Clock().NowISO(), Version: 1,
	}
	err = s.Host.Store().Tx(func(tx *sql.Tx) error {
		if err := s.Host.Store().PutProposalSetTx(tx, set); err != nil {
			return err
		}
		for i, proposalID := range proposalIDs {
			prop, err := s.Host.GetProposalTx(tx, proposalID)
			if err != nil {
				return err
			}
			c, err := s.Host.GetCaseTx(tx, prop.CaseID)
			if err != nil {
				return err
			}
			if c.DomainID != d.ID {
				return fmt.Errorf("proposal %s does not belong to this domain", proposalID)
			}
			existing, err := s.Host.Store().SetIDForProposalTx(tx, proposalID)
			if err != nil {
				return err
			}
			if existing != "" {
				return fmt.Errorf("proposal %s already belongs to a set", proposalID)
			}
			if err := s.Host.Store().PutProposalSetMemberTx(tx, set.ID, prop.ID, c.ID, i); err != nil {
				return err
			}
			prop.ProposalSetID = set.ID
			if err := s.Host.Store().PutTx(tx, "proposal", prop.ID, prop); err != nil {
				return err
			}
			c.ProposalSetID = set.ID
			c.UpdatedAt = s.Host.Clock().NowISO()
			if err := s.Host.Store().PutTx(tx, "case", c.ID, c); err != nil {
				return err
			}
			set.ProposalIDs = append(set.ProposalIDs, prop.ID)
			set.CaseIDs = append(set.CaseIDs, c.ID)
		}
		return s.Host.Store().PutTx(tx, "proposal_set", set.ID, set)
	})
	if err != nil {
		return model.ProposalSet{}, s.Host.Refuse("set", err.Error())
	}
	s.Host.Event("proposal_set_created", map[string]any{"set_id": set.ID, "proposal_ids": set.ProposalIDs, "domain_id": d.ID})
	return set, nil
}

func (s *Service) attachProposalToOpenSet(c model.Case, prop model.Proposal) error {
	setID := c.ProposalSetID
	if setID == "" && c.Metadata != nil {
		setID = strings.TrimSpace(fmt.Sprint(c.Metadata["proposal_set_id"]))
		if setID == "<nil>" {
			setID = ""
		}
	}
	if setID == "" {
		return nil
	}
	set, err := s.Host.Store().GetProposalSet(setID)
	if err != nil {
		return err
	}
	if set == nil {
		return s.Host.Refuse("set", "unknown proposal set")
	}
	if set.State != model.SetOpen && set.State != model.SetHeld {
		return s.Host.Refuse("set", "the proposal set is already settled")
	}
	return s.Host.Store().Tx(func(tx *sql.Tx) error {
		existing, err := s.Host.Store().SetIDForProposalTx(tx, prop.ID)
		if err != nil {
			return err
		}
		if existing == setID {
			return nil
		}
		if existing != "" {
			return fmt.Errorf("proposal %s already belongs to a set", prop.ID)
		}
		replaced := false
		position := len(set.ProposalIDs)
		oldID := ""
		for i, id := range set.ProposalIDs {
			if i < len(set.CaseIDs) && set.CaseIDs[i] == c.ID {
				oldID = id
				position = i
				replaced = true
				break
			}
		}
		if replaced {
			if err := s.Host.Store().ReplaceProposalSetMemberTx(tx, set.ID, oldID, prop.ID, c.ID, position); err != nil {
				return err
			}
			set.ProposalIDs[position] = prop.ID
		} else if err := s.Host.Store().PutProposalSetMemberTx(tx, set.ID, prop.ID, c.ID, position); err != nil {
			return err
		} else {
			set.ProposalIDs = append(set.ProposalIDs, prop.ID)
			set.CaseIDs = append(set.CaseIDs, c.ID)
		}
		prop.ProposalSetID = set.ID
		if err := s.Host.Store().PutTx(tx, "proposal", prop.ID, prop); err != nil {
			return err
		}
		c.ProposalSetID = set.ID
		if err := s.Host.Store().PutTx(tx, "case", c.ID, c); err != nil {
			return err
		}
		return s.Host.Store().PutTx(tx, "proposal_set", set.ID, set)
	})
}

func (s *Service) DecideProposalSet(setID, actorID, verdict, comment string, expectedVersion int) (model.ProposalSet, error) {
	switch verdict {
	case "accept", "reject", "hold":
	default:
		return model.ProposalSet{}, s.Host.Refuse("set", "verdict must be accept, reject, or hold")
	}
	person, err := s.Host.Person(actorID)
	if err != nil {
		return model.ProposalSet{}, err
	}
	set, err := s.Host.Store().GetProposalSet(setID)
	if err != nil {
		return model.ProposalSet{}, err
	}
	if set == nil {
		return model.ProposalSet{}, s.Host.Refuse("set", "unknown proposal set")
	}
	d, err := s.Host.GetDomain(set.DomainID)
	if err != nil {
		return model.ProposalSet{}, err
	}
	if !hasAuthority(person, d, "decide") {
		return model.ProposalSet{}, s.Host.Refuse("set", "the person lacks authority")
	}
	if set.State == model.SetAccepted || set.State == model.SetRejected {
		return model.ProposalSet{}, s.Host.Refuse("set", "the proposal set is already settled")
	}
	if expectedVersion > 0 && set.Version != expectedVersion {
		return model.ProposalSet{}, s.Host.Refuse("set", "the proposal set version is stale")
	}
	if verdict == "hold" {
		return s.holdProposalSet(*set, actorID, first(comment, "held for review"))
	}
	prepared := make([]preparedDecision, 0, len(set.ProposalIDs))
	for _, proposalID := range set.ProposalIDs {
		item, err := s.prepareDecision(proposalID, actorID, verdict, comment, "", nil, false, "", true)
		if err != nil {
			held, holdErr := s.holdProposalSet(*set, actorID, err.Error())
			if holdErr != nil {
				return model.ProposalSet{}, err
			}
			return held, s.Host.Refuse("set", "the set was held because a member could not be settled: "+err.Error())
		}
		if verdict == "accept" {
			if err := s.refusePinOverwrite(item.c, item.d, item.dec.ConfirmedAnswer, nil, false); err != nil {
				held, holdErr := s.holdProposalSet(*set, actorID, err.Error())
				if holdErr != nil {
					return model.ProposalSet{}, err
				}
				return held, s.Host.Refuse("set", "the set was held because a member conflicts with a pin: "+err.Error())
			}
			checks := item.prop.CheckResults
			if len(checks) == 0 {
				found, _ := s.Host.Store().Find("check", "proposal_id", item.prop.ID)
				for _, raw := range found {
					if decoded, err := decode[model.CheckResult](raw); err == nil {
						checks = append(checks, decoded)
					}
				}
			}
			for _, check := range checks {
				if check.Finding != model.CheckPassed {
					held, holdErr := s.holdProposalSet(*set, actorID, "exact check did not pass on "+item.prop.ID)
					if holdErr != nil {
						return model.ProposalSet{}, holdErr
					}
					return held, s.Host.Refuse("set", "the set was held because an exact check did not pass")
				}
			}
		}
		prepared = append(prepared, item)
	}
	err = s.Host.Store().Tx(func(tx *sql.Tx) error {
		fresh, err := s.Host.Store().GetProposalSetTx(tx, set.ID)
		if err != nil {
			return err
		}
		if fresh == nil {
			return fmt.Errorf("unknown proposal set")
		}
		if fresh.Version != set.Version {
			return fmt.Errorf("the proposal set version is stale")
		}
		if fresh.State == model.SetAccepted || fresh.State == model.SetRejected {
			return fmt.Errorf("the proposal set is already settled")
		}
		for _, item := range prepared {
			if err := s.decidePreparedTx(tx, item); err != nil {
				return err
			}
		}
		fresh.State = model.SetAccepted
		if verdict == "reject" {
			fresh.State = model.SetRejected
		}
		fresh.ActorID = actorID
		fresh.Comment = comment
		fresh.DecidedAt = s.Host.Clock().NowISO()
		fresh.HoldReason = ""
		fresh.Version++
		if err := s.Host.Store().PutProposalSetTx(tx, *fresh); err != nil {
			return err
		}
		return s.Host.Store().PutTx(tx, "proposal_set", fresh.ID, fresh)
	})
	if err != nil {
		_, _ = s.holdProposalSet(*set, actorID, err.Error())
		return model.ProposalSet{}, s.Host.Refuse("set", "the set was held because it could not be settled atomically: "+err.Error())
	}
	updated, err := s.Host.Store().GetProposalSet(set.ID)
	if err != nil || updated == nil {
		return model.ProposalSet{}, err
	}
	s.Host.Event("proposal_set_decided", map[string]any{"set_id": set.ID, "verdict": verdict, "actor_id": actorID, "proposal_ids": set.ProposalIDs})
	for _, item := range prepared {
		s.Host.AttributeDecisionDrift(item.prop, item.dec)
	}
	if verdict == "accept" {
		for _, item := range prepared {
			s.applyDoneGateAfterDecision(item.c.ID)
			if gated, err := s.Host.GetCase(item.c.ID); err == nil && gated.Condition == model.CaseCompleted {
				_ = s.Host.SpawnDownstream(gated, item.d, item.prop, item.dec, "approved")
			}
		}
	}
	return *updated, nil
}

func (s *Service) holdProposalSet(set model.ProposalSet, actorID, reason string) (model.ProposalSet, error) {
	err := s.Host.Store().Tx(func(tx *sql.Tx) error {
		fresh, err := s.Host.Store().GetProposalSetTx(tx, set.ID)
		if err != nil {
			return err
		}
		if fresh == nil {
			return fmt.Errorf("unknown proposal set")
		}
		if fresh.State == model.SetAccepted || fresh.State == model.SetRejected {
			return fmt.Errorf("the proposal set is already settled")
		}
		fresh.State = model.SetHeld
		fresh.HoldReason = reason
		fresh.ActorID = actorID
		fresh.Version++
		if err := s.Host.Store().PutProposalSetTx(tx, *fresh); err != nil {
			return err
		}
		for _, caseID := range fresh.CaseIDs {
			raw, err := s.Host.Store().GetTx(tx, "case", caseID)
			if err != nil {
				return err
			}
			if raw == nil {
				continue
			}
			c, err := decode[model.Case](raw)
			if err != nil {
				return err
			}
			if c.Condition.Open() {
				c.Condition = model.CaseWaitingForPerson
				c.FailureReason = reason
				c.UpdatedAt = s.Host.Clock().NowISO()
				if err := s.Host.Store().PutTx(tx, "case", c.ID, c); err != nil {
					return err
				}
			}
		}
		return s.Host.Store().PutTx(tx, "proposal_set", fresh.ID, fresh)
	})
	if err != nil {
		return model.ProposalSet{}, err
	}
	updated, err := s.Host.Store().GetProposalSet(set.ID)
	if err != nil || updated == nil {
		return model.ProposalSet{}, err
	}
	s.Host.Event("proposal_set_held", map[string]any{"set_id": set.ID, "reason": reason, "actor_id": actorID})
	return *updated, nil
}
