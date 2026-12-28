package engine

import (
	"encoding/json"

	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

func (f *Factory) AuthorizeSession(previewID, actorID string, hours float64, standingID, secondActor, sessionID string) (model.Authorization, error) {
	authz, err := f.Authorize(previewID, actorID, hours, standingID, secondActor)
	if err != nil {
		return authz, err
	}
	secret, err := f.SessionSecret()
	if err != nil {
		return authz, err
	}
	authz.SessionID = sessionID
	authz.Signature = quorumSignature(secret, authz.ID, actorID, sessionID, authz.CreatedAt)
	if err := f.save("authorization", authz.ID, authz); err != nil {
		return authz, err
	}
	return authz, nil
}

func (f *Factory) CosignSession(authID, actorID, sessionID string) (model.Authorization, error) {
	raw, err := f.Store.Get("authorization", authID)
	if err != nil {
		return model.Authorization{}, err
	}
	if raw == nil {
		return model.Authorization{}, f.refuse("Authorize", "unknown authorization")
	}
	authz, err := decode[model.Authorization](raw)
	if err != nil {
		return model.Authorization{}, err
	}
	if sessionID != "" && authz.SessionID != "" && sessionID == authz.SessionID {
		return model.Authorization{}, f.refuse("Authorize", "a distinct second session must cosign")
	}
	authz, err = f.Cosign(authID, actorID)
	if err != nil {
		return authz, err
	}
	secret, err := f.SessionSecret()
	if err != nil {
		return authz, err
	}
	authz.SecondSessionID = sessionID
	authz.SecondSignature = quorumSignature(secret, authz.ID, actorID, sessionID, f.Clock.NowISO())
	if err := f.save("authorization", authz.ID, authz); err != nil {
		return authz, err
	}
	return authz, nil
}

func (f *Factory) DomainNeedsForceQuorum(domainID string) bool {
	d, err := f.getDomain(domainID)
	if err != nil {
		return false
	}
	return d.HighRiskRequiresTwoPeople
}

func (f *Factory) RequestForceOverride(kind, subjectID, domainID, actorID, sessionID, reason string, payload map[string]any) (model.ForceOverride, error) {
	if reason == "" {
		return model.ForceOverride{}, f.refuse("override", "override requires a non-empty override_reason")
	}
	person, err := f.person(actorID)
	if err != nil {
		return model.ForceOverride{}, err
	}
	if !overrideAuthority(person) {
		return model.ForceOverride{}, f.refuse("override", "override needs owner or policy authority")
	}
	secret, err := f.SessionSecret()
	if err != nil {
		return model.ForceOverride{}, err
	}
	row := model.ForceOverride{
		ID: ids.New("ovr"), Kind: kind, SubjectID: subjectID, DomainID: domainID, ActorID: actorID,
		SessionID: sessionID, Reason: reason, Payload: payload, Status: "pending_second_approval", CreatedAt: f.Clock.NowISO(),
	}
	row.Signature = quorumSignature(secret, row.ID, actorID, sessionID, row.CreatedAt)
	if err := f.Store.PutForceOverride(store.ForceOverride{
		ID: row.ID, Kind: row.Kind, SubjectID: row.SubjectID, DomainID: row.DomainID, ActorID: row.ActorID,
		SessionID: row.SessionID, Signature: row.Signature, Reason: row.Reason, Payload: encodePayload(payload),
		Status: row.Status, CreatedAt: row.CreatedAt,
	}); err != nil {
		return model.ForceOverride{}, err
	}
	f.event("force_override_requested", map[string]any{"id": row.ID, "kind": kind, "subject_id": subjectID, "actor_id": actorID})
	return row, nil
}

func (f *Factory) CosignForceOverride(id, actorID, sessionID string) (model.ForceOverride, any, error) {
	raw, err := f.Store.GetForceOverride(id)
	if err != nil {
		return model.ForceOverride{}, nil, err
	}
	if raw == nil {
		return model.ForceOverride{}, nil, errs.Refuse("unknown override")
	}
	if raw.Status != "pending_second_approval" {
		return model.ForceOverride{}, nil, f.refuse("override", "override is not waiting for a second person")
	}
	if actorID == "" || actorID == raw.ActorID {
		return model.ForceOverride{}, nil, f.refuse("override", "a distinct second person must cosign")
	}
	if sessionID != "" && raw.SessionID != "" && sessionID == raw.SessionID {
		return model.ForceOverride{}, nil, f.refuse("override", "a distinct second session must cosign")
	}
	person, err := f.person(actorID)
	if err != nil {
		return model.ForceOverride{}, nil, err
	}
	if !overrideAuthority(person) {
		return model.ForceOverride{}, nil, f.refuse("override", "override needs owner or policy authority")
	}
	secret, err := f.SessionSecret()
	if err != nil {
		return model.ForceOverride{}, nil, err
	}
	raw.SecondActorID = actorID
	raw.SecondSessionID = sessionID
	raw.SecondSignature = quorumSignature(secret, raw.ID, actorID, sessionID, f.Clock.NowISO())
	raw.Status = "approved"
	raw.SettledAt = f.Clock.NowISO()
	if err := f.Store.PutForceOverride(*raw); err != nil {
		return model.ForceOverride{}, nil, err
	}
	result, err := f.applyForceOverride(*raw)
	if err != nil {
		return publicOverride(*raw), nil, err
	}
	f.event("force_override_cosign", map[string]any{"id": raw.ID, "actor_id": actorID})
	return publicOverride(*raw), result, nil
}

func (f *Factory) applyForceOverride(raw store.ForceOverride) (any, error) {
	var payload map[string]any
	_ = json.Unmarshal([]byte(raw.Payload), &payload)
	switch raw.Kind {
	case "activate_lesson":
		consented := stringSlice(payload["consented_case_ids"])
		return f.ActivateLessonForceReason(raw.SubjectID, raw.ActorID, consented, true, raw.Reason)
	case "promote_specialists":
		return f.PromoteSpecialists(raw.SubjectID, raw.ActorID, raw.Reason, true)
	default:
		return nil, f.refuse("override", "unknown override kind")
	}
}

func (f *Factory) ListForceOverrides(status string) ([]model.ForceOverride, error) {
	rows, err := f.Store.ListForceOverrides(status)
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
