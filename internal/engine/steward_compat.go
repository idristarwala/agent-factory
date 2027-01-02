package engine

import (
	"context"
	"time"

	"github.com/idristarwala/agent-factory/internal/domains"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/steward"
)

// BuildSwarmInput is all the steward needs: a goal, and past cases when there are any.
type BuildSwarmInput = steward.BuildSwarmInput

// TeamLimits are what the owner allows a steward-built team.
type TeamLimits = steward.TeamLimits

// ParseTeamLimits reads limits written as "agents=6,turns=10".
func ParseTeamLimits(text string) (TeamLimits, error) { return steward.ParseTeamLimits(text) }

type stewardDraftDomain = steward.Draft
type swarmDesign = steward.Design
type buildBudget = steward.Budget

const (
	DefaultBuildLimitEnv  = steward.DefaultBuildLimitEnv
	DefaultBuildTokensEnv = steward.DefaultBuildTokensEnv
	stewardCalls          = steward.StewardCalls
	teamCalls             = steward.TeamCalls
	checkCalls            = steward.CheckCalls
)

func (f *Factory) stewardBuilder() *steward.Builder {
	return steward.New(factoryStewardHost{f: f})
}

// BuildSwarm lets the steward turn a goal into a working domain.
func (f *Factory) BuildSwarm(ctx context.Context, in BuildSwarmInput) (model.SwarmBuild, error) {
	return f.stewardBuilder().BuildSwarm(ctx, in)
}

// ResumeSwarmBuild continues a stopped build with a higher spending limit.
// Money already spent counts toward the new limit.
func (f *Factory) ResumeSwarmBuild(ctx context.Context, id, actorID string, spendingLimit float64) (model.SwarmBuild, error) {
	return f.ResumeSwarmBuildWith(ctx, id, actorID, spendingLimit, 0, nil)
}

// ResumeSwarmBuildWith continues a stopped build and may raise its token limit
// or answer questions the steward asked.
func (f *Factory) ResumeSwarmBuildWith(ctx context.Context, id, actorID string, spendingLimit float64, maxTokens int, answers map[string]string) (model.SwarmBuild, error) {
	return f.stewardBuilder().ResumeSwarmBuild(ctx, id, actorID, steward.ResumeOptions{SpendingLimit: spendingLimit, MaxTokens: maxTokens, Answers: answers})
}

// StartSwarmBuild checks the request, then builds in the background.
func (f *Factory) StartSwarmBuild(in BuildSwarmInput) (model.SwarmBuild, error) {
	return f.stewardBuilder().StartSwarmBuild(in)
}

// ImproveSwarm lets the steward change a team it built.
func (f *Factory) ImproveSwarm(ctx context.Context, domainID, actorID string) (model.SwarmBuild, error) {
	return f.stewardBuilder().ImproveSwarm(ctx, domainID, actorID)
}

// StartSwarmImprove is ImproveSwarm in the background.
func (f *Factory) StartSwarmImprove(domainID, actorID string) (model.SwarmBuild, error) {
	return f.stewardBuilder().StartSwarmImprove(domainID, actorID)
}

// ListSwarmBuilds returns the steward's builds, newest first.
func (f *Factory) ListSwarmBuilds(domainID string) ([]model.SwarmBuild, error) {
	return f.stewardBuilder().ListSwarmBuilds(domainID)
}

// GetSwarmBuild returns one build record.
func (f *Factory) GetSwarmBuild(id string) (model.SwarmBuild, error) {
	return f.stewardBuilder().GetSwarmBuild(id)
}

// PastAnswers lists the past answers of a domain that were questioned.
func (f *Factory) PastAnswers(domainID string) ([]model.AnswerCheck, error) {
	return f.stewardBuilder().PastAnswers(domainID)
}

// SettlePastAnswer lets a person put a past answer back, accept the agents'
// answer, or give another one.
func (f *Factory) SettlePastAnswer(domainID, caseID, actorID, choice string, answer any) (model.AnswerCheck, error) {
	return f.stewardBuilder().SettlePastAnswer(domainID, caseID, actorID, choice, answer)
}

func DefaultBuildLimitUSD() (float64, error) { return steward.DefaultBuildLimitUSD() }
func CheckBuildSpendingLimit(limit float64) error {
	return steward.CheckBuildSpendingLimit(limit)
}
func DefaultBuildTokens() (int, error) { return steward.DefaultBuildTokens() }
func CheckBuildTokenLimit(tokens int) error {
	return steward.CheckBuildTokenLimit(tokens)
}

func addScores(parts ...model.SwarmScore) model.SwarmScore { return steward.AddScores(parts...) }

func pastAnswerMatches(d model.Domain, got, want any) bool {
	return steward.PastAnswerMatches(d, got, want)
}

func matchingFields(got, want any) int { return steward.MatchingFields(got, want) }

func numberFields(d model.Domain) []string { return steward.NumberFields(d) }

func closeness(d model.Domain, got, want any) (float64, int) {
	return steward.Closeness(d, got, want)
}

func buildCaller(actorID string) string {
	if actorID == "local" {
		return ""
	}
	return actorID
}

const (
	maxStewardExamples = 60
	maxStewardMisses   = 12
)

func trimMisses(misses []model.SwarmMiss) []model.SwarmMiss {
	if len(misses) > maxStewardMisses {
		return misses[:maxStewardMisses]
	}
	return append([]model.SwarmMiss{}, misses...)
}

func slugID(text string) string { return steward.SlugID(text) }

func usable(cases []LabeledCase, checks []model.AnswerCheck) []LabeledCase {
	return steward.Usable(cases, checks)
}

func paidByBuild(ctx context.Context, provider providers.Provider, kind string) providers.Provider {
	return steward.PaidByBuild(ctx, provider, kind)
}

type factoryStewardHost struct{ f *Factory }

func (h factoryStewardHost) Now() time.Time                 { return h.f.Clock.Now() }
func (h factoryStewardHost) NowISO() string                 { return h.f.Clock.NowISO() }
func (h factoryStewardHost) Refuse(op, reason string) error { return h.f.refuse(op, reason) }
func (h factoryStewardHost) RequireBuilder(actorID, op string) error {
	return h.f.requireBuilder(actorID, op)
}
func (h factoryStewardHost) Person(id string) (model.Person, error) { return h.f.person(id) }
func (h factoryStewardHost) StewardProvider() providers.Provider {
	return h.f.ProviderFor(providers.RoleSteward)
}
func (h factoryStewardHost) TraceContext() context.Context             { return h.f.baseContext() }
func (h factoryStewardHost) GetDomain(id string) (model.Domain, error) { return h.f.getDomain(id) }
func (h factoryStewardHost) Save(kind, id string, value any) error     { return h.f.save(kind, id, value) }
func (h factoryStewardHost) ClaimBuildLease(id, token string, ttl time.Duration) (bool, error) {
	return h.f.Store.ClaimBuildLease(id, token, ttl, h.f.Clock.Now())
}
func (h factoryStewardHost) RenewBuildLease(id, token string, ttl time.Duration) (bool, error) {
	return h.f.Store.RenewBuildLease(id, token, ttl, h.f.Clock.Now())
}
func (h factoryStewardHost) ReleaseBuildLease(id, token string) error {
	return h.f.Store.ReleaseBuildLease(id, token)
}
func (h factoryStewardHost) Get(kind, id string) (map[string]any, error) {
	return h.f.Store.Get(kind, id)
}
func (h factoryStewardHost) ListKind(kind string) ([]map[string]any, error) {
	return h.f.listKind(kind)
}
func (h factoryStewardHost) Event(kind string, payload map[string]any) { h.f.event(kind, payload) }
func (h factoryStewardHost) SuppliedRule(ctx context.Context, d model.Domain, actorID, words string, known []model.Lesson) (model.Lesson, error) {
	return h.f.suppliedRule(ctx, d, actorID, words, known)
}
func (h factoryStewardHost) LockRules()   { h.f.ruleMu.Lock() }
func (h factoryStewardHost) UnlockRules() { h.f.ruleMu.Unlock() }
func (h factoryStewardHost) AdoptSuppliedRule(lesson model.Lesson) (model.Lesson, error) {
	return h.f.adoptSuppliedRule(lesson)
}
func (h factoryStewardHost) RuleRef(lesson model.Lesson) model.RuleRef { return h.f.ruleRef(lesson) }
func (h factoryStewardHost) LoadDesign(domainID string) (steward.Design, error) {
	return h.f.loadDesign(domainID)
}
func (h factoryStewardHost) ChangeDesign(domainID string, change func(*steward.Design)) (steward.Design, error) {
	return h.f.changeDesign(domainID, change)
}
func (h factoryStewardHost) DomainCases(domainID string) (steward.Design, error) {
	return h.f.domainCases(domainID)
}
func (h factoryStewardHost) LockDesign()   { h.f.designMu.Lock() }
func (h factoryStewardHost) UnlockDesign() { h.f.designMu.Unlock() }
func (h factoryStewardHost) ActiveRules(d model.Domain) []model.Lesson {
	return h.f.activeRules(d)
}
func (h factoryStewardHost) GrantsFor(in steward.BuildSwarmInput) []string {
	return h.f.grantsFor(in)
}
func (h factoryStewardHost) StewardTools(grants []string) []map[string]any {
	return stewardTools(grants)
}
func (h factoryStewardHost) StewardDomain(in steward.BuildSwarmInput, draft steward.Draft, answers []string, fields []model.AnswerField) (*domains.Domain, error) {
	return h.f.stewardDomain(in, draft, answers, fields)
}
func (h factoryStewardHost) TryDefinition(ctx context.Context, def *domains.Domain) error {
	return h.f.tryDefinition(ctx, def)
}
func (h factoryStewardHost) ScoreDefinition(ctx context.Context, def *domains.Domain, rules []model.Lesson, cases []steward.Case, team bool) model.SwarmScore {
	ctx, span := obs.Start(ctx, "steward.score", obs.WithAttrs("agent_factory.cases.count", len(cases), "agent_factory.team", team))
	defer span.End()
	score := h.f.scoreDefinition(ctx, def, rules, cases, team)
	span.Set("agent_factory.cases.correct", score.Correct)
	span.Set("agent_factory.cases.errors", score.Errors)
	return score
}
func (h factoryStewardHost) PackTools(ctx context.Context, d model.Domain) ([]map[string]any, error) {
	return h.f.packTools(ctx, d)
}
func (h factoryStewardHost) AdoptDefinition(in steward.BuildSwarmInput, def *domains.Domain, build model.SwarmBuild) (model.Domain, error) {
	return h.f.adoptDefinition(in, def, build)
}
func (h factoryStewardHost) ReserveBudget(domainID string, amount float64) (string, error) {
	return h.f.ReserveBudget(domainID, amount)
}
func (h factoryStewardHost) SettleBudget(reservation string, cost *float64) error {
	return h.f.Store.SettleBudget(reservation, cost)
}
func (h factoryStewardHost) RecordSpending(domainID string, cost, limit float64) error {
	return h.f.Store.RecordSpending(domainID, cost, limit)
}
func (h factoryStewardHost) BudgetSnapshot(domainID string) (map[string]float64, error) {
	return h.f.BudgetSnapshot(domainID)
}
func (h factoryStewardHost) OpenImages(ctx context.Context, cases []steward.Case) []steward.Case {
	return h.f.openImages(ctx, cases)
}
func (h factoryStewardHost) WithPictures(ctx context.Context) context.Context {
	return withPictures(ctx)
}
func (h factoryStewardHost) RecordModelCall(domainID, role string, provider providers.Provider, resp providers.Response) {
	h.f.recordModelCall(domainID, role, provider, resp)
}
func (h factoryStewardHost) OutcomeTrackRecord(domainID string) ([]model.OutcomeTrack, error) {
	return h.f.lessons().OutcomeTrackRecord(domainID)
}
func (h factoryStewardHost) AgentsCreatedDuringRuns(domainID string, team []model.SpecialistTemplate) []map[string]any {
	return h.f.agentsCreatedDuringRuns(domainID, team)
}
func (h factoryStewardHost) RequireRuleAuthority(actorID string, d model.Domain) error {
	return h.f.requireRuleAuthority(actorID, d)
}
func (h factoryStewardHost) CallCost(usage providers.Usage, modelID string) float64 {
	return usageCostModel(model.Domain{}, usage, 0, modelID)
}
func (h factoryStewardHost) StartDatasetInvestigation(ctx context.Context, domainID, question string, datasets map[string][]map[string]any) (model.InvestigationRun, error) {
	return h.f.StartDatasetInvestigation(ctx, domainID, question, datasets)
}

// requireBuilder allows only an owner to build or change a team.
func (f *Factory) requireBuilder(actorID, op string) error {
	caller := buildCaller(actorID)
	if caller == "" {
		return nil
	}
	if person, err := f.person(caller); err != nil || !contains(person.Authorities, "owner") {
		return f.refuse(op, "only an owner can build or change a team")
	}
	return nil
}
