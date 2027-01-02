package engine

import (
	"encoding/json"
	"strings"

	"github.com/idristarwala/agent-factory/internal/auth"
	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

func (f *Factory) ListActors() []model.Person {
	return f.allPeople()
}

func (f *Factory) GetActor(id string) (model.Person, error) {
	return f.person(id)
}

func (f *Factory) UpsertActor(callerID string, person model.Person) (model.Person, error) {
	if err := f.authorizeDefine(callerID); err != nil {
		return model.Person{}, err
	}
	person.ID = strings.TrimSpace(person.ID)
	person.Name = strings.TrimSpace(person.Name)
	if person.ID == "" || person.Name == "" {
		return model.Person{}, f.refuse("actors", "actor id and name are required")
	}
	if len(person.Authorities) == 0 {
		return model.Person{}, f.refuse("actors", "actor needs at least one authority")
	}
	if err := f.RegisterPerson(person); err != nil {
		return model.Person{}, err
	}
	f.event("actor_upsert", map[string]any{"actor_id": person.ID})
	return person, nil
}

func (f *Factory) IssueNamedToken(callerID, actorID, name string, scopes []string, expiresAt string) (model.APIToken, error) {
	if callerID != "" && callerID != actorID {
		if err := f.authorizeDefine(callerID); err != nil {
			return model.APIToken{}, err
		}
	}
	if _, err := f.person(actorID); err != nil {
		return model.APIToken{}, err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = "default"
	}
	raw, err := auth.NewToken()
	if err != nil {
		return model.APIToken{}, err
	}
	tok := model.APIToken{
		ID: ids.New("tok"), ActorID: actorID, Name: name, Scopes: cleanScopes(scopes),
		ExpiresAt: expiresAt, CreatedAt: f.Clock.NowISO(), Token: raw,
	}
	if err := f.Store.PutAPIToken(store.APIToken{
		ID: tok.ID, ActorID: tok.ActorID, Name: tok.Name, TokenHash: auth.HashToken(raw),
		Scopes: tok.Scopes, ExpiresAt: tok.ExpiresAt, CreatedAt: tok.CreatedAt, TenantID: f.Store.CurrentTenant(),
	}); err != nil {
		return model.APIToken{}, err
	}
	f.event("token_issued", map[string]any{"token_id": tok.ID, "actor_id": actorID, "name": name})
	return tok, nil
}

func (f *Factory) ListTokens(callerID, actorID string) ([]model.APIToken, error) {
	if callerID != "" && actorID != "" && callerID != actorID {
		if err := f.authorizeDefine(callerID); err != nil {
			return nil, err
		}
	}
	if actorID == "" && callerID != "" {
		person, err := f.person(callerID)
		if err != nil {
			return nil, err
		}
		if !contains(person.Authorities, "owner") {
			actorID = callerID
		}
	}
	rows, err := f.Store.ListAPITokens(actorID)
	if err != nil {
		return nil, err
	}
	out := make([]model.APIToken, 0, len(rows))
	for _, row := range rows {
		out = append(out, publicToken(row))
	}
	return out, nil
}

func (f *Factory) RevokeToken(callerID, tokenID string) (model.APIToken, error) {
	row, err := f.Store.GetAPIToken(tokenID)
	if err != nil {
		return model.APIToken{}, err
	}
	if row == nil {
		return model.APIToken{}, errs.Refuse("unknown token")
	}
	if callerID != "" && callerID != row.ActorID {
		if err := f.authorizeDefine(callerID); err != nil {
			return model.APIToken{}, err
		}
	}
	row.RevokedAt = f.Clock.NowISO()
	if err := f.Store.PutAPIToken(*row); err != nil {
		return model.APIToken{}, err
	}
	f.event("token_revoked", map[string]any{"token_id": tokenID, "actor_id": row.ActorID})
	return publicToken(*row), nil
}

func (f *Factory) ListSessions(callerID, actorID string) ([]model.SessionInfo, error) {
	if actorID == "" {
		actorID = callerID
	}
	if callerID != "" && actorID != callerID {
		if err := f.authorizeDefine(callerID); err != nil {
			return nil, err
		}
	}
	rows, err := f.Store.ListSessions(actorID)
	if err != nil {
		return nil, err
	}
	out := make([]model.SessionInfo, 0, len(rows))
	now := f.Clock.NowISO()
	for _, row := range rows {
		if row.ExpiresAt != "" && clock.After(now, row.ExpiresAt) {
			_ = f.Store.DeleteSession(row.ID)
			continue
		}
		out = append(out, model.SessionInfo{ID: row.ID, ActorID: row.ActorID, ExpiresAt: row.ExpiresAt, CreatedAt: row.CreatedAt})
	}
	return out, nil
}

func (f *Factory) RevokeSession(callerID, sessionID string) error {
	actorID, _, _, err := f.Store.GetSession(sessionID)
	if err != nil {
		return err
	}
	if actorID == "" {
		return errs.Refuse("unknown session")
	}
	if callerID != "" && callerID != actorID {
		if err := f.authorizeDefine(callerID); err != nil {
			return err
		}
	}
	return f.Store.DeleteSession(sessionID)
}

// AuthenticateBearer resolves a legacy actor token or a named api token.
func (f *Factory) AuthenticateBearer(token string) (model.Person, model.APIToken, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return model.Person{}, model.APIToken{}, errs.Refuse("unauthenticated")
	}
	hash := auth.HashToken(token)
	if named, err := f.Store.APITokenByHash(hash); err != nil {
		return model.Person{}, model.APIToken{}, err
	} else if named != nil {
		if named.RevokedAt != "" {
			return model.Person{}, model.APIToken{}, errs.Refuse("unauthenticated")
		}
		if named.ExpiresAt != "" && clock.After(f.Clock.NowISO(), named.ExpiresAt) {
			return model.Person{}, model.APIToken{}, errs.Refuse("unauthenticated")
		}
		scoped := f.withTenantID(named.TenantID)
		person, err := scoped.person(named.ActorID)
		if err != nil {
			return model.Person{}, model.APIToken{}, errs.Refuse("unauthenticated")
		}
		_ = scoped.Store.TouchAPIToken(named.ID, f.Clock.NowISO())
		tok := publicToken(*named)
		if tok.ID == "" {
			return model.Person{}, model.APIToken{}, errs.Refuse("unauthenticated")
		}
		return person, tok, nil
	}
	person, err := f.AuthenticateToken(token)
	if err != nil {
		return model.Person{}, model.APIToken{}, err
	}
	return person, FullAuthorityToken(person.ID, f.currentTenant()), nil
}

func FullAuthorityToken(actorID, tenantID string) model.APIToken {
	id := "legacy:" + actorID
	if actorID == "" {
		id = "legacy"
	}
	return model.APIToken{ID: id, ActorID: actorID, Scopes: []string{"*"}, TenantID: tenantID, FullAuthority: true}
}

func (f *Factory) TokenAllows(tok model.APIToken, scope string) bool {
	if tok.FullAuthority {
		return true
	}
	if tok.ID == "" {
		return false
	}
	if len(tok.Scopes) == 0 {
		return !strings.HasPrefix(tok.ID, "session:")
	}
	for _, item := range tok.Scopes {
		if item == "*" || item == scope {
			return true
		}
	}
	return false
}

func (f *Factory) withTenantID(tenantID string) *Factory {
	if f == nil {
		return nil
	}
	return f.WithTenant(store.WithTenant(nil, tenantID))
}

func publicToken(row store.APIToken) model.APIToken {
	return model.APIToken{
		ID: row.ID, ActorID: row.ActorID, Name: row.Name, Scopes: append([]string{}, row.Scopes...),
		ExpiresAt: row.ExpiresAt, RevokedAt: row.RevokedAt, CreatedAt: row.CreatedAt, LastUsedAt: row.LastUsedAt, TenantID: row.TenantID,
		FullAuthority: len(row.Scopes) == 0,
	}
}

func cleanScopes(scopes []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, scope := range scopes {
		scope = strings.TrimSpace(scope)
		if scope == "" || seen[scope] {
			continue
		}
		seen[scope] = true
		out = append(out, scope)
	}
	return out
}

func (f *Factory) ListStandingPermissions(domainID string) ([]model.StandingPermission, error) {
	var raws []map[string]any
	var err error
	if domainID != "" {
		raws, err = f.Store.Find("permission", "domain_id", domainID)
	} else {
		raws, err = f.listKind("permission")
	}
	if err != nil {
		return nil, err
	}
	out := make([]model.StandingPermission, 0, len(raws))
	for _, raw := range raws {
		perm, err := decode[model.StandingPermission](raw)
		if err != nil {
			continue
		}
		out = append(out, perm)
	}
	return out, nil
}

func (f *Factory) StandingBudget(id string) (map[string]any, error) {
	perm, err := f.getPermission(id)
	if err != nil {
		return nil, err
	}
	rate := 0.0
	if perm.Uses > 0 {
		rate = float64(perm.Errors) / float64(perm.Uses)
	}
	remaining := perm.ErrorLimit - rate
	if remaining < 0 {
		remaining = 0
	}
	return map[string]any{
		"permission": perm, "uses": perm.Uses, "errors": perm.Errors, "error_limit": perm.ErrorLimit,
		"error_rate": rate, "remaining_budget": remaining, "active": perm.Active, "narrowed": perm.Narrowed, "withdrawn": perm.Withdrawn,
	}, nil
}

func quorumSignature(secret, subject, actorID, sessionID, at string) string {
	return auth.HashToken(secret + "|" + subject + "|" + actorID + "|" + sessionID + "|" + at)
}

func encodePayload(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}
