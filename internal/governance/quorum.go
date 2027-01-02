package governance

import (
	"database/sql"
	"encoding/json"

	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

func (s *Service) AuthorizeSession(previewID, actorID string, hours float64, standingID, secondActor, sessionID string) (model.Authorization, error) {
	authz, err := s.Authorize(previewID, actorID, hours, standingID, secondActor)
	if err != nil {
		return authz, err
	}
	secret, err := s.SessionSecret()
	if err != nil {
		return authz, err
	}
	return s.store().UpdateAuthorization(authz.ID, func(_ *sql.Tx, fresh *model.Authorization) error {
		fresh.SessionID = sessionID
		fresh.Signature = quorumSignature(secret, fresh.ID, actorID, sessionID, fresh.CreatedAt)
		return nil
	})
}

func (s *Service) CosignSession(authID, actorID, sessionID string) (model.Authorization, error) {
	raw, err := s.store().Get("authorization", authID)
	if err != nil {
		return model.Authorization{}, err
	}
	if raw == nil {
		return model.Authorization{}, s.refuse("Authorize", "unknown authorization")
	}
	authz, err := decode[model.Authorization](raw)
	if err != nil {
		return model.Authorization{}, err
	}
	if sessionID != "" && authz.SessionID != "" && sessionID == authz.SessionID {
		return model.Authorization{}, s.refuse("Authorize", "a distinct second session must cosign")
	}
	authz, err = s.Cosign(authID, actorID)
	if err != nil {
		return authz, err
	}
	secret, err := s.SessionSecret()
	if err != nil {
		return authz, err
	}
	signedAt := s.clock().NowISO()
	return s.store().UpdateAuthorization(authz.ID, func(_ *sql.Tx, fresh *model.Authorization) error {
		fresh.SecondSessionID = sessionID
		fresh.SecondSignature = quorumSignature(secret, fresh.ID, actorID, sessionID, signedAt)
		return nil
	})
}

func (s *Service) DomainNeedsForceQuorum(domainID string) bool {
	d, err := s.getDomain(domainID)
	if err != nil {
		return false
	}
	return d.HighRiskRequiresTwoPeople
}

func (s *Service) RequestForceOverride(kind, subjectID, domainID, actorID, sessionID, reason string, payload map[string]any) (model.ForceOverride, error) {
	if reason == "" {
		return model.ForceOverride{}, s.refuse("override", "override requires a non-empty override_reason")
	}
	person, err := s.person(actorID)
	if err != nil {
		return model.ForceOverride{}, err
	}
	if !overrideAuthority(person) {
		return model.ForceOverride{}, s.refuse("override", "override needs owner or policy authority")
	}
	secret, err := s.SessionSecret()
	if err != nil {
		return model.ForceOverride{}, err
	}
	row := model.ForceOverride{
		ID: ids.New("ovr"), Kind: kind, SubjectID: subjectID, DomainID: domainID, ActorID: actorID,
		SessionID: sessionID, Reason: reason, Payload: payload, Status: "pending_second_approval", CreatedAt: s.clock().NowISO(),
	}
	row.Signature = quorumSignature(secret, row.ID, actorID, sessionID, row.CreatedAt)
	if err := s.store().PutForceOverride(store.ForceOverride{
		ID: row.ID, Kind: row.Kind, SubjectID: row.SubjectID, DomainID: row.DomainID, ActorID: row.ActorID,
		SessionID: row.SessionID, Signature: row.Signature, Reason: row.Reason, Payload: encodePayload(payload),
		Status: row.Status, CreatedAt: row.CreatedAt,
	}); err != nil {
		return model.ForceOverride{}, err
	}
	s.event("force_override_requested", map[string]any{"id": row.ID, "kind": kind, "subject_id": subjectID, "actor_id": actorID})
	return row, nil
}

func (s *Service) CosignForceOverride(id, actorID, sessionID string) (model.ForceOverride, any, error) {
	raw, err := s.store().GetForceOverride(id)
	if err != nil {
		return model.ForceOverride{}, nil, err
	}
	if raw == nil {
		return model.ForceOverride{}, nil, errs.Refuse("unknown override")
	}
	if raw.Status != "pending_second_approval" {
		return model.ForceOverride{}, nil, s.refuse("override", "override is not waiting for a second person")
	}
	if actorID == "" || actorID == raw.ActorID {
		return model.ForceOverride{}, nil, s.refuse("override", "a distinct second person must cosign")
	}
	if sessionID != "" && raw.SessionID != "" && sessionID == raw.SessionID {
		return model.ForceOverride{}, nil, s.refuse("override", "a distinct second session must cosign")
	}
	person, err := s.person(actorID)
	if err != nil {
		return model.ForceOverride{}, nil, err
	}
	if !overrideAuthority(person) {
		return model.ForceOverride{}, nil, s.refuse("override", "override needs owner or policy authority")
	}
	secret, err := s.SessionSecret()
	if err != nil {
		return model.ForceOverride{}, nil, err
	}
	raw.SecondActorID = actorID
	raw.SecondSessionID = sessionID
	raw.SecondSignature = quorumSignature(secret, raw.ID, actorID, sessionID, s.clock().NowISO())
	raw.Status = "approved"
	raw.SettledAt = s.clock().NowISO()
	if err := s.store().PutForceOverride(*raw); err != nil {
		return model.ForceOverride{}, nil, err
	}
	result, err := s.applyForceOverride(*raw)
	if err != nil {
		return publicOverride(*raw), nil, err
	}
	s.event("force_override_cosign", map[string]any{"id": raw.ID, "actor_id": actorID})
	return publicOverride(*raw), result, nil
}

func (s *Service) applyForceOverride(raw store.ForceOverride) (any, error) {
	var payload map[string]any
	_ = json.Unmarshal([]byte(raw.Payload), &payload)
	switch raw.Kind {
	case "activate_lesson":
		return s.Host.ApplyForceOverride(raw.Kind, raw.SubjectID, raw.ActorID, raw.Reason, payload)
	case "promote_specialists":
		return s.Host.ApplyForceOverride(raw.Kind, raw.SubjectID, raw.ActorID, raw.Reason, payload)
	default:
		return nil, s.refuse("override", "unknown override kind")
	}
}

func (s *Service) ListForceOverrides(status string) ([]model.ForceOverride, error) {
	rows, err := s.store().ListForceOverrides(status)
	if err != nil {
		return nil, err
	}
	out := make([]model.ForceOverride, 0, len(rows))
	for _, row := range rows {
		out = append(out, publicOverride(row))
	}
	return out, nil
}

func publicOverride(row store.ForceOverride) model.ForceOverride {
	var payload map[string]any
	_ = json.Unmarshal([]byte(row.Payload), &payload)
	return model.ForceOverride{
		ID: row.ID, Kind: row.Kind, SubjectID: row.SubjectID, DomainID: row.DomainID, ActorID: row.ActorID,
		SessionID: row.SessionID, Signature: row.Signature, Reason: row.Reason, Payload: payload, Status: row.Status,
		SecondActorID: row.SecondActorID, SecondSessionID: row.SecondSessionID, SecondSignature: row.SecondSignature,
		CreatedAt: row.CreatedAt, SettledAt: row.SettledAt,
	}
}
