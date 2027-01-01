package governance

import (
	"fmt"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
)

func (s *Service) RequireOwnerOrPolicy(actorID, op string) error {
	person, err := s.person(actorID)
	if err != nil {
		return s.refuse(op, "unknown actor")
	}
	if contains(person.Authorities, "owner") || contains(person.Authorities, "policy") {
		return nil
	}
	return s.refuse(op, "owner or policy authority is required")
}

func (s *Service) RequireDecideAuthority(actorID, op string) error {
	person, err := s.person(actorID)
	if err != nil {
		return s.refuse(op, "unknown actor")
	}
	if contains(person.Authorities, "owner") || contains(person.Authorities, "policy") || contains(person.Authorities, "decide") || contains(person.Authorities, "expert") {
		return nil
	}
	return s.refuse(op, "decide authority is required")
}

func (s *Service) GrantStanding(grantor, domainID, caseKind, action string, min, max int, amount float64, endsAt string, errorLimit float64) (model.StandingPermission, error) {
	d, err := s.getDomain(domainID)
	if err != nil {
		return model.StandingPermission{}, err
	}
	person, err := s.person(grantor)
	if err != nil {
		return model.StandingPermission{}, err
	}
	if !hasAuthority(person, d, action) && !hasAuthority(person, d, "decide") {
		return model.StandingPermission{}, s.refuse("standing", "granted only by a person who holds that authority")
	}
	perm := model.StandingPermission{
		ID: ids.New("perm"), DomainID: domainID, GrantorID: grantor, CaseKind: caseKind, Action: action,
		ConfigurationMin: min, ConfigurationMax: max, MaxAmount: amount, EndsAt: endsAt, ErrorLimit: errorLimit,
		Active: true, CreatedAt: s.clock().NowISO(),
	}
	if err := s.save("permission", perm.ID, perm); err != nil {
		return model.StandingPermission{}, err
	}
	s.event("standing_granted", map[string]any{"permission_id": perm.ID})
	return perm, nil
}

func (s *Service) GetPermission(id string) (model.StandingPermission, error) {
	raw, _ := s.store().Get("permission", id)
	if raw == nil {
		return model.StandingPermission{}, errs.Refuse("unknown standing permission")
	}
	return decode[model.StandingPermission](raw)
}

func (s *Service) MatchingPermission(d model.Domain, c model.Case, action string) *model.StandingPermission {
	all, _ := s.store().Find("permission", "domain_id", d.ID)
	for _, raw := range all {
		perm, err := decode[model.StandingPermission](raw)
		if err != nil {
			continue
		}
		if s.AssertPermission(perm, d, c, action, 0) == nil {
			return &perm
		}
	}
	return nil
}

func (s *Service) AssertPermission(perm model.StandingPermission, d model.Domain, c model.Case, action string, amount float64) error {
	if perm.Withdrawn || !perm.Active {
		return fmt.Errorf("standing permission was withdrawn or stopped")
	}
	if perm.DomainID != d.ID {
		return fmt.Errorf("standing permission does not cover this domain")
	}
	if perm.CaseKind != c.Kind && perm.CaseKind != "*" {
		return fmt.Errorf("standing permission does not cover this kind of case")
	}
	if perm.Action != action && perm.Action != "*" {
		return fmt.Errorf("standing permission does not cover this action")
	}
	if perm.MaxAmount > 0 && amount > perm.MaxAmount {
		return fmt.Errorf("standing permission does not cover this amount")
	}
	if perm.EndsAt != "" && clock.After(s.clock().NowISO(), perm.EndsAt) {
		return fmt.Errorf("standing permission expired")
	}
	if c.ConfigurationID != "" {
		cfg, err := s.getConfig(c.ConfigurationID)
		if err == nil && (cfg.Version < perm.ConfigurationMin || cfg.Version > perm.ConfigurationMax) {
			return fmt.Errorf("configuration left the standing permission range")
		}
	}
	return nil
}

func (s *Service) RecordPermissionError(id string) (model.StandingPermission, error) {
	perm, err := s.GetPermission(id)
	if err != nil {
		return perm, err
	}
	perm.Errors++
	if perm.Uses > 0 && float64(perm.Errors)/float64(perm.Uses) > perm.ErrorLimit {
		perm.Active = false
		perm.Narrowed = true
	}
	if err := s.save("permission", perm.ID, perm); err != nil {
		return perm, err
	}
	return perm, nil
}

func (s *Service) NoteUnfamiliarCase(id string) (model.StandingPermission, error) {
	perm, err := s.GetPermission(id)
	if err != nil {
		return perm, err
	}
	perm.Active = false
	perm.Narrowed = true
	if err := s.save("permission", perm.ID, perm); err != nil {
		return perm, err
	}
	return perm, nil
}

func (s *Service) WithdrawStanding(id, actorID string) (model.StandingPermission, error) {
	perm, err := s.GetPermission(id)
	if err != nil {
		return perm, err
	}
	if err := s.RequireOwnerOrPolicy(actorID, "standing"); err != nil {
		return perm, err
	}
	perm.Withdrawn = true
	perm.Active = false
	if err := s.save("permission", perm.ID, perm); err != nil {
		return perm, err
	}
	actions, err := s.store().Find("action", "standing_permission_id", id)
	if err != nil {
		return perm, err
	}
	for _, raw := range actions {
		action, err := decode[model.Action](raw)
		if err != nil {
			return perm, err
		}
		if action.State == model.ActionProposed || action.State == model.ActionAuthorized {
			action.State = model.ActionVoid
			if err := s.save("action", action.ID, action); err != nil {
				return perm, err
			}
			if action.AuthorizationID != "" {
				ar, err := s.store().Get("authorization", action.AuthorizationID)
				if err != nil {
					return perm, err
				}
				if ar != nil {
					auth, err := decode[model.Authorization](ar)
					if err != nil {
						return perm, err
					}
					auth.Void = true
					auth.VoidReason = "standing permission withdrawn"
					if err := s.save("authorization", auth.ID, auth); err != nil {
						return perm, err
					}
				}
			}
		}
	}
	return perm, nil
}

func (s *Service) WidenStanding(id string) error {
	return s.refuse("standing", "a standing permission never widens by itself")
}

func (s *Service) ExtendFreedom(permissionID, actorID string) (model.StandingPermission, error) {
	perm, err := s.GetPermission(permissionID)
	if err != nil {
		return perm, err
	}
	d, err := s.getDomain(perm.DomainID)
	if err != nil {
		return perm, err
	}
	person, err := s.person(actorID)
	if err != nil {
		return perm, err
	}
	if !hasAuthority(person, d, "decide") {
		return perm, s.refuse("standing", "only a person can extend freedom")
	}
	if perm.Withdrawn {
		return perm, s.refuse("standing", "a withdrawn standing permission cannot be extended")
	}
	cases, _ := s.listKind("case")
	n := 0
	for _, raw := range cases {
		c, err := decode[model.Case](raw)
		if err != nil || c.DomainID != d.ID || c.ReviewRoute != "random" || c.DecisionID == "" {
			continue
		}
		decRaw, _ := s.store().Get("decision", c.DecisionID)
		if decRaw == nil {
			continue
		}
		dec, err := decode[model.Decision](decRaw)
		if err != nil || dec.Verdict != "accept" || dec.Reopened {
			continue
		}
		n++
	}
	if n < 30 {
		return perm, s.refuse("standing", "freedom is earned from random review, not from acceptance alone")
	}
	perm.Active = true
	perm.Narrowed = false
	if err := s.save("permission", perm.ID, perm); err != nil {
		return perm, err
	}
	return perm, nil
}
