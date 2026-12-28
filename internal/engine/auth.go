package engine

import (
	"os"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/auth"
	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
)

const sessionTTL = 12 * time.Hour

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
	secret, err := f.SessionSecret()
	if err != nil {
		return "", err
	}
	sessionID := ids.New("ses")
	now := f.Clock.Now()
	expires := clock.Format(now.Add(sessionTTL).UTC())
	cookie := auth.SignSession(secret, sessionID)
	if err := f.Store.PutSession(sessionID, actorID, auth.HashToken(cookie), expires, f.Clock.NowISO()); err != nil {
		return "", err
	}
	return cookie, nil
}

func (f *Factory) AuthenticateSession(cookie string) (model.Person, string, error) {
	secret, err := f.SessionSecret()
	if err != nil {
		return model.Person{}, "", err
	}
	sessionID, ok := auth.ParseSession(secret, cookie)
	if !ok {
		return model.Person{}, "", errs.Refuse("unauthenticated")
	}
	actorID, tokenHash, expiresAt, err := f.Store.GetSession(sessionID)
	if err != nil {
		return model.Person{}, "", err
	}
	if actorID == "" || tokenHash != auth.HashToken(cookie) {
		return model.Person{}, "", errs.Refuse("unauthenticated")
	}
	if expiresAt != "" && clock.After(f.Clock.NowISO(), expiresAt) {
		_ = f.Store.DeleteSession(sessionID)
		return model.Person{}, "", errs.Refuse("unauthenticated")
	}
	person, err := f.person(actorID)
	return person, sessionID, err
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
	ownerID, err := f.ensureBootstrapOwner()
	if err != nil {
		return "", false, err
	}
	if env := strings.TrimSpace(os.Getenv(auth.BootstrapEnv)); env != "" {
		if err := f.SetActorToken(ownerID, env); err != nil {
			return "", false, err
		}
		return env, false, nil
	}
	n, err := f.Store.CredentialCount()
	if err != nil {
		return "", false, err
	}
	if n > 0 {
		return "", false, nil
	}
	token, err = f.IssueToken(ownerID)
	if err != nil {
		return "", false, err
	}
	return token, true, nil
}

func (f *Factory) ensureBootstrapOwner() (string, error) {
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
	for _, p := range f.allPeople() {
		if contains(p.Authorities, "owner") {
			return p.ID
		}
	}
	return ""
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
	for id, p := range f.People {
		seen[id] = true
		out = append(out, p)
	}
	f.mu.RUnlock()
	rows, _ := f.Store.All("person")
	for _, raw := range rows {
		p, err := decode[model.Person](raw)
		if err != nil || p.ID == "" || seen[p.ID] {
			continue
		}
		seen[p.ID] = true
		out = append(out, p)
		f.mu.Lock()
		f.People[p.ID] = p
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

func speakerAuthority(person model.Person) string {
	best := ""
	bestRank := -1
	for _, authority := range person.Authorities {
		rank := authorityRank(authority)
		if rank > bestRank {
			best = authority
			bestRank = rank
		}
	}
	if best == "" && len(person.Authorities) > 0 {
		return person.Authorities[0]
	}
	return best
}

func authorityRank(authority string) int {
	switch authority {
	case "owner", "policy":
		return 3
	case "expert":
		return 2
	case "clerk":
		return 1
	default:
		return 0
	}
}

func canSubmitFeedback(person model.Person) bool {
	return len(person.Authorities) > 0
}
