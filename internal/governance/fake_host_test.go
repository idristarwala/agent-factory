package governance

import (
	"context"
	"sync"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/store"
)

type fakeHost struct {
	store       *store.Store
	clock       clock.Clock
	ruleMu      sync.Mutex
	people      map[string]model.Person
	provider    providers.Provider
	roles       providers.RoleSet
	arbiter     providers.Provider
	timeout     time.Duration
	events      []map[string]any
	domains     map[string]model.Domain
	cases       map[string]model.Case
	lessons     map[string]model.Lesson
	configs     map[string]model.Configuration
	fixture     *model.CriticFixture
	lastCritic  model.CriticContext
	criticMu    sync.Mutex
	stewardLive bool
	ask         func(role, purpose string, extra map[string]any) (map[string]any, error)
}

func newFakeHost(tStore *store.Store) *fakeHost {
	return &fakeHost{
		store:   tStore,
		clock:   clock.NewFrozen(),
		people:  map[string]model.Person{},
		domains: map[string]model.Domain{},
		cases:   map[string]model.Case{},
		lessons: map[string]model.Lesson{},
		configs: map[string]model.Configuration{},
	}
}

func (h *fakeHost) Store() *store.Store             { return h.store }
func (h *fakeHost) Clock() clock.Clock              { return h.clock }
func (h *fakeHost) RuleMu() *sync.Mutex             { return &h.ruleMu }
func (h *fakeHost) People() map[string]model.Person { return h.people }
func (h *fakeHost) RememberPerson(person model.Person) {
	h.people[person.ID] = person
}
func (h *fakeHost) LockPeople()                  {}
func (h *fakeHost) UnlockPeople()                {}
func (h *fakeHost) Provider() providers.Provider { return h.provider }
func (h *fakeHost) Roles() providers.RoleSet     { return h.roles }
func (h *fakeHost) ArbiterProvider() providers.Provider {
	return h.arbiter
}
func (h *fakeHost) ArbiterTimeout() time.Duration { return h.timeout }
func (h *fakeHost) ProviderFor(role string) providers.Provider {
	if role == "arbiter" && h.arbiter != nil {
		return h.arbiter
	}
	if h.provider != nil {
		return h.provider
	}
	return providers.NewOffline()
}
func (h *fakeHost) Save(kind, id string, obj any) error {
	if h.store == nil {
		return nil
	}
	return h.store.Put(kind, id, obj)
}
func (h *fakeHost) Event(kind string, payload map[string]any) {
	body := map[string]any{"kind": kind}
	for k, v := range payload {
		body[k] = v
	}
	h.events = append(h.events, body)
	if h.store != nil {
		_ = h.store.AppendEvent(h.clock.NowISO(), kind, payload)
	}
}
func (h *fakeHost) Refuse(op, reason string) error {
	h.Event("refusal", map[string]any{"operation": op, "reason": reason})
	return errRefuse(reason)
}
func (h *fakeHost) GetDomain(id string) (model.Domain, error) {
	if d, ok := h.domains[id]; ok {
		return d, nil
	}
	return model.Domain{}, errRefuse("unknown domain " + id)
}
func (h *fakeHost) GetCase(id string) (model.Case, error) {
	if c, ok := h.cases[id]; ok {
		return c, nil
	}
	return model.Case{}, errRefuse("unknown case " + id)
}
func (h *fakeHost) GetLesson(id string) (model.Lesson, error) {
	if l, ok := h.lessons[id]; ok {
		return l, nil
	}
	if h.store != nil {
		raw, _ := h.store.Get("lesson", id)
		if raw != nil {
			return decode[model.Lesson](raw)
		}
	}
	return model.Lesson{}, errRefuse("unknown lesson " + id)
}
func (h *fakeHost) GetConfig(id string) (model.Configuration, error) {
	if c, ok := h.configs[id]; ok {
		return c, nil
	}
	return model.Configuration{}, errRefuse("unknown configuration " + id)
}
func (h *fakeHost) GetProposal(id string) (model.Proposal, error) {
	return model.Proposal{}, errRefuse("unknown proposal " + id)
}
func (h *fakeHost) GetAction(id string) (model.Action, error) {
	return model.Action{}, errRefuse("unknown action " + id)
}
func (h *fakeHost) Person(id string) (model.Person, error) {
	if p, ok := h.people[id]; ok {
		return p, nil
	}
	return model.Person{}, errRefuse("unknown actor")
}
func (h *fakeHost) FindDomain(kind, domainID string) ([]map[string]any, error) {
	if h.store == nil {
		return nil, nil
	}
	return h.store.Find(kind, "domain_id", domainID)
}
func (h *fakeHost) ListKind(kind string) ([]map[string]any, error) {
	if h.store == nil {
		return nil, nil
	}
	return h.store.List(kind, 0, 0)
}
func (h *fakeHost) CallContext(string) context.Context { return context.Background() }
func (h *fakeHost) WithRolePrompt(_, _, instructions string) string {
	return instructions
}
func (h *fakeHost) RecordModelCall(string, string, providers.Provider, providers.Response) {}
func (h *fakeHost) ReserveBudget(string, float64) (string, error)                          { return "res-1", nil }
func (h *fakeHost) SnapshotFacts(context.Context, string) ([]model.Evidence, error) {
	return nil, nil
}
func (h *fakeHost) CaseFacts(model.Case) ([]model.Evidence, error) { return nil, nil }
func (h *fakeHost) NewConfiguration(d model.Domain, parent *model.Configuration, lessons []string) model.Configuration {
	cfg := model.Configuration{ID: "cfg-next", DomainID: d.ID, ActiveLessonIDs: lessons, Version: 2}
	if parent != nil {
		cfg.Version = parent.Version + 1
	}
	h.configs[cfg.ID] = cfg
	return cfg
}
func (h *fakeHost) PauseLessonAs(lessonID, actor, reason string) (map[string]any, error) {
	lesson, err := h.GetLesson(lessonID)
	if err != nil {
		return nil, err
	}
	lesson.State = model.LessonPaused
	markPaused(&lesson, actor, reason)
	h.lessons[lessonID] = lesson
	return map[string]any{"lesson_id": lessonID}, h.Save("lesson", lessonID, lesson)
}
func (h *fakeHost) FlagPaused(string, string, string, string) map[string]any { return nil }
func (h *fakeHost) SettleConflict(string, string, string, string) (map[string]any, error) {
	return map[string]any{}, nil
}
func (h *fakeHost) RecordLessonConflict(model.Lesson, model.Lesson) {}
func (h *fakeHost) SessionSecret() (string, error)                  { return "secret", nil }
func (h *fakeHost) Authorize(string, string, float64, string, string) (model.Authorization, error) {
	return model.Authorization{ID: "auth-1", CreatedAt: h.clock.NowISO()}, nil
}
func (h *fakeHost) Cosign(string, string) (model.Authorization, error) {
	return model.Authorization{ID: "auth-1"}, nil
}
func (h *fakeHost) ApplyForceOverride(string, string, string, string, map[string]any) (any, error) {
	return "ok", nil
}
func (h *fakeHost) DecidePinned(string, string, string, string, string, []model.FieldDecision, bool, string) (model.Decision, error) {
	return model.Decision{ID: "dec-1"}, nil
}
func (h *fakeHost) PinConflictsFor(model.Case, model.Domain, any, []model.FieldProposal) ([]model.PinConflict, error) {
	return nil, nil
}
func (h *fakeHost) ProposalVersion(prop model.Proposal) string { return prop.ID }
func (h *fakeHost) ValidDecisionVerdict(verdict string) bool {
	return verdict == "accept" || verdict == "reject"
}
func (h *fakeHost) PostCriticChallenge(string, string, string) error { return nil }
func (h *fakeHost) CriticFixture() *model.CriticFixture              { return h.fixture }
func (h *fakeHost) SetCriticFixture(fixture *model.CriticFixture)    { h.fixture = fixture }
func (h *fakeHost) LastCriticContext() model.CriticContext           { return h.lastCritic }
func (h *fakeHost) SetLastCriticContext(ctx model.CriticContext)     { h.lastCritic = ctx }
func (h *fakeHost) LockCritic()                                      { h.criticMu.Lock() }
func (h *fakeHost) UnlockCritic()                                    { h.criticMu.Unlock() }
func (h *fakeHost) StewardLive() bool                                { return h.stewardLive }
func (h *fakeHost) AskAboutRules(_ context.Context, _ model.Domain, role, purpose string, extra map[string]any, _ []model.Lesson) (map[string]any, error) {
	if h.ask != nil {
		return h.ask(role, purpose, extra)
	}
	return map[string]any{"is_rule": false}, nil
}

type refuseError string

func (e refuseError) Error() string { return string(e) }
func errRefuse(reason string) error { return refuseError(reason) }

func serviceWith(h *fakeHost) *Service { return &Service{Host: h} }
