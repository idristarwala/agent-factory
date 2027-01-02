package steward

import (
	"context"
	"time"

	"github.com/idristarwala/agent-factory/internal/domains"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

// Builder runs steward builds and improvements against a Host.
type Builder struct {
	host Host
}

// New returns a builder that uses host for factory work.
func New(host Host) *Builder {
	return &Builder{host: host}
}

// Host is the factory surface a steward build needs. Trying a design, scoring
// past cases, and adopting a domain stay on the host, which still runs cases.
type Host interface {
	Now() time.Time
	NowISO() string
	Refuse(op, reason string) error
	RequireBuilder(actorID, op string) error
	Person(id string) (model.Person, error)
	StewardProvider() providers.Provider
	// TraceContext carries the trace of the request behind a background build.
	TraceContext() context.Context
	GetDomain(id string) (model.Domain, error)
	Save(kind, id string, value any) error
	Get(kind, id string) (map[string]any, error)
	ClaimBuildLease(id, token string, ttl time.Duration) (bool, error)
	RenewBuildLease(id, token string, ttl time.Duration) (bool, error)
	ReleaseBuildLease(id, token string) error
	ListKind(kind string) ([]map[string]any, error)
	Event(kind string, payload map[string]any)
	SuppliedRule(ctx context.Context, d model.Domain, actorID, words string, known []model.Lesson) (model.Lesson, error)
	LockRules()
	UnlockRules()
	AdoptSuppliedRule(lesson model.Lesson) (model.Lesson, error)
	RuleRef(lesson model.Lesson) model.RuleRef
	LoadDesign(domainID string) (Design, error)
	ChangeDesign(domainID string, change func(*Design)) (Design, error)
	DomainCases(domainID string) (Design, error)
	LockDesign()
	UnlockDesign()
	ActiveRules(d model.Domain) []model.Lesson
	GrantsFor(in BuildSwarmInput) []string
	StewardTools(grants []string) []map[string]any
	// PackTools describes the read-only MCP tools of a pack that is being staffed.
	PackTools(ctx context.Context, d model.Domain) ([]map[string]any, error)
	StewardDomain(in BuildSwarmInput, draft Draft, answers []string, fields []model.AnswerField) (*domains.Domain, error)
	TryDefinition(ctx context.Context, def *domains.Domain) error
	ScoreDefinition(ctx context.Context, def *domains.Domain, rules []model.Lesson, cases []Case, team bool) model.SwarmScore
	AdoptDefinition(in BuildSwarmInput, def *domains.Domain, build model.SwarmBuild) (model.Domain, error)
	ReserveBudget(domainID string, amount float64) (string, error)
	SettleBudget(reservation string, cost *float64) error
	RecordSpending(domainID string, cost, limit float64) error
	BudgetSnapshot(domainID string) (map[string]float64, error)
	OpenImages(ctx context.Context, cases []Case) []Case
	WithPictures(ctx context.Context) context.Context
	RecordModelCall(domainID, role string, provider providers.Provider, resp providers.Response)
	AgentsCreatedDuringRuns(domainID string, team []model.SpecialistTemplate) []map[string]any
	OutcomeTrackRecord(domainID string) ([]model.OutcomeTrack, error)
	RequireRuleAuthority(actorID string, d model.Domain) error
	CallCost(usage providers.Usage, modelID string) float64
	StartDatasetInvestigation(ctx context.Context, domainID, question string, datasets map[string][]map[string]any) (model.InvestigationRun, error)
}
