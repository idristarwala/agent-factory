package runtime

import (
	"context"
	"sync"
	"time"

	"github.com/idristarwala/agent-factory/internal/checks"
	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/llm"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/redact"
	"github.com/idristarwala/agent-factory/internal/store"
	"github.com/idristarwala/agent-factory/internal/streams"
)

// StartDatasetInvestigation starts an open investigation for a domain whose
// dataset tables were saved by the steward or a previous investigation.
func (r *Runner) StartDatasetInvestigation(ctx context.Context, domainID, question string) (model.InvestigationRun, error) {
	return r.host.StartDatasetInvestigation(ctx, domainID, question)
}

// Runner executes work-queue claims, case advance, propose, the tool loop,
// deferred tools, and specialists against a Host.
type Runner struct {
	host Host

	tokenMu        *sync.Mutex
	tokenSinks     map[string]providers.TokenHandler
	redactMu       *sync.Mutex
	tokenRedactors map[string]*redact.StreamRedactor
	boardMu        *sync.Mutex
	boardSubs      map[string][]chan model.CaseBoardMessage
	swarmMu        *sync.Mutex
	escalateMu     *sync.Mutex
	caseEscalation map[string]*EscalatingModel
}

// New returns a runner that uses host for factory work.
func New(host Host) *Runner {
	return &Runner{
		host:           host,
		tokenMu:        &sync.Mutex{},
		tokenSinks:     map[string]providers.TokenHandler{},
		redactMu:       &sync.Mutex{},
		tokenRedactors: map[string]*redact.StreamRedactor{},
		boardMu:        &sync.Mutex{},
		boardSubs:      map[string][]chan model.CaseBoardMessage{},
		swarmMu:        &sync.Mutex{},
		escalateMu:     &sync.Mutex{},
		caseEscalation: map[string]*EscalatingModel{},
	}
}

// BindState makes r use the shared token, board, and escalation state from state.
// The host stays the one passed to New, so a tenant copy can keep its own store.
func (r *Runner) BindState(state *Runner) {
	if r == nil || state == nil || r == state {
		return
	}
	r.tokenMu = state.tokenMu
	r.tokenSinks = state.tokenSinks
	r.redactMu = state.redactMu
	r.tokenRedactors = state.tokenRedactors
	r.boardMu = state.boardMu
	r.boardSubs = state.boardSubs
	r.swarmMu = state.swarmMu
	r.escalateMu = state.escalateMu
	r.caseEscalation = state.caseEscalation
}

// Host is the factory surface runtime case execution, propose, tools, and specialists need.
type Host interface {
	Now() time.Time
	NowISO() string
	Event(kind string, payload map[string]any)
	Refuse(op, reason string) error
	Save(kind, id string, value any) error
	Get(kind, id string) (map[string]any, error)
	Store() *store.Store
	Clock() clock.Clock

	ClaimWork(workerID, token, now, leaseUntil string) (*model.WorkItem, error)
	CompleteWork(workID, token string, result map[string]any) (bool, error)
	FailWork(workID, token, nextAttempt string) error
	DeadLetterWork(workID, token string) error
	RenewLease(workID, token, leaseUntil string) (bool, error)
	RecoverLeases(now string) error
	LiveLeasedCases(now string) (map[string]bool, error)
	WorkFenceMatches(workID, token string) (bool, error)
	PendingDeferred(caseID string) bool
	SentActions() ([]model.Action, error)
	// InterruptAction marks an action that is still "sent" as unknown, with its receipt.
	InterruptAction(actionID string, receipt model.Receipt) error

	GetCase(id string) (model.Case, error)
	GetDomain(id string) (model.Domain, error)
	GetConfig(id string) (model.Configuration, error)
	GetProposal(id string) (model.Proposal, error)
	SaveCase(c model.Case) error
	IntakeBlocksWork(kind, id string) error
	Observe(caseID string) error
	ObserveCase(ctx context.Context, caseID string, names []string, records []map[string]any) error
	Propose(caseID string) (model.Proposal, error)
	Check(proposalID string) error
	SetCondition(c model.Case, cond model.CaseCondition, reason string) (model.Case, error)

	RepairChatToolPairing(messages []model.ChatMessage) []model.ChatMessage

	FallbackProvider() providers.Provider
	ChargeProvider(p providers.Provider) providers.Provider
	ChargeTeam(p providers.Provider) providers.Provider
	WorkerProvider() providers.Provider
	Provider() providers.Provider
	Roles() providers.RoleSet
	ProviderFor(role string) providers.Provider
	EscalationProvider() providers.Provider
	VerifierProvider() providers.Provider
	ArbiterProvider() providers.Provider
	FrontierAdvisor() providers.Provider
	CompleteTurnCase(caseID string, d model.Domain, req providers.Request) (providers.Response, error)
	CanAffordRetry(d model.Domain, c model.Case, cost float64, usage providers.Usage) bool
	CallContext(caseID string) context.Context

	ApplicableLessons(ctx context.Context, cfg model.Configuration, caseID string, facts []model.Evidence) []model.Lesson
	ActiveLessonStatements(ctx context.Context, cfg model.Configuration, caseID string, facts []model.Evidence) []string
	ApplyLessons(ctx context.Context, caseID string, cfg model.Configuration, facts []model.Evidence, answer any) (any, []string)
	WithRolePrompt(domainID, role, instructions string) string
	RolePrompt(domainID, role string) string
	UsageCostFor(d model.Domain, usage providers.Usage, fallback float64, provider providers.Provider) float64
	RecordModelCall(domainID, role string, provider providers.Provider, resp providers.Response)
	SettleModelCall(d model.Domain, role, reservation string, fallback float64, usage providers.Usage, failed bool) error
	FailModelCall(c model.Case, d model.Domain, reason string) error
	FailModelCallErr(c model.Case, d model.Domain, reason string, cause error) error
	Complete(d model.Domain, req providers.Request, facts []model.Evidence, lessons []string) (providers.Response, error)
	CompleteCase(caseID string, d model.Domain, req providers.Request, facts []model.Evidence, lessons []string) (providers.Response, error)
	ReserveBudget(domainID string, amount float64) (string, error)
	BudgetSnapshot(domainID string) (map[string]float64, error)
	SnapshotFacts(ctx context.Context, snapshotID string) ([]model.Evidence, error)
	LoadedDomain(id string) LoadedDomain
	CaseImages(c model.Case) []model.ImageEvidence
	MissingCited(caseID string, cited []string, known map[string]bool) []string
	WithFieldSources(caseID string, cited []string, fields any) []string
	WithWebSources(caseID string, cited []string, snapshot map[string]any) map[string]any
	CitedWeb(caseID string, cited []string) ([]model.WebSource, []string)
	RetrieveDecisionMemory(ctx context.Context, c model.Case, d model.Domain, facts []model.Evidence) ([]model.MemoryCitation, []string)
	AssembleWindow(c model.Case, d model.Domain, cfg model.Configuration, lessons []string, snapshot map[string]any, userText string) llm.Window
	PersistProvenance(c *model.Case, window llm.Window, kind string)
	SkillAuthority(domainID string) string
	ApplyOutcomeCalibration(d model.Domain, answer any) any
	ApplyPinHold(prop model.Proposal, c model.Case, d model.Domain) (model.Proposal, error)
	AttachProposalToOpenSet(c model.Case, prop model.Proposal) error
	PreserveSettledCase(c model.Case) model.Case
	RecordLivePrediction(d model.Domain, c model.Case, prop model.Proposal, raw any)
	RuleRefs(lessonIDs []string) []model.RuleRef
	ObserveProposal(caseID string)
	ParseFieldProposals(d model.Domain, parsed map[string]any, defaultCited []string) ([]model.FieldProposal, map[string]any, error)
	ApplyOfflineFieldRules(d model.Domain, facts []model.Evidence, lessons []string, input map[string]any) (map[string]any, []model.FieldProposal, []any)
	SyncParsedFieldsWithAnswer(d model.Domain, parsed map[string]any, answer any, annotation string)
	CollectCited(fields []model.FieldProposal, fallback []string) []string
	FieldAnswerDocs(fields []model.FieldProposal) []map[string]any
	ScoreAgainstTruth(d model.Domain, answer, truth any) float64
	ApplyOfflineRules(rules []map[string]any, facts []model.Evidence, lessons []string, allowed []string) (string, []any)

	RuntimeDomain(d model.Domain) (model.Domain, error)
	DomainTools(d model.Domain) ([]RegisteredTool, error)
	PinnedHTTPTools(d model.Domain) []RegisteredTool
	MemoryBuiltinTools(d model.Domain) []RegisteredTool
	WikiBuiltinTools() []RegisteredTool
	MCPResourceTools(d model.Domain) []RegisteredTool
	CompareRecordsTool() RegisteredTool
	PatternBuiltinTools() []RegisteredTool
	DomainForecastTools(d model.Domain) []RegisteredTool
	WebSearchTools(d model.Domain) []RegisteredTool
	NamedForecastTools(d model.Domain, names []string) []RegisteredTool
	InvestigationBuiltinTools(d model.Domain) []RegisteredTool
	NamedInvestigationTools(d model.Domain, names []string) []RegisteredTool
	HandleInvestigationTool(ctx context.Context, c model.Case, d model.Domain, name string, args map[string]any) (any, bool, error)
	StartDatasetInvestigation(ctx context.Context, domainID, question string) (model.InvestigationRun, error)
	AdvertiseTools(tools []RegisteredTool) []providers.ToolDef
	HandlePatternTool(name string, args map[string]any) (any, bool, error)
	HandleForecastTool(name string, args map[string]any) (any, bool, error)
	FillSeries(ctx context.Context, c model.Case, args map[string]any) (map[string]any, error)
	ApplyOutcomeForecastPolicy(d model.Domain, args map[string]any) map[string]any
	RememberForecastModel(caseID string, result any)
	SearchWeb(ctx context.Context, c model.Case, d model.Domain, query string) (string, model.TokenUsage, error)
	HandleCompareRecordsTool(name string, args map[string]any) (any, bool, error)
	HandleMCPResourceTool(ctx context.Context, d model.Domain, name string, args map[string]any) (any, bool, error)
	HandleMemoryTool(c model.Case, d model.Domain, name string, args map[string]any) (any, bool, error)
	HandleWikiTool(c model.Case, d model.Domain, name string, args map[string]any) (any, bool, error)
	CallAddonHTTPTool(ctx context.Context, d model.Domain, name string, args map[string]any) (any, error)
	ScanToolSecrets(d model.Domain, toolName string, payload any) ([]model.SecretFinding, any, error)
	ApplyToolOutcome(d model.Domain, agentID, toolName, outcome string) (model.ToolTrustRecord, error)
	BlockToolAsOf(ctx context.Context, tool string) (bool, string)
	RefuseProtectedWrite(args map[string]any) error
	EnforceNeverAndNotYet(d model.Domain, agentID, toolName string) error
	DestructiveToolGate(ctx context.Context, c model.Case, d model.Domain, toolName string, args map[string]any) (map[string]any, error)
	// ArbitrateDeferred answers a paused tool call with the arbiter. args are nil
	// when the paused call could not be loaded, which is a refusal.
	ArbitrateDeferred(ctx context.Context, c model.Case, d model.Domain, pause model.DeferredToolRequest, args map[string]any) model.ArbiterReceipt
	GateCriticForTool(c model.Case, d model.Domain, toolName string, args map[string]any) (map[string]any, error)
	TaintedWriteBlocked(c model.Case, d model.Domain, mutating bool) error
	RequireDecideAuthority(actorID, op string) error
	RequirePolicyActor(actorID, op string) (model.Person, error)
	Person(id string) (model.Person, error)
	ListKind(kind string) ([]map[string]any, error)
	GetInvestigation(id string) (model.InvestigationRun, error)
	// Bus carries messages between agents. It is nil when the host has no store.
	Bus() *streams.Bus
	AppendStreamJSON(streamID string, payload map[string]any)
	ActivePinsForCase(c model.Case) ([]model.DecisionPin, error)
	CaseLineage(caseID string) (map[string]any, error)
	GroundTruth(c model.Case, opts AssessOptions) (any, bool)
	AsOfActive(ctx context.Context) bool
	// AsOfCutoff is the point in time a backtest may not look past, or empty.
	AsOfCutoff(ctx context.Context) string
	CrashAfterSteps() int
	EdgeCompressor() func(ctx context.Context, tool, raw string) (string, error)
	InjectionJudge() checks.InjectionJudge
}
