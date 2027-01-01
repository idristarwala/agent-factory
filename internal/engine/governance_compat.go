package engine

import (
	"context"
	"sync"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/governance"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/store"
)

type factoryGovernanceHost struct{ f *Factory }

func (h factoryGovernanceHost) Store() *store.Store {
	if h.f == nil {
		return nil
	}
	return h.f.Store
}
func (h factoryGovernanceHost) Clock() clock.Clock {
	if h.f == nil {
		return nil
	}
	return h.f.Clock
}
func (h factoryGovernanceHost) RuleMu() *sync.Mutex { return h.f.ruleMu }
func (h factoryGovernanceHost) People() map[string]model.Person {
	return h.f.People
}
func (h factoryGovernanceHost) RememberPerson(person model.Person) {
	h.f.mu.Lock()
	h.f.People[person.ID] = person
	h.f.mu.Unlock()
}
func (h factoryGovernanceHost) LockPeople()   { h.f.mu.Lock() }
func (h factoryGovernanceHost) UnlockPeople() { h.f.mu.Unlock() }
func (h factoryGovernanceHost) Provider() providers.Provider {
	if h.f == nil {
		return nil
	}
	return h.f.Provider
}
func (h factoryGovernanceHost) Roles() providers.RoleSet {
	if h.f == nil {
		return providers.RoleSet{}
	}
	return h.f.Roles
}
func (h factoryGovernanceHost) ArbiterProvider() providers.Provider {
	if h.f == nil {
		return nil
	}
	return h.f.ArbiterProvider
}
func (h factoryGovernanceHost) ArbiterTimeout() time.Duration {
	if h.f == nil {
		return 0
	}
	return h.f.ArbiterTimeout
}
func (h factoryGovernanceHost) ProviderFor(role string) providers.Provider {
	return h.f.ProviderFor(role)
}
func (h factoryGovernanceHost) Save(kind, id string, obj any) error { return h.f.save(kind, id, obj) }
func (h factoryGovernanceHost) Event(kind string, payload map[string]any) {
	h.f.event(kind, payload)
}
func (h factoryGovernanceHost) Refuse(op, reason string) error { return h.f.refuse(op, reason) }
func (h factoryGovernanceHost) GetDomain(id string) (model.Domain, error) {
	return h.f.getDomain(id)
}
func (h factoryGovernanceHost) GetCase(id string) (model.Case, error) { return h.f.getCase(id) }
func (h factoryGovernanceHost) GetLesson(id string) (model.Lesson, error) {
	return h.f.getLesson(id)
}
func (h factoryGovernanceHost) GetConfig(id string) (model.Configuration, error) {
	return h.f.getConfig(id)
}
func (h factoryGovernanceHost) GetProposal(id string) (model.Proposal, error) {
	return h.f.getProposal(id)
}
func (h factoryGovernanceHost) GetAction(id string) (model.Action, error) {
	return h.f.getAction(id)
}
func (h factoryGovernanceHost) Person(id string) (model.Person, error) { return h.f.person(id) }
func (h factoryGovernanceHost) FindDomain(kind, domainID string) ([]map[string]any, error) {
	return h.f.findDomain(kind, domainID)
}
func (h factoryGovernanceHost) ListKind(kind string) ([]map[string]any, error) {
	return h.f.listKind(kind)
}
func (h factoryGovernanceHost) CallContext(caseID string) context.Context {
	return h.f.callContext(caseID)
}
func (h factoryGovernanceHost) WithRolePrompt(domainID, role, instructions string) string {
	return h.f.withRolePrompt(domainID, role, instructions)
}
func (h factoryGovernanceHost) RecordModelCall(domainID, role string, provider providers.Provider, resp providers.Response) {
	h.f.recordModelCall(domainID, role, provider, resp)
}
func (h factoryGovernanceHost) ReserveBudget(domainID string, amount float64) (string, error) {
	return h.f.ReserveBudget(domainID, amount)
}
func (h factoryGovernanceHost) SnapshotFacts(ctx context.Context, snapshotID string) ([]model.Evidence, error) {
	return h.f.snapshotFacts(ctx, snapshotID)
}
func (h factoryGovernanceHost) CaseFacts(c model.Case) ([]model.Evidence, error) {
	if c.SnapshotID == "" {
		return nil, nil
	}
	return h.f.snapshotFacts(liveContext(), c.SnapshotID)
}
func (h factoryGovernanceHost) NewConfiguration(d model.Domain, parent *model.Configuration, lessons []string) model.Configuration {
	return h.f.newConfiguration(d, parent, lessons)
}
func (h factoryGovernanceHost) PauseLessonAs(lessonID, actor, reason string) (map[string]any, error) {
	return h.f.pauseLessonAs(lessonID, actor, reason)
}
func (h factoryGovernanceHost) FlagPaused(lessonID, configurationID, flag, reason string) map[string]any {
	return h.f.flagPaused(lessonID, configurationID, flag, reason)
}
func (h factoryGovernanceHost) SettleConflict(conflictID, actorID, winner, reason string) (map[string]any, error) {
	return h.f.SettleConflict(conflictID, actorID, winner, reason)
}
func (h factoryGovernanceHost) RecordLessonConflict(lesson, other model.Lesson) {
	h.f.recordLessonConflict(lesson, other)
}
func (h factoryGovernanceHost) SessionSecret() (string, error) { return h.f.SessionSecret() }
func (h factoryGovernanceHost) Authorize(previewID, actorID string, hours float64, standingID, secondActor string) (model.Authorization, error) {
	return h.f.Authorize(previewID, actorID, hours, standingID, secondActor)
}
func (h factoryGovernanceHost) Cosign(authID, actorID string) (model.Authorization, error) {
	return h.f.Cosign(authID, actorID)
}
func (h factoryGovernanceHost) ApplyForceOverride(kind, subjectID, actorID, reason string, payload map[string]any) (any, error) {
	switch kind {
	case "activate_lesson":
		consented := stringSlice(payload["consented_case_ids"])
		return h.f.ActivateLessonForceReason(subjectID, actorID, consented, true, reason)
	case "promote_specialists":
		return h.f.PromoteSpecialists(subjectID, actorID, reason, true)
	default:
		return nil, h.f.refuse("override", "unknown override kind")
	}
}
func (h factoryGovernanceHost) DecidePinned(proposalID, actorID, verdict, comment, standingID string, fieldDecisions []model.FieldDecision, pin bool, pinReason string) (model.Decision, error) {
	return h.f.DecidePinned(proposalID, actorID, verdict, comment, standingID, fieldDecisions, pin, pinReason)
}
func (h factoryGovernanceHost) PinConflictsFor(c model.Case, d model.Domain, answer any, fields []model.FieldProposal) ([]model.PinConflict, error) {
	return h.f.pinConflictsFor(c, d, answer, fields)
}
func (h factoryGovernanceHost) ProposalVersion(prop model.Proposal) string {
	return proposalVersion(prop)
}
func (h factoryGovernanceHost) ValidDecisionVerdict(verdict string) bool {
	return validDecisionVerdict(verdict)
}
func (h factoryGovernanceHost) PostCriticChallenge(caseID, actor, body string) error {
	_, err := h.f.PostBoardMessage(caseID, BoardPostInput{ActorID: actor, AuthorRole: "critic", Kind: "challenge", Body: body})
	return err
}
func (h factoryGovernanceHost) CriticFixture() *model.CriticFixture { return h.f.CriticFixture }
func (h factoryGovernanceHost) SetCriticFixture(fixture *model.CriticFixture) {
	h.f.CriticFixture = fixture
}
func (h factoryGovernanceHost) LastCriticContext() model.CriticContext { return h.f.lastCriticContext }
func (h factoryGovernanceHost) SetLastCriticContext(ctx model.CriticContext) {
	h.f.lastCriticContext = ctx
}
func (h factoryGovernanceHost) LockCritic() {
	if h.f.criticMu != nil {
		h.f.criticMu.Lock()
	}
}
func (h factoryGovernanceHost) UnlockCritic() {
	if h.f.criticMu != nil {
		h.f.criticMu.Unlock()
	}
}
func (h factoryGovernanceHost) StewardLive() bool { return h.f.stewardLive() }
func (h factoryGovernanceHost) AskAboutRules(ctx context.Context, d model.Domain, role, purpose string, extra map[string]any, known []model.Lesson) (map[string]any, error) {
	return h.f.askAboutRules(ctx, d, role, purpose, extra, known)
}

func (f *Factory) gov() *governance.Service {
	return &governance.Service{Host: factoryGovernanceHost{f: f}}
}

func (f *Factory) caseFacts(c model.Case) ([]model.Evidence, error) {
	return factoryGovernanceHost{f: f}.CaseFacts(c)
}

type BulkDecideItem = governance.BulkDecideItem
type destructiveProposal = governance.DestructiveProposal

var errNeedsApproval = governance.ErrNeedsApproval

const defaultTrustAgent = governance.DefaultTrustAgent
const rulePending = governance.RulePending
const ruleActor = governance.RuleActor
const ruleAlpha = 0.05

func domainGovernanceMode(d model.Domain) string { return governance.DomainGovernanceMode(d) }
func deferredFallback(d model.Domain) string     { return governance.DeferredFallback(d) }
func deferredTimeout(d model.Domain) time.Duration {
	return governance.DeferredTimeout(d)
}
func normalizeTrustLadder(cfg model.TrustLadderConfig) model.TrustLadderConfig {
	return governance.NormalizeTrustLadder(cfg)
}
func trustLadderActive(d model.Domain) bool { return governance.TrustLadderActive(d) }
func declaredToolTier(d model.Domain, toolName string) string {
	return governance.DeclaredToolTier(d, toolName)
}
func ruleState(lesson model.Lesson) string { return governance.RuleState(lesson) }
func withRules(instructions string, applicable []model.Lesson) string {
	return governance.WithRules(instructions, applicable)
}
func ruleStatements(rules []model.Lesson) []string { return governance.RuleStatements(rules) }
func aboutTeam(rules []model.Lesson) []model.Lesson {
	return governance.AboutTeam(rules)
}
func ruleVerdict(fixed, broken, compared int, helpAlpha float64) string {
	return governance.RuleVerdict(fixed, broken, compared, helpAlpha)
}
func testsAgainst(rule model.Lesson, d model.Domain, impact model.RuleImpact) string {
	return governance.TestsAgainst(rule, d, impact)
}
func actionLooksDestructive(d model.Domain, action model.Action, content map[string]any) bool {
	return governance.ActionLooksDestructive(d, action, content)
}
func toolLooksDestructive(d model.Domain, toolName string, args map[string]any) bool {
	return governance.ToolLooksDestructive(d, toolName, args)
}
func agentsDecide(d model.Domain) bool {
	return domainGovernanceMode(d) == model.GovernanceAutonomous
}
func sameRule(a, b model.Lesson) bool {
	return governance.SameRule(a, b)
}
func normalizeCritic(cfg model.CriticConfig) model.CriticConfig {
	return governance.NormalizeCritic(cfg)
}

func (f *Factory) currentToolTier(d model.Domain, agentID, toolName string) string {
	return f.gov().CurrentToolTier(d, agentID, toolName)
}
func (f *Factory) ToolTier(domainID, agentID, toolName string) (string, error) {
	return f.gov().ToolTier(domainID, agentID, toolName)
}
func (f *Factory) ListToolTrust(domainID string) ([]model.ToolTrustRecord, error) {
	return f.gov().ListToolTrust(domainID)
}
func (f *Factory) ListTierChanges(domainID string) ([]model.ToolTierChange, error) {
	return f.gov().ListTierChanges(domainID)
}
func (f *Factory) RecordToolOutcome(domainID, agentID, toolName, outcome string) (model.ToolTrustRecord, error) {
	return f.gov().RecordToolOutcome(domainID, agentID, toolName, outcome)
}
func (f *Factory) applyToolOutcome(d model.Domain, agentID, toolName, outcome string) (model.ToolTrustRecord, error) {
	return f.gov().ApplyToolOutcome(d, agentID, toolName, outcome)
}
func (f *Factory) enforceNeverAndNotYet(d model.Domain, agentID, toolName string) error {
	return f.gov().EnforceNeverAndNotYet(d, agentID, toolName)
}
func (f *Factory) scanToolSecrets(d model.Domain, toolName string, payload any) ([]model.SecretFinding, any, error) {
	return f.gov().ScanToolSecrets(d, toolName, payload)
}
func (f *Factory) requireDestructiveApproval(ctx context.Context, c model.Case, d model.Domain, proposal destructiveProposal) error {
	return f.gov().RequireDestructiveApproval(ctx, c, d, proposal)
}
func (f *Factory) destructiveToolGate(ctx context.Context, c model.Case, d model.Domain, toolName string, args map[string]any) (map[string]any, error) {
	return f.gov().DestructiveToolGate(ctx, c, d, toolName, args)
}
func (f *Factory) destructiveExecuteGate(c model.Case, d model.Domain, action model.Action, content map[string]any) error {
	return f.gov().DestructiveExecuteGate(c, d, action, content)
}
func (f *Factory) arbitrateDestructive(ctx context.Context, c model.Case, d model.Domain, proposal destructiveProposal) error {
	return f.gov().ArbitrateDestructive(ctx, c, d, proposal)
}

func (f *Factory) classifyActionRisk(d model.Domain, action model.Action, content map[string]any, toolName string) (bool, bool, string) {
	return f.gov().ClassifyActionRisk(d, action, content, toolName)
}
func (f *Factory) SetCriticFixture(fixture *model.CriticFixture) { f.gov().SetCriticFixture(fixture) }
func (f *Factory) LastCriticInput() model.CriticContext          { return f.gov().LastCriticInput() }
func (f *Factory) ReviewProposedAction(c model.Case, d model.Domain, action model.Action, content map[string]any, toolName, plan string) (model.CriticReview, error) {
	return f.gov().ReviewProposedAction(c, d, action, content, toolName, plan)
}
func (f *Factory) CaseForCritic(id string) (model.Case, error) { return f.gov().CaseForCritic(id) }
func (f *Factory) DomainForCritic(id string) (model.Domain, error) {
	return f.gov().DomainForCritic(id)
}
func (f *Factory) ActionForCritic(id string) (model.Action, error) {
	return f.gov().ActionForCritic(id)
}
func (f *Factory) ListCriticReviews(caseID string) ([]model.CriticReview, error) {
	return f.gov().ListCriticReviews(caseID)
}
func (f *Factory) GetCriticReview(id string) (model.CriticReview, error) {
	return f.gov().GetCriticReview(id)
}
func (f *Factory) ApproveCriticReview(id, actorID string) (model.CriticReview, error) {
	return f.gov().ApproveCriticReview(id, actorID)
}
func (f *Factory) gateCriticForExecute(c model.Case, d model.Domain, action model.Action, content map[string]any) error {
	return f.gov().GateCriticForExecute(c, d, action, content)
}
func (f *Factory) gateCriticForTool(c model.Case, d model.Domain, toolName string, args map[string]any) (map[string]any, error) {
	return f.gov().GateCriticForTool(c, d, toolName, args)
}

func (f *Factory) ListRules(domainID string) ([]model.Rule, error) {
	return f.gov().ListRules(domainID)
}
func (f *Factory) domainRules(domainID string) ([]model.Lesson, error) {
	return f.gov().DomainRules(domainID)
}
func (f *Factory) ruleView(lesson model.Lesson) model.Rule { return f.gov().RuleView(lesson) }
func (f *Factory) ruleRef(lesson model.Lesson) model.RuleRef {
	return f.gov().RuleRef(lesson)
}
func (f *Factory) ruleRefs(lessonIDs []string) []model.RuleRef { return f.gov().RuleRefs(lessonIDs) }
func (f *Factory) activeRules(d model.Domain) []model.Lesson   { return f.gov().ActiveRules(d) }
func (f *Factory) activeRuleStatements(domainID string) []string {
	return f.gov().ActiveRuleStatements(domainID)
}
func (f *Factory) requireRuleAuthority(actorID string, d model.Domain) error {
	return f.gov().RequireRuleAuthority(actorID, d)
}
func (f *Factory) canSetRules(actorID string, d model.Domain) bool {
	return f.gov().CanSetRules(actorID, d)
}
func (f *Factory) SupplyRule(ctx context.Context, domainID, actorID, words string) (model.Rule, error) {
	return f.gov().SupplyRule(ctx, domainID, actorID, words)
}
func (f *Factory) suppliedRule(ctx context.Context, d model.Domain, actorID, words string, known []model.Lesson) (model.Lesson, error) {
	return f.gov().SuppliedRule(ctx, d, actorID, words, known)
}
func (f *Factory) adoptSuppliedRule(lesson model.Lesson) (model.Lesson, error) {
	return f.gov().AdoptSuppliedRule(lesson)
}
func (f *Factory) rulesInPlay(d model.Domain) []model.Lesson { return f.gov().RulesInPlay(d) }
func (f *Factory) keepRead(lesson model.Lesson, known []model.Lesson, report *model.RuleReport) error {
	return f.gov().KeepRead(lesson, known, report)
}
func (f *Factory) ApproveRule(ruleID, actorID, reason string) (model.Rule, error) {
	return f.gov().ApproveRule(ruleID, actorID, reason)
}
func (f *Factory) PauseRule(ruleID, actorID string) (model.Rule, error) {
	return f.gov().PauseRule(ruleID, actorID)
}
func (f *Factory) switchOnRule(lesson model.Lesson, actorID string) (model.Lesson, error) {
	return f.gov().SwitchOnRule(lesson, actorID)
}
func (f *Factory) ruleConflict(lesson model.Lesson, leaving ...string) (model.Lesson, bool) {
	return f.gov().RuleConflict(lesson, leaving...)
}
func (f *Factory) holdForConflict(lesson, other model.Lesson) (model.Lesson, error) {
	return f.gov().HoldForConflict(lesson, other)
}
func (f *Factory) settleRules(conflict map[string]any, winnerID, actorID, reason string) error {
	return f.gov().SettleRules(conflict, winnerID, actorID, reason)
}
func (f *Factory) CaseDomain(caseID string) (string, error) { return f.gov().CaseDomain(caseID) }
func (f *Factory) ChooseRule(ruleID, actorID, reason string) (model.Rule, error) {
	return f.gov().ChooseRule(ruleID, actorID, reason)
}
func (f *Factory) closeConflict(rule model.Lesson, won bool, actorID, reason string) error {
	return f.gov().CloseConflict(rule, won, actorID, reason)
}
func (f *Factory) LocalOwner() (string, error) { return f.gov().LocalOwner() }
func (f *Factory) newRule(domainID, statement, source string) model.Lesson {
	return f.gov().NewRule(domainID, statement, source)
}
func (f *Factory) agentsReview(d model.Domain) bool { return f.gov().AgentsReview(d) }
func (f *Factory) askOwner(rule model.Lesson)       { f.gov().AskOwner(rule) }
func (f *Factory) reviewRules(ctx context.Context, d model.Domain, failed map[string]bool, recheck bool, report *model.RuleReport) error {
	return f.gov().ReviewRules(ctx, d, failed, recheck, report)
}

func (f *Factory) ListReviewGroups(domainID string) ([]model.ReviewGroup, error) {
	return f.gov().ListReviewGroups(domainID)
}
func (f *Factory) BulkPreview(actorID, groupKey string, proposalIDs []string) (model.BulkPreview, error) {
	return f.gov().BulkPreview(actorID, groupKey, proposalIDs)
}
func (f *Factory) BulkDecide(actorID, previewID, previewHash, verdict, comment, reason string, items []BulkDecideItem) (map[string]any, error) {
	return f.gov().BulkDecide(actorID, previewID, previewHash, verdict, comment, reason, items)
}

func (f *Factory) AuthorizeSession(previewID, actorID string, hours float64, standingID, secondActor, sessionID string) (model.Authorization, error) {
	return f.gov().AuthorizeSession(previewID, actorID, hours, standingID, secondActor, sessionID)
}
func (f *Factory) CosignSession(authID, actorID, sessionID string) (model.Authorization, error) {
	return f.gov().CosignSession(authID, actorID, sessionID)
}
func (f *Factory) DomainNeedsForceQuorum(domainID string) bool {
	return f.gov().DomainNeedsForceQuorum(domainID)
}
func (f *Factory) RequestForceOverride(kind, subjectID, domainID, actorID, sessionID, reason string, payload map[string]any) (model.ForceOverride, error) {
	return f.gov().RequestForceOverride(kind, subjectID, domainID, actorID, sessionID, reason, payload)
}
func (f *Factory) CosignForceOverride(id, actorID, sessionID string) (model.ForceOverride, any, error) {
	return f.gov().CosignForceOverride(id, actorID, sessionID)
}
func (f *Factory) ListForceOverrides(status string) ([]model.ForceOverride, error) {
	return f.gov().ListForceOverrides(status)
}

func (f *Factory) requireOwnerOrPolicy(actorID, op string) error {
	return f.gov().RequireOwnerOrPolicy(actorID, op)
}
func (f *Factory) requireDecideAuthority(actorID, op string) error {
	return f.gov().RequireDecideAuthority(actorID, op)
}
func (f *Factory) GrantStanding(grantor, domainID, caseKind, action string, min, max int, amount float64, endsAt string, errorLimit float64) (model.StandingPermission, error) {
	return f.gov().GrantStanding(grantor, domainID, caseKind, action, min, max, amount, endsAt, errorLimit)
}
func (f *Factory) getPermission(id string) (model.StandingPermission, error) {
	return f.gov().GetPermission(id)
}
func (f *Factory) matchingPermission(d model.Domain, c model.Case, action string) *model.StandingPermission {
	return f.gov().MatchingPermission(d, c, action)
}
func (f *Factory) assertPermission(perm model.StandingPermission, d model.Domain, c model.Case, action string, amount float64) error {
	return f.gov().AssertPermission(perm, d, c, action, amount)
}
func (f *Factory) RecordPermissionError(id string) (model.StandingPermission, error) {
	return f.gov().RecordPermissionError(id)
}
func (f *Factory) NoteUnfamiliarCase(id string) (model.StandingPermission, error) {
	return f.gov().NoteUnfamiliarCase(id)
}
func (f *Factory) WithdrawStanding(id, actorID string) (model.StandingPermission, error) {
	return f.gov().WithdrawStanding(id, actorID)
}
func (f *Factory) WidenStanding(id string) error { return f.gov().WidenStanding(id) }
func (f *Factory) ExtendFreedom(permissionID, actorID string) (model.StandingPermission, error) {
	return f.gov().ExtendFreedom(permissionID, actorID)
}
