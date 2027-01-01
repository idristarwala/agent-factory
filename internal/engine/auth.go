package engine

import (
	"os"
	"sort"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/auth"
	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

const (
	sessionTTL         = 12 * time.Hour
	bootstrapOwnerMeta = "bootstrap_owner_id"
)

func (f *Factory) SessionSecret() (string, error) {
	secret, err := f.Store.GetMeta(auth.SessionMetaKey)
	if err != nil {
		return "", err
	}
	if secret != "" {
		return secret, nil
	}
	secret, err = auth.NewSecret()
	if err != nil {
		return "", err
	}
	if err := f.Store.SetMeta(auth.SessionMetaKey, secret); err != nil {
		return "", err
	}
	return secret, nil
}

func (f *Factory) IssueToken(actorID string) (string, error) {
	if _, err := f.person(actorID); err != nil {
		return "", err
	}
	token, err := auth.NewToken()
	if err != nil {
		return "", err
	}
	if err := f.Store.PutCredential(actorID, auth.HashToken(token), f.Clock.NowISO()); err != nil {
		return "", err
	}
	return token, nil
}

func (f *Factory) SetActorToken(actorID, token string) error {
	if strings.TrimSpace(token) == "" {
		return errs.Refuse("token is required")
	}
	if _, err := f.person(actorID); err != nil {
		return err
	}
	return f.Store.PutCredential(actorID, auth.HashToken(token), f.Clock.NowISO())
}

func (f *Factory) AuthenticateToken(token string) (model.Person, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return model.Person{}, errs.Refuse("unauthenticated")
	}
	actorID, err := f.Store.ActorByTokenHash(auth.HashToken(token))
	if err != nil {
		return model.Person{}, err
	}
	if actorID == "" {
		return model.Person{}, errs.Refuse("unauthenticated")
	}
	return f.person(actorID)
}

func (f *Factory) CreateSession(actorID string) (string, error) {
	return f.CreateSessionFromToken(actorID, FullAuthorityToken(actorID, f.currentTenant()))
}

func (f *Factory) CreateSessionFromToken(actorID string, tok model.APIToken) (string, error) {
	secret, err := f.SessionSecret()
	if err != nil {
		return "", err
	}
	sessionID := ids.New("ses")
	now := f.Clock.Now()
	expires := clock.Format(now.Add(sessionTTL).UTC())
	cookie := auth.SignSession(secret, sessionID)
	tenant := strings.TrimSpace(tok.TenantID)
	if tenant == "" {
		tenant = f.currentTenant()
	}
	scoped := f
	if tenant != f.currentTenant() {
		scoped = f.withTenantID(tenant)
	}
	full := tok.FullAuthority || (tok.ID != "" && (len(tok.Scopes) == 0 || contains(tok.Scopes, "*")))
	if err := scoped.Store.PutSessionAuth(store.SessionAuth{
		ID: sessionID, ActorID: actorID, TokenHash: auth.HashToken(cookie), ExpiresAt: expires, CreatedAt: f.Clock.NowISO(),
		TenantID: tenant, TokenID: tok.ID, Scopes: append([]string{}, tok.Scopes...), FullAuthority: full,
	}); err != nil {
		return "", err
	}
	return cookie, nil
}

func (f *Factory) AuthenticateSession(cookie string) (model.Person, string, error) {
	person, sessionID, _, err := f.AuthenticateSessionFull(cookie)
	return person, sessionID, err
}

func (f *Factory) AuthenticateSessionFull(cookie string) (model.Person, string, model.APIToken, error) {
	secret, err := f.SessionSecret()
	if err != nil {
		return model.Person{}, "", model.APIToken{}, err
	}
	sessionID, ok := auth.ParseSession(secret, cookie)
	if !ok {
		return model.Person{}, "", model.APIToken{}, errs.Refuse("unauthenticated")
	}
	row, err := f.Store.LookupSession(sessionID)
	if err != nil {
		return model.Person{}, "", model.APIToken{}, err
	}
	if row == nil || row.ActorID == "" || row.TokenHash != auth.HashToken(cookie) {
		return model.Person{}, "", model.APIToken{}, errs.Refuse("unauthenticated")
	}
	if row.ExpiresAt != "" && clock.After(f.Clock.NowISO(), row.ExpiresAt) {
		_ = f.withTenantID(row.TenantID).Store.DeleteSession(sessionID)
		return model.Person{}, "", model.APIToken{}, errs.Refuse("unauthenticated")
	}
	scoped := f.withTenantID(row.TenantID)
	if namedSessionToken(row.TokenID) {
		stored, tokErr := scoped.Store.GetAPIToken(row.TokenID)
		if tokErr != nil {
			return model.Person{}, "", model.APIToken{}, tokErr
		}
		if stored == nil || stored.RevokedAt != "" {
			return model.Person{}, "", model.APIToken{}, errs.Refuse("unauthenticated")
		}
		if stored.ExpiresAt != "" && clock.After(f.Clock.NowISO(), stored.ExpiresAt) {
			return model.Person{}, "", model.APIToken{}, errs.Refuse("unauthenticated")
		}
	} else if row.TokenID == "" || strings.HasPrefix(row.TokenID, "session:") {
		return model.Person{}, "", model.APIToken{}, errs.Refuse("unauthenticated")
	}
	person, err := scoped.person(row.ActorID)
	if err != nil {
		return model.Person{}, "", model.APIToken{}, err
	}
	tok := model.APIToken{
		ID: row.TokenID, ActorID: row.ActorID, Scopes: append([]string{}, row.Scopes...),
		TenantID: row.TenantID, FullAuthority: row.FullAuthority,
	}
	if tok.FullAuthority && len(tok.Scopes) == 0 {
		tok.Scopes = []string{"*"}
	}
	return person, sessionID, tok, nil
}

func namedSessionToken(id string) bool {
	id = strings.TrimSpace(id)
	return id != "" && !strings.HasPrefix(id, "legacy:") && !strings.HasPrefix(id, "session:")
}

func (f *Factory) LogoutSession(sessionID string) error {
	if sessionID == "" {
		return nil
	}
	return f.Store.DeleteSession(sessionID)
}

func (f *Factory) BootstrapAuth() (token string, issued bool, err error) {
	if _, err := f.SessionSecret(); err != nil {
		return "", false, err
	}
	if env := strings.TrimSpace(os.Getenv(auth.BootstrapEnv)); env != "" {
		ownerID, err := f.ownerForBootstrapToken(env)
		if err != nil {
			return "", false, err
		}
		if err := f.SetActorToken(ownerID, env); err != nil {
			return "", false, err
		}
		if err := f.rememberBootstrapOwner(ownerID); err != nil {
			return "", false, err
		}
		return env, false, nil
	}
	ownerID, err := f.ensureBootstrapOwner()
	if err != nil {
		return "", false, err
	}
	n, err := f.Store.CredentialCount()
	if err != nil {
		return "", false, err
	}
	if n > 0 {
		if stored := f.storedBootstrapOwner(); stored != "" {
			return "", false, nil
		}
		if holder := f.credentialOwnerID(); holder != "" {
			_ = f.rememberBootstrapOwner(holder)
		}
		return "", false, nil
	}
	token, err = f.IssueToken(ownerID)
	if err != nil {
		return "", false, err
	}
	if err := f.rememberBootstrapOwner(ownerID); err != nil {
		return "", false, err
	}
	return token, true, nil
}

func (f *Factory) ownerForBootstrapToken(token string) (string, error) {
	actorID, err := f.Store.ActorByTokenHash(auth.HashToken(token))
	if err != nil {
		return "", err
	}
	if actorID != "" {
		if _, err := f.person(actorID); err == nil {
			return actorID, nil
		}
	}
	if id := f.storedBootstrapOwner(); id != "" {
		return id, nil
	}
	return f.ensureBootstrapOwner()
}

func (f *Factory) storedBootstrapOwner() string {
	id, err := f.Store.GetMeta(f.bootstrapOwnerMetaKey())
	if err != nil {
		return ""
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return ""
	}
	person, err := f.person(id)
	if err != nil || !contains(person.Authorities, "owner") {
		return ""
	}
	return id
}

func (f *Factory) rememberBootstrapOwner(id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil
	}
	return f.Store.SetMeta(f.bootstrapOwnerMetaKey(), id)
}

func (f *Factory) bootstrapOwnerMetaKey() string {
	if f != nil && f.Store != nil {
		if tenant := strings.TrimSpace(f.Store.CurrentTenant()); tenant != "" {
			return bootstrapOwnerMeta + ":" + tenant
		}
	}
	return bootstrapOwnerMeta
}

func (f *Factory) credentialOwnerID() string {
	if id := f.storedBootstrapOwner(); id != "" {
		return id
	}
	return f.firstOwnerID()
}

func (f *Factory) ensureBootstrapOwner() (string, error) {
	if id := f.storedBootstrapOwner(); id != "" {
		return id, nil
	}
	if id := f.firstOwnerID(); id != "" {
		return id, nil
	}
	owner := model.Person{ID: "owner-1", Name: "Owner", Authorities: []string{"owner"}}
	if err := f.RegisterPerson(owner); err != nil {
		return "", err
	}
	return owner.ID, nil
}

func (f *Factory) firstOwnerID() string {
	var ids []string
	for _, p := range f.allPeople() {
		if p.ID != "" && contains(p.Authorities, "owner") {
			ids = append(ids, p.ID)
		}
	}
	if len(ids) == 0 {
		return ""
	}
	sort.Strings(ids)
	for _, id := range ids {
		if id == "owner-1" {
			return id
		}
	}
	return ids[0]
}

func (f *Factory) ownerCount() int {
	n := 0
	for _, p := range f.allPeople() {
		if contains(p.Authorities, "owner") {
			n++
		}
	}
	return n
}

func (f *Factory) allPeople() []model.Person {
	seen := map[string]bool{}
	var out []model.Person
	f.mu.RLock()
	for key, p := range f.People {
		if !f.ownsMapKey(key) {
			continue
		}
		_, id := splitTenantMapKey(key)
		seen[id] = true
		out = append(out, p)
	}
	f.mu.RUnlock()
	rows, _ := f.listKind("person")
	for _, raw := range rows {
		p, err := decode[model.Person](raw)
		if err != nil || p.ID == "" || seen[p.ID] {
			continue
		}
		seen[p.ID] = true
		out = append(out, p)
		f.mu.Lock()
		f.People[f.mapKey(p.ID)] = p
		f.mu.Unlock()
	}
	return out
}

func (f *Factory) authorizeDefine(callerID string) error {
	if callerID == "" {
		return nil
	}
	if f.ownerCount() == 0 {
		return nil
	}
	person, err := f.person(callerID)
	if err != nil {
		return f.refuse("Define", "only an owner can add actors or modify roles")
	}
	if !contains(person.Authorities, "owner") {
		return f.refuse("Define", "only an owner can add actors or modify roles")
	}
	return nil
}

func canSubmitFeedback(person model.Person) bool {
	return len(person.Authorities) > 0
}
