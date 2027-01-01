package decide

import (
	"database/sql"
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/canonical"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
)

func (s *Service) ListPins(domainID string, activeOnly bool) ([]model.DecisionPin, error) {
	return s.Host.Store().ListPins(domainID, activeOnly)
}

func (s *Service) PinValue(domainID, subjectID, field, actorID, reason string, value any) (model.DecisionPin, error) {
	person, err := s.Host.Person(actorID)
	if err != nil {
		return model.DecisionPin{}, err
	}
	d, err := s.Host.GetDomain(domainID)
	if err != nil {
		return model.DecisionPin{}, err
	}
	if !hasAuthority(person, d, "decide") {
		return model.DecisionPin{}, s.Host.Refuse("pin", "the person lacks authority")
	}
	if strings.TrimSpace(subjectID) == "" {
		return model.DecisionPin{}, s.Host.Refuse("pin", "subject_id is required")
	}
	if field == "" {
		field = model.PinFieldAnswer
	}
	if value == nil {
		return model.DecisionPin{}, s.Host.Refuse("pin", "a pinned value is required")
	}
	var pin model.DecisionPin
	err = s.Host.Store().Tx(func(tx *sql.Tx) error {
		created, err := s.putPinTx(tx, domainID, subjectID, field, actorID, reason, value)
		if err != nil {
			return err
		}
		pin = created
		return nil
	})
	if err != nil {
		return model.DecisionPin{}, err
	}
	s.Host.Event("pin", map[string]any{"pin_id": pin.ID, "domain_id": domainID, "subject_id": subjectID, "field": field, "actor_id": actorID})
	return pin, nil
}

func (s *Service) ReleasePin(pinID, actorID, reason string) (model.DecisionPin, error) {
	person, err := s.Host.Person(actorID)
	if err != nil {
		return model.DecisionPin{}, err
	}
	existing, err := s.Host.Store().GetPin(pinID)
	if err != nil {
		return model.DecisionPin{}, err
	}
	if existing == nil {
		return model.DecisionPin{}, s.Host.Refuse("pin", "unknown pin")
	}
	d, err := s.Host.GetDomain(existing.DomainID)
	if err != nil {
		return model.DecisionPin{}, err
	}
	if !hasAuthority(person, d, "decide") {
		return model.DecisionPin{}, s.Host.Refuse("pin", "the person lacks authority")
	}
	if !existing.Active {
		return *existing, nil
	}
	err = s.Host.Store().Tx(func(tx *sql.Tx) error {
		return s.Host.Store().ReleasePinTx(tx, pinID, actorID, s.Host.Clock().NowISO())
	})
	if err != nil {
		return model.DecisionPin{}, err
	}
	released, err := s.Host.Store().GetPin(pinID)
	if err != nil || released == nil {
		return model.DecisionPin{}, err
	}
	s.Host.Event("pin_released", map[string]any{"pin_id": pinID, "actor_id": actorID, "reason": reason, "domain_id": existing.DomainID, "subject_id": existing.SubjectID, "field": existing.Field})
	return *released, nil
}

func (s *Service) putPinTx(tx *sql.Tx, domainID, subjectID, field, actorID, reason string, value any) (model.DecisionPin, error) {
	if field == "" {
		field = model.PinFieldAnswer
	}
	existing, err := s.Host.Store().ActivePinTx(tx, domainID, subjectID, field)
	if err != nil {
		return model.DecisionPin{}, err
	}
	if existing != nil {
		if answersEqual(existing.Value, value) {
			return *existing, nil
		}
		if err := s.Host.Store().ReleasePinTx(tx, existing.ID, actorID, s.Host.Clock().NowISO()); err != nil {
			return model.DecisionPin{}, err
		}
	}
	pin := model.DecisionPin{
		ID: ids.New("pin"), DomainID: domainID, SubjectID: subjectID, Field: field,
		Value: value, Reason: reason, ActorID: actorID, CreatedAt: s.Host.Clock().NowISO(), Active: true,
	}
	if err := s.Host.Store().PutPinTx(tx, pin); err != nil {
		return model.DecisionPin{}, err
	}
	return pin, nil
}

func (s *Service) pinDecisionTx(tx *sql.Tx, d model.Domain, c model.Case, dec model.Decision, reason string) ([]string, error) {
	values := pinValues(d, dec)
	if len(values) == 0 {
		return nil, nil
	}
	subjects := c.Members
	if len(subjects) == 0 {
		subjects = []string{c.ID}
	}
	var idsOut []string
	for _, subject := range subjects {
		for field, value := range values {
			pin, err := s.putPinTx(tx, d.ID, subject, field, dec.ActorID, first(reason, dec.Comment), value)
			if err != nil {
				return nil, err
			}
			idsOut = append(idsOut, pin.ID)
		}
	}
	return idsOut, nil
}

func pinValues(d model.Domain, dec model.Decision) map[string]any {
	out := map[string]any{}
	if len(dec.FieldDecisions) > 0 {
		for _, field := range dec.FieldDecisions {
			if field.Verdict == "rejected" {
				continue
			}
			value := field.ProposedValue
			if field.Verdict == "corrected" {
				value = field.CorrectedValue
			}
			out[field.Field] = value
		}
		return out
	}
	if domainHasFields(d) {
		if m, ok := dec.ConfirmedAnswer.(map[string]any); ok {
			for k, v := range m {
				out[k] = v
			}
			return out
		}
	}
	if dec.ConfirmedAnswer != nil {
		out[model.PinFieldAnswer] = dec.ConfirmedAnswer
	}
	return out
}

func (s *Service) pinConflictsFor(c model.Case, d model.Domain, answer any, fields []model.FieldProposal) ([]model.PinConflict, error) {
	subjects := c.Members
	if len(subjects) == 0 {
		subjects = []string{c.ID}
	}
	proposed := map[string]any{}
	if domainHasFields(d) {
		for _, field := range fields {
			proposed[field.Name] = field.Value
		}
		if len(proposed) == 0 {
			if m, ok := answer.(map[string]any); ok {
				proposed = m
			}
		}
	} else {
		proposed[model.PinFieldAnswer] = answer
	}
	var conflicts []model.PinConflict
	for _, subject := range subjects {
		for field, value := range proposed {
			pin, err := s.Host.Store().ActivePin(d.ID, subject, field)
			if err != nil {
				return nil, err
			}
			if pin == nil {
				continue
			}
			if answersEqual(pin.Value, value) {
				continue
			}
			conflicts = append(conflicts, model.PinConflict{
				PinID: pin.ID, SubjectID: subject, Field: field, Pinned: pin.Value, Proposed: value,
			})
		}
	}
	return conflicts, nil
}

func (s *Service) applyPinHold(prop model.Proposal, c model.Case, d model.Domain) (model.Proposal, error) {
	conflicts, err := s.pinConflictsFor(c, d, prop.Answer, prop.Fields)
	if err != nil {
		return prop, err
	}
	prop.PinConflicts = conflicts
	prop.HeldForPin = len(conflicts) > 0
	if err := s.Host.Save("proposal", prop.ID, prop); err != nil {
		return prop, err
	}
	if prop.HeldForPin {
		s.Host.Event("pin_hold", map[string]any{"proposal_id": prop.ID, "case_id": c.ID, "conflicts": conflicts})
	}
	return prop, nil
}

func (s *Service) activePinsForCase(c model.Case) ([]model.DecisionPin, error) {
	subjects := c.Members
	if len(subjects) == 0 {
		subjects = []string{c.ID}
	}
	seen := map[string]bool{}
	var out []model.DecisionPin
	for _, subject := range subjects {
		pins, err := s.Host.Store().ListPins(c.DomainID, true)
		if err != nil {
			return nil, err
		}
		for _, pin := range pins {
			if pin.SubjectID != subject || seen[pin.ID] {
				continue
			}
			seen[pin.ID] = true
			out = append(out, pin)
		}
	}
	if out == nil {
		out = []model.DecisionPin{}
	}
	return out, nil
}

func (s *Service) refusePinOverwrite(c model.Case, d model.Domain, answer any, fields []model.FieldProposal, automated bool) error {
	conflicts, err := s.pinConflictsFor(c, d, answer, fields)
	if err != nil {
		return err
	}
	if len(conflicts) == 0 {
		return nil
	}
	firstConflict := conflicts[0]
	who := "this change"
	if automated {
		who = "automated work"
	}
	return s.Host.Refuse("pin", fmt.Sprintf("%s cannot overwrite the pinned %s value for %s until a person releases the pin", who, firstConflict.Field, firstConflict.SubjectID))
}

func proposalVersion(prop model.Proposal) string {
	hash, err := canonical.Hash(map[string]any{
		"id": prop.ID, "snapshot_id": prop.SnapshotID, "created_at": prop.CreatedAt, "answer": prop.Answer, "fields": prop.Fields,
	})
	if err != nil {
		return prop.ID + ":" + prop.SnapshotID + ":" + prop.CreatedAt
	}
	return hash
}
