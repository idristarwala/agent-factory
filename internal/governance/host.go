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

// Host is the engine surface governance needs: persistence helpers, model
// routing, budgets, and the operations that stay on the factory.
type Host interface {
	Store() *store.Store
	Clock() clock.Clock
	RuleMu() *sync.Mutex
	People() map[string]model.Person
	RememberPerson(person model.Person)
	LockPeople()
	UnlockPeople()

	Provider() providers.Provider
	Roles() providers.RoleSet
	ArbiterProvider() providers.Provider
	ArbiterTimeout() time.Duration
	ProviderFor(role string) providers.Provider

	Save(kind, id string, obj any) error
	Event(kind string, payload map[string]any)
	Refuse(op, reason string) error
	GetDomain(id string) (model.Domain, error)
	GetCase(id string) (model.Case, error)
	GetLesson(id string) (model.Lesson, error)
	GetConfig(id string) (model.Configuration, error)
	GetProposal(id string) (model.Proposal, error)
	GetAction(id string) (model.Action, error)
	Person(id string) (model.Person, error)
	FindDomain(kind, domainID string) ([]map[string]any, error)
	ListKind(kind string) ([]map[string]any, error)

	CallContext(caseID string) context.Context
	WithRolePrompt(domainID, role, instructions string) string
	RecordModelCall(domainID, role string, provider providers.Provider, resp providers.Response)
	ReserveBudget(domainID string, amount float64) (string, error)
	SnapshotFacts(ctx context.Context, snapshotID string) ([]model.Evidence, error)
	CaseFacts(c model.Case) ([]model.Evidence, error)

	NewConfiguration(d model.Domain, parent *model.Configuration, lessons []string) model.Configuration
	PauseLessonAs(lessonID, actor, reason string) (map[string]any, error)
	FlagPaused(lessonID, configurationID, flag, reason string) map[string]any
	SettleConflict(conflictID, actorID, winner, reason string) (map[string]any, error)
	RecordLessonConflict(lesson, other model.Lesson)

	SessionSecret() (string, error)
	Authorize(previewID, actorID string, hours float64, standingID, secondActor string) (model.Authorization, error)
	Cosign(authID, actorID string) (model.Authorization, error)
	ApplyForceOverride(kind, subjectID, actorID, reason string, payload map[string]any) (any, error)

	DecidePinned(proposalID, actorID, verdict, comment, standingID string, fieldDecisions []model.FieldDecision, pin bool, pinReason string) (model.Decision, error)
	PinConflictsFor(c model.Case, d model.Domain, answer any, fields []model.FieldProposal) ([]model.PinConflict, error)
	ProposalVersion(prop model.Proposal) string
	ValidDecisionVerdict(verdict string) bool

	PostCriticChallenge(caseID, actor, body string) error
	CriticFixture() *model.CriticFixture
	SetCriticFixture(fixture *model.CriticFixture)
	LastCriticContext() model.CriticContext
	SetLastCriticContext(ctx model.CriticContext)
	LockCritic()
	UnlockCritic()

	StewardLive() bool
	AskAboutRules(ctx context.Context, d model.Domain, role, purpose string, extra map[string]any, known []model.Lesson) (map[string]any, error)
}

// Service runs trust, arbiter, critic, rules, approvals, and standing permissions.
type Service struct {
	Host Host
}

func (s *Service) store() *store.Store {
	if s == nil || s.Host == nil {
		return nil
	}
	return s.Host.Store()
}

func (s *Service) clock() clock.Clock {
	if s == nil || s.Host == nil {
		return nil
	}
	return s.Host.Clock()
}

func (s *Service) save(kind, id string, obj any) error { return s.Host.Save(kind, id, obj) }
func (s *Service) event(kind string, payload map[string]any) {
	s.Host.Event(kind, payload)
}
func (s *Service) refuse(op, reason string) error { return s.Host.Refuse(op, reason) }
func (s *Service) getDomain(id string) (model.Domain, error) {
	return s.Host.GetDomain(id)
}
func (s *Service) getCase(id string) (model.Case, error) { return s.Host.GetCase(id) }
func (s *Service) getLesson(id string) (model.Lesson, error) {
	return s.Host.GetLesson(id)
}
func (s *Service) getConfig(id string) (model.Configuration, error) {
	return s.Host.GetConfig(id)
}
func (s *Service) getProposal(id string) (model.Proposal, error) {
	return s.Host.GetProposal(id)
}
func (s *Service) getAction(id string) (model.Action, error) { return s.Host.GetAction(id) }
func (s *Service) person(id string) (model.Person, error)    { return s.Host.Person(id) }
func (s *Service) findDomain(kind, domainID string) ([]map[string]any, error) {
	return s.Host.FindDomain(kind, domainID)
}
func (s *Service) listKind(kind string) ([]map[string]any, error) {
	return s.Host.ListKind(kind)
}
func (s *Service) callContext(caseID string) context.Context { return s.Host.CallContext(caseID) }
func (s *Service) withRolePrompt(domainID, role, instructions string) string {
	return s.Host.WithRolePrompt(domainID, role, instructions)
}
func (s *Service) recordModelCall(domainID, role string, provider providers.Provider, resp providers.Response) {
	s.Host.RecordModelCall(domainID, role, provider, resp)
}
func (s *Service) ReserveBudget(domainID string, amount float64) (string, error) {
	return s.Host.ReserveBudget(domainID, amount)
}
func (s *Service) snapshotFacts(ctx context.Context, snapshotID string) ([]model.Evidence, error) {
	return s.Host.SnapshotFacts(ctx, snapshotID)
}
func (s *Service) newConfiguration(d model.Domain, parent *model.Configuration, lessons []string) model.Configuration {
	return s.Host.NewConfiguration(d, parent, lessons)
}
func (s *Service) pauseLessonAs(lessonID, actor, reason string) (map[string]any, error) {
	return s.Host.PauseLessonAs(lessonID, actor, reason)
}
func (s *Service) flagPaused(lessonID, configurationID, flag, reason string) map[string]any {
	return s.Host.FlagPaused(lessonID, configurationID, flag, reason)
}
func (s *Service) SettleConflict(conflictID, actorID, winner, reason string) (map[string]any, error) {
	return s.Host.SettleConflict(conflictID, actorID, winner, reason)
}
func (s *Service) recordLessonConflict(lesson, other model.Lesson) {
	s.Host.RecordLessonConflict(lesson, other)
}
func (s *Service) SessionSecret() (string, error) { return s.Host.SessionSecret() }
func (s *Service) Authorize(previewID, actorID string, hours float64, standingID, secondActor string) (model.Authorization, error) {
	return s.Host.Authorize(previewID, actorID, hours, standingID, secondActor)
}
func (s *Service) Cosign(authID, actorID string) (model.Authorization, error) {
	return s.Host.Cosign(authID, actorID)
}
func (s *Service) ProviderFor(role string) providers.Provider {
	if s == nil || s.Host == nil {
		return nil
	}
	return s.Host.ProviderFor(role)
}
func (s *Service) DecidePinned(proposalID, actorID, verdict, comment, standingID string, fieldDecisions []model.FieldDecision, pin bool, pinReason string) (model.Decision, error) {
	return s.Host.DecidePinned(proposalID, actorID, verdict, comment, standingID, fieldDecisions, pin, pinReason)
}
func (s *Service) pinConflictsFor(c model.Case, d model.Domain, answer any, fields []model.FieldProposal) ([]model.PinConflict, error) {
	return s.Host.PinConflictsFor(c, d, answer, fields)
}
func (s *Service) proposalVersion(prop model.Proposal) string {
	return s.Host.ProposalVersion(prop)
}
func validDecisionVerdict(verdict string) bool {
	return verdict == "accept" || verdict == "reject"
}
func (s *Service) stewardLive() bool { return s.Host.StewardLive() }
func (s *Service) askAboutRules(ctx context.Context, d model.Domain, role, purpose string, extra map[string]any, known []model.Lesson) (map[string]any, error) {
	return s.Host.AskAboutRules(ctx, d, role, purpose, extra, known)
}
func (s *Service) askForRules(ctx context.Context, d model.Domain, purpose string, extra map[string]any, known []model.Lesson) (map[string]any, error) {
	return s.askAboutRules(ctx, d, "steward", purpose, extra, known)
}

// Exported policy helpers used by the engine runtime.
func NormalizeTrustLadder(cfg model.TrustLadderConfig) model.TrustLadderConfig {
	return normalizeTrustLadder(cfg)
}
func NormalizeCritic(cfg model.CriticConfig) model.CriticConfig { return normalizeCritic(cfg) }
func SameRule(a, b model.Lesson) bool                           { return sameRule(a, b) }
func TrustLadderActive(d model.Domain) bool                     { return trustLadderActive(d) }
func DeclaredToolTier(d model.Domain, toolName string) string {
	return declaredToolTier(d, toolName)
}
func RuleState(lesson model.Lesson) string { return ruleState(lesson) }
func WithRules(instructions string, applicable []model.Lesson) string {
	return withRules(instructions, applicable)
}
func RuleStatements(rules []model.Lesson) []string  { return ruleStatements(rules) }
func AboutTeam(rules []model.Lesson) []model.Lesson { return aboutTeam(rules) }
func RuleVerdict(fixed, broken, compared int, helpAlpha float64) string {
	return ruleVerdict(fixed, broken, compared, helpAlpha)
}
func TestsAgainst(rule model.Lesson, d model.Domain, impact model.RuleImpact) string {
	return testsAgainst(rule, d, impact)
}
func ActionLooksDestructive(d model.Domain, action model.Action, content map[string]any) bool {
	return actionLooksDestructive(d, action, content)
}
func ToolLooksDestructive(d model.Domain, toolName string, args map[string]any) bool {
	return toolLooksDestructive(d, toolName, args)
}

// DestructiveProposal is the action the arbiter must judge.
type DestructiveProposal = destructiveProposal

// ErrNeedsApproval is returned when a person must approve a destructive action.
var ErrNeedsApproval = errNeedsApproval

const DefaultTrustAgent = defaultTrustAgent
const RulePending = rulePending
const RuleActor = ruleActor
