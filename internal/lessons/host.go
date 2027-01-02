package lessons

import (
	"context"
	"sync"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/discovery"
	"github.com/idristarwala/agent-factory/internal/governance"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/source"
	"github.com/idristarwala/agent-factory/internal/steward"
	"github.com/idristarwala/agent-factory/internal/store"
	"github.com/idristarwala/agent-factory/internal/target"
)

// State is the process-wide lessons state shared by tenant factory views.
// Host stays on each Service so a tenant copy reads that tenant's store.
type State struct {
	learnMu            *sync.Mutex
	learnedMu          *sync.Mutex
	learnedAt          map[stateKey]time.Time
	driftMu            *sync.Mutex
	driftCache         []model.DriftSample
	driftCacheOK       bool
	driftCacheTenant   string
	replicationMu      *sync.Mutex
	replicationHoldout map[stateKey]heldReplication
	replicationOrder   []stateKey
	// policyMu keeps two outcomes from judging a change on the same window.
	policyMu *sync.Mutex
	// rollbackMu keeps one rollback from being sent twice at the same time.
	rollbackMu *sync.Mutex
}

// stateKey keeps shared state apart by tenant, domain, and subject. Tenant
// views of one factory share a State, and subjects can have the same id.
type stateKey struct{ tenant, domain, subject string }

// NewState returns shared lessons locks, drift cache, and replication holdout.
func NewState() *State {
	return &State{
		learnMu:            &sync.Mutex{},
		learnedMu:          &sync.Mutex{},
		policyMu:           &sync.Mutex{},
		rollbackMu:         &sync.Mutex{},
		learnedAt:          map[stateKey]time.Time{},
		driftMu:            &sync.Mutex{},
		replicationMu:      &sync.Mutex{},
		replicationHoldout: map[stateKey]heldReplication{},
	}
}

// Service runs feedback, lessons, replay, drift, gaps, outcomes, and rule learning.
type Service struct {
	Host  Host
	state *State
}

// New returns a lessons service bound to host with its own state.
func New(host Host) *Service {
	return NewWithState(host, NewState())
}

// NewWithState returns a lessons service bound to host and shared state.
func NewWithState(host Host, state *State) *Service {
	if state == nil {
		state = NewState()
	}
	return &Service{Host: host, state: state}
}

func (s *Service) shared() *State {
	if s.state == nil {
		s.state = NewState()
	}
	return s.state
}

func (s *Service) Store() *store.Store {
	if s == nil || s.Host == nil {
		return nil
	}
	return s.Host.Store()
}

func (s *Service) tenant() string {
	if st := s.Store(); st != nil {
		return st.CurrentTenant()
	}
	return ""
}

func (s *Service) Clock() clock.Clock {
	if s == nil || s.Host == nil {
		return nil
	}
	return s.Host.Clock()
}

func (s *Service) RuleMu() *sync.Mutex {
	if s == nil || s.Host == nil {
		return &sync.Mutex{}
	}
	return s.Host.RuleMu()
}

func (s *Service) Families() map[string]string { return s.Host.Families() }
func (s *Service) FinalIDs() map[string]bool   { return s.Host.FinalIDs() }
func (s *Service) AssessUse() map[string]int   { return s.Host.AssessUse() }

// InvalidateDriftCache drops cached drift samples after a new sample is saved.
func (s *Service) InvalidateDriftCache() {
	if s == nil {
		return
	}
	st := s.shared()
	if st.driftMu == nil {
		return
	}
	st.driftMu.Lock()
	st.driftCacheOK = false
	st.driftCache = nil
	st.driftMu.Unlock()
}

// BudgetGuard enforces a hard cost cap outside the agent loop.
type BudgetGuard interface {
	Reserve(cost float64) bool
	Commit(reserved, actual float64)
	Release(reserved float64)
	Stopped() (bool, string)
	Spent() float64
	Remaining() float64
}

// Host is the engine surface lessons need: persistence, model routing, case
// operations, governance, and throwaway scoring.
type Host interface {
	Store() *store.Store
	Clock() clock.Clock
	RuleMu() *sync.Mutex
	Lock()
	Unlock()
	RLock()
	RUnlock()
	DesignMu() *sync.Mutex
	ReplicationScorer() func(ReplicationRequest) model.ReplicationRun
	WithPictures(ctx context.Context) context.Context
	NewBudgetGuard(limit float64) BudgetGuard
	Families() map[string]string
	FinalIDs() map[string]bool
	AssessUse() map[string]int
	ActiveRules(d model.Domain) []model.Lesson
	ApplicableLessons(ctx context.Context, cfg model.Configuration, caseID string, facts []model.Evidence) []model.Lesson
	ApplyFamilyCorrection(result map[string]any, runID string, extra int)
	ApplyHoldout(lesson model.Lesson, kept []string, opts AssessOptions) ([]string, map[string]any, error)
	ArbitrateDestructive(ctx context.Context, c model.Case, d model.Domain, proposal governance.DestructiveProposal) error
	AskOwner(rule model.Lesson)
	AttachMatchedControls(d model.Domain, lesson model.Lesson, result map[string]any)
	CallContext(caseID string) context.Context
	CanSetRules(actorID string, d model.Domain) bool
	CaseEvidenceMissing(ctx context.Context, c model.Case) (bool, string)
	CaseImages(c model.Case) []model.ImageEvidence
	Check(proposalID string, skip map[string]bool) ([]model.CheckResult, error)
	Complete(d model.Domain, req providers.Request, facts []model.Evidence, lessons []string) (providers.Response, error)
	DecidePinned(proposalID, actorID, verdict, comment, standingID string, fieldDecisions []model.FieldDecision, pin bool, pinReason string) (model.Decision, error)
	DomainRules(domainID string) ([]model.Lesson, error)
	EnsureHoldoutSplit(domainID string) (learning.HoldoutSplit, error)
	EvaluateCaseDone(caseID string) (model.DoneEvaluation, error)
	Event(kind string, body map[string]any)
	FindDomain(kind, domainID string) ([]map[string]any, error)
	FindField(kind, field, value string) ([]map[string]any, error)
	GetAction(id string) (model.Action, error)
	GetCase(id string) (model.Case, error)
	GetConfig(id string) (model.Configuration, error)
	GetDomain(id string) (model.Domain, error)
	GetFinding(id string) (model.FindingSubmission, error)
	GetLesson(id string) (model.Lesson, error)
	GetPermission(id string) (model.StandingPermission, error)
	GetProposal(id string) (model.Proposal, error)
	Gov() *governance.Service
	HarmPolicy(d model.Domain, kind model.LessonKind) learning.HarmPolicy
	HoldForConflict(lesson, other model.Lesson) (model.Lesson, error)
	ImproveSwarm(ctx context.Context, domainID, actorID string) (model.SwarmBuild, error)
	KeepRead(lesson model.Lesson, known []model.Lesson, report *model.RuleReport) error
	LessonApplies(lesson model.Lesson, caseID string, facts []model.Evidence) bool
	ListDomains() ([]model.Domain, error)
	ListKind(kind string) ([]map[string]any, error)
	ListPatternReviews(domainID, status, since string, minConfidence float64) ([]PatternReviewView, error)
	LiveWorker() bool
	LookupSourceAsOf(ctx context.Context, src source.Source, req source.Request) source.Lookup
	MarkHypothesis(rec model.HypothesisRecord, status string, rawP, adjP float64, refs []string) error
	NewConfiguration(d model.Domain, parent *model.Configuration, lessons []string) model.Configuration
	NewRule(domainID, statement, source string) model.Lesson
	Observe(caseID string, names []string) (model.Snapshot, error)
	PersistGovernance()
	Person(id string) (model.Person, error)
	ProviderFor(role string) providers.Provider
	ReadTheWeb(c model.Case) bool
	RecordAntiPrecedent(d model.Domain, c model.Case, prop model.Proposal, actorID, rationale string, rejected any)
	RecordModelCall(domainID, role string, provider providers.Provider, resp providers.Response)
	Refuse(op, reason string) error
	Reopen(caseID, reason string) (model.Case, error)
	ReplayPatternScores(d model.Domain, ids []string, statement string) (map[string][]float64, map[string][]float64)
	ReplicateDiscoveryHoldout(plan discovery.DiscoveryQueryPlan, cand discovery.Pattern, holdout []map[string]any, d model.Domain, req InvestigationRequest) (bool, discovery.Pattern, error)
	RequireDecideAuthority(actorID, op string) error
	RequirePolicyActor(actorID, op string) (model.Person, error)
	RequireRuleAuthority(actorID string, d model.Domain) error
	ReserveBudget(domainID string, amount float64) (string, error)
	RetrieveDecisionMemory(ctx context.Context, c model.Case, d model.Domain, facts []model.Evidence) ([]model.MemoryCitation, []string)
	ReverseDelivery(actionID, actorID, reason string) (model.Action, error)
	ReviewRules(ctx context.Context, d model.Domain, failed map[string]bool, recheck bool, report *model.RuleReport) error
	RuleConflict(lesson model.Lesson, leaving ...string) (model.Lesson, bool)
	RuleRef(lesson model.Lesson) model.RuleRef
	RuleView(lesson model.Lesson) model.Rule
	RulesInPlay(d model.Domain) []model.Lesson
	Save(kind string, id string, obj any) error
	ScoreRules(ctx context.Context, d model.Domain, rules []model.Lesson, cases []steward.Case) model.SwarmScore
	SettleModelCall(d model.Domain, role, reservation string, fallback float64, usage providers.Usage, failed bool) error
	SettleRules(conflict map[string]any, winnerID, actorID, reason string) error
	SettledCases(domainID string, seen []string) ([]steward.Case, []string, error)
	SnapshotFacts(snapshotID string) ([]model.Evidence, error)
	SnapshotFactsCtx(ctx context.Context, snapshotID string) ([]model.Evidence, error)
	SourceFor(domainID string) source.Source
	SwitchOnRule(lesson model.Lesson, actorID string) (model.Lesson, error)
	TargetFor(name string) target.Target
	WithRolePrompt(domainID, role, instructions string) string
}
