package engine

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"fmt"
	mathrand "math/rand"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/idristarwala/agent-factory/internal/checks"
	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/discovery"
	"github.com/idristarwala/agent-factory/internal/domains"
	"github.com/idristarwala/agent-factory/internal/done"
	"github.com/idristarwala/agent-factory/internal/egress"
	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/governance"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/investigate"
	"github.com/idristarwala/agent-factory/internal/lessons"
	"github.com/idristarwala/agent-factory/internal/mcp"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/observe"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/redact"
	"github.com/idristarwala/agent-factory/internal/runtime"
	"github.com/idristarwala/agent-factory/internal/secrets"
	"github.com/idristarwala/agent-factory/internal/source"
	"github.com/idristarwala/agent-factory/internal/steward"
	"github.com/idristarwala/agent-factory/internal/store"
	"github.com/idristarwala/agent-factory/internal/streams"
	"github.com/idristarwala/agent-factory/internal/supply"
	"github.com/idristarwala/agent-factory/internal/target"
	publictarget "github.com/idristarwala/agent-factory/pkg/target"
)

type Factory struct {
	// ruleMu orders changes to which rules are on.
	ruleMu *sync.Mutex
	// designMu is held only while a saved swarm design is read and written back.
	designMu *sync.Mutex
	// build is the budget a steward build's throwaway factory pays from.
	build *steward.Budget
	Store *store.Store
	// WithoutSkills loads domains without their SKILL.md, for skill ablation runs.
	WithoutSkills bool
	Provider      providers.Provider
	Roles         providers.RoleSet
	Clock         clock.Clock
	RNG           *mathrand.Rand
	Sources       map[string]source.Source
	CustomSources map[string]source.Source
	Declaratives  map[string]*source.Declarative
	// borrowed marks declarative sources another Factory owns and closes.
	borrowed           map[*source.Declarative]bool
	Targets            map[string]target.Target
	People             map[string]model.Person
	Domains            map[string]LoadedDomain
	Checker            map[string]map[string]int
	Reviews            []map[string]any
	Families           map[string]string
	FinalIDs           map[string]bool
	AssessUse          map[string]int
	mcpMu              *sync.Mutex
	mcpSess            map[string]*mcpSession
	SaveHook           func(kind, id string) error
	mu                 *sync.RWMutex
	EgressAllowlist    []string
	Fallback           providers.Provider
	VerifierProvider   providers.Provider
	EscalationProvider providers.Provider
	boardMu            *sync.Mutex
	boardSubs          map[string][]chan model.CaseBoardMessage
	Embedder           Embedder
	Streams            streams.Backend
	CrashAfterSteps    int
	tokenMu            *sync.Mutex
	tokenSinks         map[string]providers.TokenHandler
	ArbiterProvider    providers.Provider
	ArbiterTimeout     time.Duration
	oauthMu            *sync.Mutex
	oauthPending       map[string]mcpOAuthPending
	oauthClients       map[string]*mcp.Client
	runtimeReady       map[string]bool
	loopRunner         *runtime.Runner
	loopMu             *sync.Mutex
	investMu           *sync.Mutex
	investCancel       map[string]context.CancelFunc
	investLoops        map[string]*discovery.Loop
	investBudget       map[string]*investigate.Budget
	investQueue        *investigationQueue
	swarmMu            *sync.Mutex
	ReplicationScorer  func(ReplicationRequest) model.ReplicationRun
	lessonsMu          *sync.Mutex
	lessonsState       *lessons.State
	criticMu           *sync.Mutex
	CriticFixture      *model.CriticFixture
	lastCriticContext  model.CriticContext
	broker             *secrets.TokenBroker
	brokerLeases       map[string]string
	redactMu           *sync.Mutex
	tokenRedactors     map[string]*redact.StreamRedactor
	InjectionJudge     checks.InjectionJudge
	EdgeCompressor     func(ctx context.Context, tool, raw string) (string, error)
	FrontierAdvisor    providers.Provider
	escalateMu         *sync.Mutex
	caseEscalation     map[string]*EscalatingModel
	webhooks           *webhookQueue
	// traceCtx is the trace of the request or job that holds this copy.
	traceCtx context.Context
	// throwaway marks a copy with a store of its own, made to test a design or
	// to score past cases. Its work belongs to the tenant that asked for it.
	throwaway bool
}

const (
	oauthPendingTTL = 10 * time.Minute
	oauthPendingMax = 32
)

type mcpOAuthPending struct {
	DomainID  string
	Server    string
	Tenant    string
	Request   mcp.AuthorizationRequest
	Client    *mcp.Client
	CreatedAt time.Time
}

// EgressPolicy is the SSRF policy for add-on HTTP, MCP HTTP, and image snapshots.
func (f *Factory) EgressPolicy() egress.Policy {
	policy := egress.FromEnv()
	if f != nil && len(f.EgressAllowlist) > 0 {
		policy.AllowHosts = append(policy.AllowHosts, f.EgressAllowlist...)
	}
	return policy
}

type mcpSession struct {
	clients []*mcp.Client
	// servers and clients are fixed once the session is shared. mcpMu guards
	// the fields below them.
	servers   []domains.MCPServer
	refreshMu sync.Mutex
	// reviewMu orders agent reviews of changed tools and guards reviewAfter,
	// the earliest time for the next one after a failure.
	reviewMu    sync.Mutex
	reviewAfter string
	// listed is what each server offers. tools holds the approved ones, and
	// held the observed digest of each tool that waits for approval.
	listed     [][]mcp.Tool
	tools      []registeredTool
	held       map[string]string
	advertised map[*mcp.Client]map[string]bool
}

type registeredTool = runtime.RegisteredTool

type LoadedDomain struct {
	ID                 string
	Version            string
	Hash               string
	Skill              string
	Rules              []map[string]any
	Hooks              []Hook
	MCP                []domains.MCPServer
	Dir                string
	MaxToolSteps       int
	MaxTurns           int
	MCPReadOnly        bool
	MutatingTools      []string
	ReadOnlyTools      []string
	ToolTimeoutSeconds float64
	OperatorLoaded     bool
	RolePrompts        map[string]string
}

type Hook func(payload map[string]any) (map[string]any, error)

type DefineInput struct {
	CallerID                     string
	FromHTTP                     bool
	Goal                         string
	Examples                     []map[string]any
	Authorities                  map[string][]string
	People                       []model.Person
	AllowedAnswers               []string
	AnswerFields                 []model.AnswerField `json:"answer_fields"`
	AllowedActions               []string
	CaseDefinition               string
	Risk                         string
	SpendingLimit                float64
	UnlimitedSpending            bool
	HMax                         float64
	ExpertTimeLimit              float64
	CannotAnswerScore            float64
	PersonMustDecideScore        float64
	PersonRequired               *model.PersonRequired
	PackID                       string
	PackVersion                  string
	DomainID                     string
	Sources                      []map[string]any
	Checks                       []map[string]any
	Words                        map[string]string
	MaxAttempts                  int
	DecisionChangeRuns           int
	RandomReviewRate             *float64
	RequireTargetStateForPreview *bool
	HighRiskRequiresTwoPeople    bool
	UnitCosts                    map[string]float64
	HourlyReviewCost             float64
	Skill                        string
	OfflineRules                 []map[string]any
	DomainVersion                string
	MCP                          []domains.MCPServer
	MaxToolSteps                 int
	MaxTurns                     int
	MaxTokens                    int `json:"max_tokens"`
	MCPReadOnly                  bool
	MutatingTools                []string
	ReadOnlyTools                []string
	ToolTimeoutSeconds           float64
	DomainDir                    string
	ExecutionMode                string
	TeamMode                     string
	Specialists                  []model.SpecialistTemplate
	SpecialistPolicy             model.SpecialistPolicy
	AdversarialVerifier          model.AdversarialVerifier
	Escalation                   model.EscalationConfig
	SwarmPolicy                  model.SwarmPolicy
	DecisionMemory               model.DecisionMemoryConfig
	Memory                       model.MemoryConfig
	Triggers                     []model.TriggerSpec
	DownstreamDomains            []model.PipelineLink
	PipelineLinks                []model.PipelineLink
	Extends                      []string
	Provenance                   *model.DomainProvenance
	Capabilities                 []model.Capability
	Harness                      model.HarnessConfig
	TaintPolicy                  model.TaintPolicy
	ReviewOps                    model.ReviewOpsConfig
	Arbiter                      model.ArbiterConfig
	CodeMode                     model.CodeModeConfig
	FallbackChain                []model.FallbackHop
	RolePrompts                  map[string]string
	Scoring                      *model.ScoringConfig
	OutcomePull                  *model.OutcomePullConfig
	UnknownAvailability          string
	HarmPolicy                   model.HarmPolicy
	Discovery                    model.DiscoveryPolicy
	GovernanceMode               string
	DeferredPolicy               model.DeferredPolicy
	PatternMonitor               model.PatternMonitorConfig
	PatternVocab                 model.PatternVocab
	DoneCriteria                 *model.DoneCriteria
	Replication                  model.ReplicationPolicy
	Replay                       model.ReplayPolicy
	TriageCascade                *model.TriageCascade
	Intake                       *model.IntakeConfig
	TrustLadder                  model.TrustLadderConfig `json:"trust_ladder"`
	Critic                       model.CriticConfig      `json:"critic"`
	ToolGuardrail                checks.InjectionConfig
	CommandPolicy                model.CommandPolicy
	EdgeCompress                 model.EdgeCompressConfig
	WebSearch                    model.WebSearchConfig
	OutcomeAutonomy              model.OutcomeAutonomyConfig
}

func Open(dsn string, provider providers.Provider, clk clock.Clock) (*Factory, error) {
	st, err := store.Open(dsn)
	if err != nil {
		return nil, err
	}
	// Money that a stopped process still holds would stay out of reach.
	if _, err := st.SettleAbandonedHolds(time.Now()); err != nil {
		_ = st.Close()
		return nil, err
	}
	return openWith(st, provider, clk)
}

func openWith(st *store.Store, provider providers.Provider, clk clock.Clock) (*Factory, error) {
	if provider == nil {
		provider = providers.SelectFromEnv()
	}
	if clk == nil {
		clk = clock.Real{}
	}
	f := &Factory{
		Store: st, Provider: provider, Roles: providers.BindRoles(provider), Clock: clk, RNG: mathrand.New(mathrand.NewSource(cryptoSeed())),
		Sources: map[string]source.Source{}, CustomSources: map[string]source.Source{},
		Declaratives: map[string]*source.Declarative{}, Targets: map[string]target.Target{},
		People: map[string]model.Person{}, Domains: map[string]LoadedDomain{},
		Checker: map[string]map[string]int{}, Families: map[string]string{},
		FinalIDs: map[string]bool{}, AssessUse: map[string]int{},
		mcpSess: map[string]*mcpSession{}, boardSubs: map[string][]chan model.CaseBoardMessage{},
		tokenSinks: map[string]providers.TokenHandler{}, runtimeReady: map[string]bool{},
		investCancel: map[string]context.CancelFunc{},
		investBudget: map[string]*investigate.Budget{},
		investLoops:  map[string]*discovery.Loop{},
		ruleMu:       &sync.Mutex{}, designMu: &sync.Mutex{},
		mcpMu: &sync.Mutex{}, mu: &sync.RWMutex{}, boardMu: &sync.Mutex{}, tokenMu: &sync.Mutex{}, loopMu: &sync.Mutex{},
		lessonsMu: &sync.Mutex{}, lessonsState: lessons.NewState(),
		oauthMu: &sync.Mutex{}, investMu: &sync.Mutex{}, swarmMu: &sync.Mutex{},
		criticMu: &sync.Mutex{}, redactMu: &sync.Mutex{}, tokenRedactors: map[string]*redact.StreamRedactor{},
		escalateMu: &sync.Mutex{}, caseEscalation: map[string]*EscalatingModel{},
		brokerLeases: map[string]string{},
		webhooks:     newWebhookQueue(),
	}
	f.investQueue = newInvestigationQueue(f)
	f.loadGovernance()
	f.initStreams()
	f.ensureCoreStreams()
	if err := f.Recover(); err != nil {
		_ = st.Close()
		return nil, err
	}
	if err := f.rehydrateDomains(); err != nil {
		_ = st.Close()
		return nil, err
	}
	if err := f.rehydrateInvestigations(); err != nil {
		_ = st.Close()
		return nil, err
	}
	return f, nil
}

// WithTenant returns a factory view whose store is scoped to ctx.
func (f *Factory) WithTenant(ctx context.Context) *Factory {
	if f == nil {
		return nil
	}
	// Request clones must share process maps. A nil map assigned on a clone
	// would otherwise disappear before the next request, including MCP OAuth state.
	f.shareRuntimeMaps()
	_ = f.loopState()
	f.sharedLessonsState()
	clone := *f
	if f.Store != nil {
		clone.Store = f.Store.For(ctx)
	}
	if obs.Traceparent(ctx) != "" {
		clone.traceCtx = obs.Detach(ctx)
	}
	switch backend := f.Streams.(type) {
	case *streams.Local:
		clone.Streams = backend.For(ctx)
	case *streams.HTTP:
		clone.Streams = backend.For(clone.currentTenant())
	}
	return &clone
}

func (f *Factory) shareRuntimeMaps() {
	if f.mu != nil {
		f.mu.Lock()
		if f.Domains == nil {
			f.Domains = map[string]LoadedDomain{}
		}
		if f.People == nil {
			f.People = map[string]model.Person{}
		}
		if f.runtimeReady == nil {
			f.runtimeReady = map[string]bool{}
		}
		if f.CustomSources == nil {
			f.CustomSources = map[string]source.Source{}
		}
		if f.investLoops == nil {
			f.investLoops = map[string]*discovery.Loop{}
		}
		if f.Declaratives == nil {
			f.Declaratives = map[string]*source.Declarative{}
		}
		if f.Families == nil {
			f.Families = map[string]string{}
		}
		if f.FinalIDs == nil {
			f.FinalIDs = map[string]bool{}
		}
		if f.AssessUse == nil {
			f.AssessUse = map[string]int{}
		}
		f.mu.Unlock()
	}
	if f.oauthMu != nil {
		f.oauthMu.Lock()
		if f.oauthPending == nil {
			f.oauthPending = map[string]mcpOAuthPending{}
		}
		if f.oauthClients == nil {
			f.oauthClients = map[string]*mcp.Client{}
		}
		f.oauthMu.Unlock()
	}
	if f.investMu != nil {
		f.investMu.Lock()
		if f.investCancel == nil {
			f.investCancel = map[string]context.CancelFunc{}
		}
		if f.investBudget == nil {
			f.investBudget = map[string]*investigate.Budget{}
		}
		f.investMu.Unlock()
	}
	if f.boardMu != nil {
		f.boardMu.Lock()
		if f.boardSubs == nil {
			f.boardSubs = map[string][]chan model.CaseBoardMessage{}
		}
		f.boardMu.Unlock()
	}
	if f.tokenMu != nil {
		f.tokenMu.Lock()
		if f.tokenSinks == nil {
			f.tokenSinks = map[string]providers.TokenHandler{}
		}
		f.tokenMu.Unlock()
	}
	if f.mcpMu != nil {
		f.mcpMu.Lock()
		if f.mcpSess == nil {
			f.mcpSess = map[string]*mcpSession{}
		}
		f.mcpMu.Unlock()
	}
}

func (f *Factory) rehydrateDomains() error {
	if err := f.rehydratePeople(); err != nil {
		return err
	}
	rows, err := f.listKind("domain")
	if err != nil {
		return err
	}
	for _, raw := range rows {
		d, err := decode[model.Domain](raw)
		if err != nil {
			return err
		}
		if err := f.restoreDomainRuntime(d, true); err != nil {
			return err
		}
	}
	f.event("rehydrate", map[string]any{"domains": len(rows)})
	return nil
}

func copyStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func cryptoSeed() int64 {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return 1
	}
	seed := int64(binary.LittleEndian.Uint64(buf[:]))
	if seed == 0 {
		return 1
	}
	return seed
}

func (f *Factory) loadGovernance() {
	if raw, err := f.Store.GetGovernance("families"); err == nil && raw != "" {
		_ = json.Unmarshal([]byte(raw), &f.Families)
	}
	if raw, err := f.Store.GetGovernance("final_ids"); err == nil && raw != "" {
		_ = json.Unmarshal([]byte(raw), &f.FinalIDs)
	}
	if raw, err := f.Store.GetGovernance("assess_use"); err == nil && raw != "" {
		_ = json.Unmarshal([]byte(raw), &f.AssessUse)
	}
	if f.Families == nil {
		f.Families = map[string]string{}
	}
	if f.FinalIDs == nil {
		f.FinalIDs = map[string]bool{}
	}
	if f.AssessUse == nil {
		f.AssessUse = map[string]int{}
	}
}

func (f *Factory) persistGovernance() {
	f.mu.RLock()
	families, _ := json.Marshal(f.Families)
	finals, _ := json.Marshal(f.FinalIDs)
	assess, _ := json.Marshal(f.AssessUse)
	f.mu.RUnlock()
	_ = f.Store.PutGovernance("families", string(families))
	_ = f.Store.PutGovernance("final_ids", string(finals))
	_ = f.Store.PutGovernance("assess_use", string(assess))
}

func (f *Factory) Close() error {
	f.StopInvestigations()
	f.webhooks.close(webhookDrainTimeout)
	f.persistGovernance()
	f.closeMCP()
	f.closeTargets()
	f.closeDeclaratives()
	if f.broker != nil {
		_ = f.broker.Close()
		f.broker = nil
	}
	return f.Store.Close()
}

func (f *Factory) closeTargets() {
	f.mu.Lock()
	targets := make([]target.Target, 0, len(f.Targets))
	for _, item := range f.Targets {
		targets = append(targets, item)
	}
	f.Targets = map[string]target.Target{}
	f.mu.Unlock()
	for _, item := range targets {
		closeTarget(item)
	}
}

func closeTarget(t target.Target) {
	if c, ok := t.(interface{ Close() error }); ok {
		_ = c.Close()
	}
}

func (f *Factory) ProviderFor(role string) providers.Provider {
	if p := f.Roles.For(role); p != nil {
		return p
	}
	if f.Provider != nil {
		return f.Provider
	}
	return providers.NewOffline()
}

func (f *Factory) workerProvider() providers.Provider {
	return f.ProviderFor("worker")
}

// SaveRecordForTest persists a record for deterministic resume tests.
func (f *Factory) SaveRecordForTest(kind, id string, obj any) error {
	return f.save(kind, id, obj)
}

func (f *Factory) save(kind string, id string, obj any) error {
	if f.SaveHook != nil {
		if err := f.SaveHook(kind, id); err != nil {
			return err
		}
	}
	if kind == "drift_sample" {
		f.lessons().InvalidateDriftCache()
	}
	if kind == "domain" {
		if d, ok := obj.(model.Domain); ok {
			if err := f.persistDomainSecrets(&d); err != nil {
				return err
			}
			obj = d
		}
	}
	if run, ok := obj.(model.InvestigationRun); ok && kind == "investigation_run" {
		_, err := f.putRun(run)
		return err
	}
	if kind == "investigation_run" || kind == "dataset_snapshot" {
		obj = redact.PersonalValue(obj)
	}
	return f.Store.Put(kind, id, obj)
}

// putInForce stores a new configuration and the domain that points at it, both or
// neither, with the same preparation that save gives each of them.
func (f *Factory) putInForce(d model.Domain, cfg model.Configuration) error {
	if f.SaveHook != nil {
		for kind, id := range map[string]string{"domain": d.ID, "configuration": cfg.ID} {
			if err := f.SaveHook(kind, id); err != nil {
				return err
			}
		}
	}
	if err := f.persistDomainSecrets(&d); err != nil {
		return err
	}
	return f.Store.PutInForce(d, cfg)
}

// preserveSettledCase keeps a human decision from being overwritten by a stale
// Propose/Check/worker write that loaded the case before Decide completed it.
func (f *Factory) preserveSettledCase(c model.Case) model.Case {
	stored, err := f.getCase(c.ID)
	if err != nil {
		return c
	}
	if stored.DecisionID != "" && c.DecisionID == "" {
		c.DecisionID = stored.DecisionID
	}
	if !stored.Condition.Open() && c.Condition.Open() {
		c.Condition = stored.Condition
		c.FailureReason = stored.FailureReason
	}
	return c
}

func (f *Factory) saveCase(c model.Case) error {
	return f.save("case", c.ID, f.preserveSettledCase(c))
}

func (f *Factory) event(kind string, body map[string]any) {
	safe, _ := redact.Value(body).(map[string]any)
	if safe == nil {
		safe = map[string]any{}
	}
	if strings.HasPrefix(kind, "discovery_") || strings.HasPrefix(kind, "investigation_") {
		if personal, ok := redact.PersonalValue(safe).(map[string]any); ok {
			safe = personal
		}
	}
	_ = f.Store.AppendEvent(f.Clock.NowISO(), kind, safe)
	if !streamsDisabled() {
		f.publishEventStreams(kind, safe)
	}
}

func (f *Factory) refuse(op, reason string) error {
	f.event("refusal", map[string]any{"operation": op, "reason": reason})
	return errs.Refuse(reason)
}

func decode[T any](raw map[string]any) (T, error) { return store.Decode[T](raw) }

func (f *Factory) getDomain(id string) (model.Domain, error) {
	d, err := store.GetTyped[model.Domain](f.Store, "domain", id)
	if err != nil {
		return model.Domain{}, err
	}
	if d.ID == "" {
		return model.Domain{}, errs.Refuse("unknown domain " + id)
	}
	if err := f.rehydrateDomainSecrets(&d); err != nil {
		return model.Domain{}, err
	}
	if d.Disabled {
		return d, errs.Refuse("domain " + id + " is disabled")
	}
	_ = f.ensureDomainRuntime(d)
	return d, nil
}

func (f *Factory) getCase(id string) (model.Case, error) {
	c, err := store.GetTyped[model.Case](f.Store, "case", id)
	if err != nil || c.ID == "" {
		return model.Case{}, errs.Refuse("unknown case " + id)
	}
	return c, nil
}

func (f *Factory) getCaseTx(tx *sql.Tx, id string) (model.Case, error) {
	raw, err := f.Store.GetTx(tx, "case", id)
	if err != nil || raw == nil {
		return model.Case{}, errs.Refuse("unknown case " + id)
	}
	return decode[model.Case](raw)
}

func (f *Factory) getConfig(id string) (model.Configuration, error) {
	cfg, err := store.GetTyped[model.Configuration](f.Store, "configuration", id)
	if err != nil || cfg.ID == "" {
		return model.Configuration{}, errs.Refuse("unknown configuration " + id)
	}
	return cfg, nil
}

func (f *Factory) getProposal(id string) (model.Proposal, error) {
	prop, err := store.GetTyped[model.Proposal](f.Store, "proposal", id)
	if err != nil || prop.ID == "" {
		return model.Proposal{}, errs.Refuse("unknown proposal " + id)
	}
	return prop, nil
}

func (f *Factory) getProposalTx(tx *sql.Tx, id string) (model.Proposal, error) {
	raw, err := f.Store.GetTx(tx, "proposal", id)
	if err != nil || raw == nil {
		return model.Proposal{}, errs.Refuse("unknown proposal " + id)
	}
	return decode[model.Proposal](raw)
}

func (f *Factory) getAction(id string) (model.Action, error) {
	action, err := store.GetTyped[model.Action](f.Store, "action", id)
	if err != nil || action.ID == "" {
		return model.Action{}, errs.Refuse("unknown action " + id)
	}
	return action, nil
}

func (f *Factory) getLesson(id string) (model.Lesson, error) {
	lesson, err := store.GetTyped[model.Lesson](f.Store, "lesson", id)
	if err != nil || lesson.ID == "" {
		return model.Lesson{}, errs.Refuse("unknown lesson " + id)
	}
	return lesson, nil
}

func (f *Factory) RegisterPerson(p model.Person) error {
	f.mu.Lock()
	f.People[f.mapKey(p.ID)] = p
	f.mu.Unlock()
	return f.save("person", p.ID, p)
}

func (f *Factory) RegisterSource(domainID string, src source.Source) {
	f.mu.Lock()
	if f.CustomSources == nil {
		f.CustomSources = map[string]source.Source{}
	}
	key := f.mapKey(domainID)
	f.CustomSources[key] = src
	f.Sources[key] = source.Bind(src, f.Declaratives[key])
	f.mu.Unlock()
}
func (f *Factory) RegisterTarget(name string, t target.Target) {
	f.mu.Lock()
	f.Targets[f.mapKey(name)] = t
	f.mu.Unlock()
}

func (f *Factory) UnregisterTarget(name string) {
	f.mu.Lock()
	key := f.mapKey(name)
	item := f.Targets[key]
	delete(f.Targets, key)
	f.mu.Unlock()
	closeTarget(item)
}

func (f *Factory) ListTargetNames() []string {
	f.mu.RLock()
	defer f.mu.RUnlock()
	names := make([]string, 0, len(f.Targets))
	for key := range f.Targets {
		if !f.ownsMapKey(key) {
			continue
		}
		_, name := splitTenantMapKey(key)
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func (f *Factory) sourceFor(domainID string) source.Source {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.Sources[f.mapKey(domainID)]
}

func (f *Factory) targetFor(name string) target.Target {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.Targets[f.mapKey(name)]
}

func (f *Factory) loadedDomain(id string) LoadedDomain {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.Domains[f.mapKey(id)]
}

func (f *Factory) person(id string) (model.Person, error) {
	f.mu.RLock()
	if p, ok := f.People[f.mapKey(id)]; ok {
		f.mu.RUnlock()
		return p, nil
	}
	f.mu.RUnlock()
	raw, err := f.Store.Get("person", id)
	if err != nil || raw == nil {
		return model.Person{}, errs.Refuse("unknown person " + id)
	}
	p, err := decode[model.Person](raw)
	if err == nil {
		f.mu.Lock()
		f.People[f.mapKey(id)] = p
		f.mu.Unlock()
	}
	return p, err
}

func hasAuthority(person model.Person, domain model.Domain, action string) bool {
	return governance.HasAuthority(person, domain, action)
}

func (f *Factory) ReserveBudget(domainID string, amount float64) (string, error) {
	d, err := f.getDomain(domainID)
	if err != nil {
		return "", err
	}
	id, err := f.Store.ReserveBudget(domainID, amount, d.LimitUSD())
	if err != nil {
		return "", f.refuse("budget", "committed spending would exceed the domain limit")
	}
	return id, nil
}

func (f *Factory) BudgetSnapshot(domainID string) (map[string]float64, error) {
	d, err := f.getDomain(domainID)
	if err != nil {
		return nil, err
	}
	return f.Store.BudgetSnapshot(domainID, d.LimitUSD())
}

func (f *Factory) Define(in DefineInput) (model.Domain, model.Configuration, error) {
	if err := f.authorizeDefine(in.CallerID); err != nil {
		return model.Domain{}, model.Configuration{}, err
	}
	if in.FromHTTP {
		if err := refuseHTTPStdioMCP(in.MCP); err != nil {
			return model.Domain{}, model.Configuration{}, f.refuse("Define", err.Error())
		}
		if err := refuseHTTPSources(in.Sources, in.MCP); err != nil {
			return model.Domain{}, model.Configuration{}, f.refuse("Define", err.Error())
		}
		if err := refuseHTTPMCPEnv(in.MCP); err != nil {
			return model.Domain{}, model.Configuration{}, f.refuse("Define", err.Error())
		}
		if err := refuseHTTPFallbackBaseURL(in.FallbackChain); err != nil {
			return model.Domain{}, model.Configuration{}, f.refuse("Define", err.Error())
		}
	}
	held := map[string]bool{}
	for _, p := range in.People {
		for _, a := range p.Authorities {
			held[a] = true
		}
	}
	var missing []string
	for name := range in.Authorities {
		if !held[name] {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return model.Domain{}, model.Configuration{}, f.refuse("Define", "nobody holds the authority that it names: "+strings.Join(missing, ", "))
	}
	if err := model.CheckSpending(in.SpendingLimit, in.UnlimitedSpending); err != nil {
		return model.Domain{}, model.Configuration{}, f.refuse("Define", err.Error())
	}
	for _, p := range in.People {
		if err := f.RegisterPerson(p); err != nil {
			return model.Domain{}, model.Configuration{}, err
		}
	}
	if len(in.AllowedAnswers) == 0 && len(in.AnswerFields) == 0 && !investigate.IsInvestigationTask(in.PatternVocab.Tasks) {
		return model.Domain{}, model.Configuration{}, f.refuse("Define", "allowed_answers or answer_fields is required")
	}
	if err := checks.ValidateAll(in.Checks); err != nil {
		return model.Domain{}, model.Configuration{}, f.refuse("Define", err.Error())
	}
	if in.MaxAttempts == 0 {
		in.MaxAttempts = 3
	}
	if in.DecisionChangeRuns == 0 {
		in.DecisionChangeRuns = 5
	}
	reviewRate := 0.2
	if in.RandomReviewRate != nil {
		reviewRate = *in.RandomReviewRate
		if reviewRate < 0 {
			reviewRate = 0
		}
	}
	require := true
	if in.RequireTargetStateForPreview != nil {
		require = *in.RequireTargetStateForPreview
	}
	if in.UnitCosts == nil {
		in.UnitCosts = map[string]float64{"propose": 1, "check": 0.1}
	}
	if in.HourlyReviewCost == 0 {
		in.HourlyReviewCost = 60
	}
	if in.PackID == "" {
		in.PackID = "inline"
	}
	if in.PackVersion == "" {
		in.PackVersion = "1"
	}
	id := in.DomainID
	if id == "" {
		id = ids.New("dom")
	}
	var parent *model.Configuration
	preserved := []string{}
	var prevDomain *model.Domain
	if raw, err := f.Store.Get("domain", id); err != nil {
		return model.Domain{}, model.Configuration{}, err
	} else if raw != nil {
		prev, err := decode[model.Domain](raw)
		if err != nil {
			return model.Domain{}, model.Configuration{}, err
		}
		prevDomain = &prev
		if prev.CurrentConfigurationID != "" {
			if cfg, cfgErr := f.getConfig(prev.CurrentConfigurationID); cfgErr == nil {
				parent = &cfg
				preserved = f.activeLessonIDsForDomain(id, cfg)
			}
		}
	}
	if !model.ValidExecutionMode(in.ExecutionMode) {
		return model.Domain{}, model.Configuration{}, f.refuse("Define", "execution_mode must be live, practice, or shadow")
	}
	executionMode := model.NormalizeExecutionMode(in.ExecutionMode)
	if in.ExecutionMode == "" && prevDomain != nil && prevDomain.ExecutionMode != "" {
		executionMode = model.NormalizeExecutionMode(prevDomain.ExecutionMode)
	}
	requestedTeam := strings.TrimSpace(in.TeamMode)
	if requestedTeam == "" && prevDomain != nil && prevDomain.RequestedTeamMode != "" {
		requestedTeam = prevDomain.RequestedTeamMode
	}
	if requestedTeam == "" {
		requestedTeam = model.TeamSingle
	}
	if requestedTeam != model.TeamSingle && requestedTeam != model.TeamSpecialists {
		return model.Domain{}, model.Configuration{}, f.refuse("Define", "team_mode must be single or specialists")
	}
	if err := validateSpecialistOwnership(in.Specialists); err != nil {
		return model.Domain{}, model.Configuration{}, f.refuse("Define", err.Error())
	}
	runtimeTeam := model.TeamSingle
	var gate *model.BaselineGate
	overrideReason, overriddenBy := "", ""
	if prevDomain != nil {
		runtimeTeam = first(prevDomain.TeamMode, model.TeamSingle)
		gate = prevDomain.BaselineGate
		overrideReason = prevDomain.TeamOverrideReason
		overriddenBy = prevDomain.TeamOverriddenBy
	}
	if requestedTeam == model.TeamSingle {
		runtimeTeam = model.TeamSingle
	} else if !requireBaselineGate(in.SpecialistPolicy) {
		runtimeTeam = model.TeamSpecialists
	} else if gate != nil && (gate.Status == model.GatePassed || gate.Status == model.GateOverridden) {
		runtimeTeam = model.TeamSpecialists
	} else {
		runtimeTeam = model.TeamSingle
	}
	d := model.Domain{
		ID: id, Goal: in.Goal, CaseDefinition: in.CaseDefinition, AllowedAnswers: in.AllowedAnswers,
		AnswerFields: in.AnswerFields, AllowedActions: in.AllowedActions, Authorities: in.Authorities, Risk: in.Risk,
		SpendingLimit: in.SpendingLimit, UnlimitedSpending: in.UnlimitedSpending, HMax: in.HMax, ExpertTimeLimit: in.ExpertTimeLimit,
		CannotAnswerScore: in.CannotAnswerScore, PersonMustDecideScore: in.PersonMustDecideScore,
		PersonRequired: in.PersonRequired,
		PackID:         in.PackID, PackVersion: in.PackVersion, MaxAttempts: in.MaxAttempts,
		DecisionChangeRuns: in.DecisionChangeRuns, RandomReviewRate: reviewRate,
		RequireTargetStateForPreview: require, HighRiskRequiresTwoPeople: in.HighRiskRequiresTwoPeople,
		Words: in.Words, Examples: in.Examples, Sources: in.Sources, Checks: in.Checks,
		UnitCosts: in.UnitCosts, HourlyReviewCost: in.HourlyReviewCost, Skill: in.Skill,
		OfflineRules: in.OfflineRules, DomainVersion: in.DomainVersion,
		MCP: mcpServersFrom(in.MCP), MaxToolSteps: in.MaxToolSteps, MaxTurns: in.MaxTurns, MaxTokens: in.MaxTokens,
		MCPReadOnly: in.MCPReadOnly, MutatingTools: append([]string{}, in.MutatingTools...),
		ReadOnlyTools:      append([]string{}, in.ReadOnlyTools...),
		ToolTimeoutSeconds: in.ToolTimeoutSeconds, DomainDir: in.DomainDir,
		ExecutionMode: executionMode, TeamMode: runtimeTeam, RequestedTeamMode: requestedTeam,
		Specialists: append([]model.SpecialistTemplate{}, in.Specialists...), SpecialistPolicy: normalizeSpecialistPolicy(in.SpecialistPolicy),
		AdversarialVerifier: normalizeVerifier(in.AdversarialVerifier), Escalation: normalizeEscalation(in.Escalation),
		SwarmPolicy:  normalizeSwarmDiscovery(normalizeSwarmPolicy(in.SwarmPolicy, in.SpecialistPolicy)),
		BaselineGate: gate, TeamOverrideReason: overrideReason, TeamOverriddenBy: overriddenBy,
		DecisionMemory: in.DecisionMemory, Memory: in.Memory, Triggers: append([]model.TriggerSpec{}, in.Triggers...),
		DownstreamDomains:   append([]model.PipelineLink{}, in.DownstreamDomains...),
		PipelineLinks:       append([]model.PipelineLink{}, in.PipelineLinks...),
		Extends:             append([]string{}, in.Extends...),
		Provenance:          in.Provenance,
		Capabilities:        append([]model.Capability{}, in.Capabilities...),
		Harness:             in.Harness,
		TaintPolicy:         in.TaintPolicy,
		ReviewOps:           in.ReviewOps,
		Arbiter:             normalizeArbiter(in.Arbiter),
		CodeMode:            normalizeCodeMode(in.CodeMode),
		FallbackChain:       append([]model.FallbackHop{}, in.FallbackChain...),
		RolePrompts:         copyStringMap(in.RolePrompts),
		Scoring:             in.Scoring,
		OutcomePull:         in.OutcomePull,
		UnknownAvailability: in.UnknownAvailability,
		HarmPolicy:          in.HarmPolicy,
		Discovery:           in.Discovery,
		GovernanceMode:      strings.TrimSpace(in.GovernanceMode),
		DeferredPolicy:      in.DeferredPolicy,
		PatternMonitor:      in.PatternMonitor,
		PatternVocab:        in.PatternVocab,
		DoneCriteria:        in.DoneCriteria,
		Replication:         in.Replication,
		Replay:              in.Replay,
		TriageCascade:       in.TriageCascade,
		Intake:              in.Intake,
		TrustLadder:         normalizeTrustLadder(in.TrustLadder),
		Critic:              normalizeCritic(in.Critic),
		ToolGuardrail:       normalizeInjectionConfig(in.ToolGuardrail),
		CommandPolicy:       in.CommandPolicy,
		EdgeCompress:        in.EdgeCompress,
		WebSearch:           in.WebSearch,
		OutcomeAutonomy:     normalizeOutcomeAutonomy(in.OutcomeAutonomy),
	}
	d.GovernanceMode = governance.NewDomainMode(d, prevDomain)
	if prevDomain != nil && strings.TrimSpace(in.Memory.GovernanceMode) == "" && domainGovernanceMode(d) == domainGovernanceMode(*prevDomain) {
		d.Memory.GovernanceMode = prevDomain.Memory.GovernanceMode
	}
	d.Memory = normalizeMemoryConfig(d)
	if in.TriageCascade != nil {
		normalized, cascadeErr := observe.NormalizeTriageCascade(in.TriageCascade)
		if cascadeErr != nil {
			return model.Domain{}, model.Configuration{}, f.refuse("Define", cascadeErr.Error())
		}
		d.TriageCascade = normalized
	}
	if in.Intake != nil && len(in.Intake.Questions) > model.MaxIntakeQuestions {
		return model.Domain{}, model.Configuration{}, f.refuse("Define", "intake.questions allows at most five questions")
	}
	if in.DoneCriteria != nil {
		normalized, normErr := done.Normalize(*in.DoneCriteria)
		if normErr != nil {
			return model.Domain{}, model.Configuration{}, f.refuse("Define", normErr.Error())
		}
		d.DoneCriteria = &normalized
	}
	if links, linkErr := normalizePipelineLinks(domainLinks(d)); linkErr != nil {
		return model.Domain{}, model.Configuration{}, f.refuse("Define", linkErr.Error())
	} else if len(links) > 0 {
		d.PipelineLinks = links
		d.DownstreamDomains = links
	}
	if prevDomain != nil && !in.DecisionMemory.Enabled && in.DecisionMemory.TopK == 0 && prevDomain.DecisionMemory.Enabled {
		d.DecisionMemory = prevDomain.DecisionMemory
	}
	if prevDomain != nil && !in.Memory.Enabled && in.Memory.GovernanceMode == "" && (prevDomain.Memory.Enabled || prevDomain.Memory.GovernanceMode != "") {
		d.Memory = prevDomain.Memory
	}
	if prevDomain != nil && len(d.Specialists) == 0 && investigationDomain(d) && stewardStaffed(*prevDomain) {
		// A pack that names no agents keeps the ones the steward designed for it.
		d.Specialists = prevDomain.Specialists
	}
	if prevDomain != nil && len(d.PinnedAddons) == 0 {
		d.PinnedAddons = append([]string{}, prevDomain.PinnedAddons...)
	}
	cfg := f.newConfiguration(d, parent, preserved)
	d.CurrentConfigurationID = cfg.ID
	if err := f.putInForce(d, cfg); err != nil {
		return d, cfg, err
	}
	if err := f.persistDomainTriggers(d); err != nil {
		return d, cfg, err
	}
	for _, lessonID := range preserved {
		lesson, err := f.getLesson(lessonID)
		if err != nil {
			return d, cfg, err
		}
		lesson.ConfigurationID = cfg.ID
		if err := f.save("lesson", lesson.ID, lesson); err != nil {
			return d, cfg, err
		}
	}
	if err := f.Store.UpdateBudgetLimit(d.ID, d.LimitUSD()); err != nil {
		return d, cfg, err
	}
	f.event("define", map[string]any{"domain_id": d.ID, "configuration_id": cfg.ID, "preserved_lessons": preserved})
	if err := f.bindDeclarativeSources(&domains.Domain{ID: d.ID, Sources: in.Sources, MCP: in.MCP}, in.FromHTTP); err != nil {
		return d, cfg, err
	}
	f.rememberLoadedDomain(d, in.MCP, in.RolePrompts, in.FromHTTP)
	f.markRuntimeReady(d.ID)
	return d, cfg, nil
}

func (f *Factory) activeLessonIDsForDomain(domainID string, cfg model.Configuration) []string {
	seen := map[string]bool{}
	var out []string
	add := func(id string) {
		if id == "" || seen[id] {
			return
		}
		lesson, err := f.getLesson(id)
		if err != nil || lesson.DomainID != domainID || lesson.State != model.LessonActive {
			return
		}
		seen[id] = true
		out = append(out, id)
	}
	for _, id := range cfg.ActiveLessonIDs {
		add(id)
	}
	all, err := f.Store.Find("lesson", "domain_id", domainID)
	if err != nil {
		return out
	}
	for _, raw := range all {
		lesson, err := decode[model.Lesson](raw)
		if err != nil || lesson.State != model.LessonActive {
			continue
		}
		add(lesson.ID)
	}
	return out
}

func (f *Factory) LessonRuntimeActive(lesson model.Lesson) bool {
	if lesson.State != model.LessonActive {
		return false
	}
	d, err := f.getDomain(lesson.DomainID)
	if err != nil {
		return false
	}
	cfg, err := f.getConfig(d.CurrentConfigurationID)
	if err != nil {
		return false
	}
	return contains(cfg.ActiveLessonIDs, lesson.ID)
}

func (f *Factory) LessonViews() ([]map[string]any, error) {
	rows, err := f.listKind("lesson")
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(rows))
	for _, raw := range rows {
		lesson, err := decode[model.Lesson](raw)
		if err != nil {
			return nil, err
		}
		view := clone(raw)
		view["runtime_active"] = f.LessonRuntimeActive(lesson)
		if lesson.State == model.LessonActive && !f.LessonRuntimeActive(lesson) {
			view["state"] = string(model.LessonPaused)
			view["display_state"] = "inactive"
		} else {
			view["display_state"] = string(lesson.State)
		}
		out = append(out, view)
	}
	return out, nil
}

func (f *Factory) newConfiguration(d model.Domain, parent *model.Configuration, lessons []string) model.Configuration {
	version := 1
	parentID := ""
	if parent != nil {
		version = parent.Version + 1
		parentID = parent.ID
	}
	if runtime, err := f.runtimeDomain(d); err == nil {
		d = runtime
	}
	checks := []string{}
	for _, c := range d.Checks {
		if name, ok := c["name"].(string); ok && name != "" {
			checks = append(checks, name)
			continue
		}
		if id, ok := c["id"].(string); ok && id != "" {
			checks = append(checks, id)
		}
	}
	if len(checks) == 0 {
		checks = []string{"format", "allowed", "citations"}
	}
	instructions := "Answer within the allowed set for: " + d.Goal
	if d.Skill != "" {
		instructions += "\n" + d.Skill
	}
	arbiterModel := providers.ModelOf(f.ProviderFor(providers.RoleArbiter))
	if modelID := strings.TrimSpace(d.Arbiter.Model); modelID != "" {
		arbiterModel = modelID
	}
	return model.Configuration{
		ID: ids.New("cfg"), DomainID: d.ID, Version: version, Goal: d.Goal, Instructions: instructions,
		Models: map[string]any{
			"provider": f.Provider.Name(),
			"worker":   providers.ModelOf(f.ProviderFor(providers.RoleWorker)),
			"steward":  providers.ModelOf(f.ProviderFor(providers.RoleSteward)),
			"judge":    providers.ModelOf(f.ProviderFor(providers.RoleJudge)),
			"arbiter":  arbiterModel,
		}, Tools: append([]string{}, d.AllowedActions...),
		Checks: checks, Team: configurationTeam(d), ActiveLessonIDs: append([]string{}, lessons...),
		PackID: d.PackID, PackVersion: d.PackVersion, CreatedAt: f.Clock.NowISO(), ParentID: parentID,
	}
}

func Float64Ptr(v float64) *float64 { return &v }

// AdmitOptions opens a case, optionally with inline evidence.
type AdmitOptions = observe.AdmitOptions

// InlineEvidence is one named fact attached to a past case.
type InlineEvidence = observe.InlineEvidence

// IntakeConfirmInput confirms or corrects a pending clarify-first intake.
type IntakeConfirmInput = observe.IntakeConfirmInput

// TriageRequest runs a declared cascade over a set of items.
type TriageRequest = observe.TriageRequest

// SetIntakeDefaultOffForTests lets intake tests exercise the production default.
func SetIntakeDefaultOffForTests(off bool) { observe.SetIntakeDefaultOffForTests(off) }

func (f *Factory) LoadDomain(dir string, people []model.Person) (model.Domain, model.Configuration, error) {
	return f.LoadDomainAs("", dir, people)
}

func (f *Factory) LoadDomainAs(callerID, dir string, people []model.Person) (model.Domain, model.Configuration, error) {
	return f.loadDomainAs(callerID, dir, people, false, "")
}

func (f *Factory) LoadDomainFromAPI(callerID, dir string, people []model.Person) (model.Domain, model.Configuration, error) {
	return f.LoadDomainFromAPIRoot(callerID, dir, people, "")
}

func (f *Factory) LoadDomainFromAPIRoot(callerID, dir string, people []model.Person, allowRoot string) (model.Domain, model.Configuration, error) {
	return f.loadDomainAs(callerID, dir, people, true, allowRoot)
}

func (f *Factory) loadDomainAs(callerID, dir string, people []model.Person, fromHTTP bool, allowRoot string) (model.Domain, model.Configuration, error) {
	opts := domains.LoadOptions{FromHTTP: fromHTTP, WriteLock: !fromHTTP}
	if fromHTTP {
		opts.AllowRoot = allowRoot
	}
	loaded, err := domains.LoadWith(dir, opts)
	if err != nil {
		return model.Domain{}, model.Configuration{}, err
	}
	if err := supply.RefuseSecrets(dir); err != nil {
		return model.Domain{}, model.Configuration{}, f.refuse("LoadDomain", err.Error())
	}
	return f.defineLoaded(callerID, loaded, people, fromHTTP)
}

func (f *Factory) LoadDomainDefinition(loaded *domains.Domain, people []model.Person) (model.Domain, model.Configuration, error) {
	return f.LoadDomainDefinitionAs("", loaded, people)
}

func (f *Factory) LoadDomainDefinitionAs(callerID string, loaded *domains.Domain, people []model.Person) (model.Domain, model.Configuration, error) {
	if loaded == nil {
		return model.Domain{}, model.Configuration{}, f.refuse("Define", "domain definition is required")
	}
	domains.FillInvestigationDefaults(loaded)
	if loaded.ID == "" || loaded.Goal == "" || loaded.CaseDefinition == "" {
		return model.Domain{}, model.Configuration{}, fmt.Errorf("domain manifest is missing id, goal, or case_definition")
	}
	if loaded.HMax <= 0 || loaded.ExpertTimeLimit <= 0 {
		return model.Domain{}, model.Configuration{}, fmt.Errorf("harm limit h_max and expert time T must be positive")
	}
	if err := model.CheckSpending(loaded.SpendingLimit, loaded.UnlimitedSpending); err != nil {
		return model.Domain{}, model.Configuration{}, err
	}
	if len(loaded.AllowedAnswers) == 0 && len(loaded.AnswerFields) == 0 && !investigate.IsInvestigationTask(loaded.PatternVocab.Tasks) {
		return model.Domain{}, model.Configuration{}, fmt.Errorf("allowed_answers or answer_fields is required")
	}
	if strings.TrimSpace(loaded.Skill) == "" {
		return model.Domain{}, model.Configuration{}, fmt.Errorf("SKILL.md is required")
	}
	if len(loaded.Extends) > 0 && strings.TrimSpace(loaded.Dir) == "" {
		return model.Domain{}, model.Configuration{}, fmt.Errorf("extends requires a domain folder path")
	}
	if err := domains.ValidateDefinition(loaded); err != nil {
		return model.Domain{}, model.Configuration{}, err
	}
	return f.defineLoaded(callerID, loaded, people, false)
}

func (f *Factory) LoadDomainDefinitionFromAPI(callerID string, loaded *domains.Domain, people []model.Person) (model.Domain, model.Configuration, error) {
	if loaded == nil {
		return model.Domain{}, model.Configuration{}, f.refuse("Define", "domain definition is required")
	}
	domains.FillInvestigationDefaults(loaded)
	if loaded.ID == "" || loaded.Goal == "" || loaded.CaseDefinition == "" {
		return model.Domain{}, model.Configuration{}, fmt.Errorf("domain manifest is missing id, goal, or case_definition")
	}
	if loaded.HMax <= 0 || loaded.ExpertTimeLimit <= 0 {
		return model.Domain{}, model.Configuration{}, fmt.Errorf("harm limit h_max and expert time T must be positive")
	}
	if err := model.CheckSpending(loaded.SpendingLimit, loaded.UnlimitedSpending); err != nil {
		return model.Domain{}, model.Configuration{}, err
	}
	if len(loaded.AllowedAnswers) == 0 && len(loaded.AnswerFields) == 0 && !investigate.IsInvestigationTask(loaded.PatternVocab.Tasks) {
		return model.Domain{}, model.Configuration{}, fmt.Errorf("allowed_answers or answer_fields is required")
	}
	if strings.TrimSpace(loaded.Skill) == "" {
		return model.Domain{}, model.Configuration{}, fmt.Errorf("SKILL.md is required")
	}
	if len(loaded.Extends) > 0 {
		return model.Domain{}, model.Configuration{}, f.refuse("Define", "HTTP API cannot resolve inline extends; load a domain folder path")
	}
	if err := domains.ValidateDefinition(loaded); err != nil {
		return model.Domain{}, model.Configuration{}, err
	}
	return f.defineLoaded(callerID, loaded, people, true)
}

func (f *Factory) defineLoaded(callerID string, loaded *domains.Domain, people []model.Person, fromHTTP bool) (model.Domain, model.Configuration, error) {
	if fromHTTP && len(loaded.ActionTargets) > 0 {
		return model.Domain{}, model.Configuration{}, f.refuse("Define", "HTTP API cannot configure action targets; use operator serve flags or a targets config file")
	}
	if f.WithoutSkills {
		stripped := *loaded
		stripped.Skill = ""
		loaded = &stripped
	}
	if len(people) == 0 {
		auths := []string{"owner"}
		for name := range loaded.Authorities {
			if name != "owner" {
				auths = append(auths, name)
			}
		}
		people = []model.Person{{ID: "owner-1", Name: "Owner", Authorities: auths}}
	}
	d, cfg, err := f.Define(DefineInput{
		CallerID: callerID, FromHTTP: fromHTTP,
		Goal: loaded.Goal, Examples: loaded.Examples, Authorities: loaded.Authorities, People: people,
		AllowedAnswers: loaded.AllowedAnswers, AnswerFields: loaded.AnswerFields, AllowedActions: loaded.AllowedActions, CaseDefinition: loaded.CaseDefinition,
		Risk: loaded.Risk, SpendingLimit: loaded.SpendingLimit, UnlimitedSpending: loaded.UnlimitedSpending, HMax: loaded.HMax, ExpertTimeLimit: loaded.ExpertTimeLimit,
		CannotAnswerScore: loaded.CannotAnswerScore, PersonMustDecideScore: loaded.PersonMustDecideScore,
		PersonRequired: loaded.PersonRequired,
		PackID:         loaded.ID, PackVersion: loaded.Version, DomainID: loaded.ID, Sources: loaded.Sources, Checks: loaded.Checks,
		Words: loaded.Words, RandomReviewRate: loaded.RandomReviewRate, Skill: loaded.Skill, OfflineRules: loaded.OfflineRules,
		DomainVersion: loaded.Hash, HighRiskRequiresTwoPeople: loaded.HighRiskRequiresTwoPeople, MaxAttempts: loaded.MaxAttempts,
		MCP: loaded.MCP, MaxToolSteps: loaded.MaxToolSteps, MaxTurns: loaded.MaxTurns, MaxTokens: loaded.MaxTokens, MCPReadOnly: loaded.MCPReadOnly,
		MutatingTools: loaded.MutatingTools, ReadOnlyTools: loaded.ReadOnlyTools, ToolTimeoutSeconds: loaded.ToolTimeoutSeconds, DomainDir: loaded.Dir,
		ExecutionMode: loaded.ExecutionMode, TeamMode: loaded.TeamMode, Specialists: loaded.Specialists, SpecialistPolicy: loaded.SpecialistPolicy,
		AdversarialVerifier: loaded.AdversarialVerifier, Escalation: loaded.Escalation, SwarmPolicy: loaded.SwarmPolicy,
		DecisionMemory: loaded.DecisionMemory, Memory: loaded.Memory, Triggers: loaded.Triggers,
		DownstreamDomains: loaded.DownstreamDomains, PipelineLinks: loaded.PipelineLinks,
		Extends: loaded.Extends, Provenance: provenanceFrom(loaded),
		Capabilities: loaded.Capabilities, Harness: loaded.Harness, TaintPolicy: loaded.TaintPolicy,
		ReviewOps: loaded.ReviewOps, Arbiter: loaded.Arbiter, CodeMode: loaded.CodeMode,
		FallbackChain: loaded.FallbackChain, UnitCosts: loaded.UnitCosts,
		RolePrompts: loaded.RolePrompts,
		Scoring:     loaded.Scoring, OutcomePull: loaded.OutcomePull, UnknownAvailability: loaded.UnknownAvailability,
		HarmPolicy: loaded.HarmPolicy, Discovery: loaded.Discovery,
		GovernanceMode: loaded.GovernanceMode, DeferredPolicy: loaded.DeferredPolicy, PatternMonitor: loaded.PatternMonitor,
		PatternVocab: loaded.PatternVocab, DoneCriteria: loaded.DoneCriteria, Replication: loaded.Replication, Replay: loaded.Replay,
		TriageCascade: loaded.TriageCascade, Intake: loaded.Intake,
		TrustLadder: loaded.TrustLadder, Critic: loaded.Critic,
		ToolGuardrail: loaded.ToolGuardrail, CommandPolicy: loaded.CommandPolicy,
		EdgeCompress: loaded.EdgeCompress, WebSearch: loaded.WebSearch,
		OutcomeAutonomy: loaded.OutcomeAutonomy,
	})
	if err != nil {
		return d, cfg, err
	}
	if len(loaded.Addons) > 0 {
		if err := f.pinDeclaredAddons(d.ID, loaded.Addons, first(callerID, "operator")); err != nil {
			return d, cfg, err
		}
		if err := f.refreshDomainRuntime(d); err != nil {
			return d, cfg, err
		}
		if refreshed, getErr := f.getDomain(d.ID); getErr == nil {
			d = refreshed
			if cfg2, cfgErr := f.getConfig(d.CurrentConfigurationID); cfgErr == nil {
				cfg = cfg2
			}
		}
	}
	if err := f.persistLoadedMCPSecrets(d.ID, loaded.MCP); err != nil {
		return d, cfg, err
	}
	f.mu.Lock()
	f.Domains[f.mapKey(d.ID)] = LoadedDomain{
		ID: loaded.ID, Version: loaded.Version, Hash: loaded.Hash, Skill: loaded.Skill, Rules: loaded.OfflineRules,
		MCP: loaded.MCP, Dir: loaded.Dir, MaxToolSteps: loaded.MaxToolSteps, MaxTurns: loaded.MaxTurns,
		MCPReadOnly: loaded.MCPReadOnly, MutatingTools: loaded.MutatingTools, ReadOnlyTools: loaded.ReadOnlyTools,
		ToolTimeoutSeconds: loaded.ToolTimeoutSeconds, OperatorLoaded: !fromHTTP,
		RolePrompts: loaded.RolePrompts,
	}
	f.mu.Unlock()
	if err := f.connectDomainMCP(d); err != nil {
		return d, cfg, err
	}
	if err := f.bindDeclarativeSources(loaded, fromHTTP); err != nil {
		return d, cfg, err
	}
	f.markRuntimeReady(d.ID)
	if !fromHTTP {
		if persisted := actionTargetsFromDomain(loaded.ActionTargets); len(persisted) > 0 {
			d.ActionTargets = persisted
			if err := f.save("domain", d.ID, d); err != nil {
				return d, cfg, err
			}
		}
		if err := f.registerDomainActionTargets(loaded.ActionTargets); err != nil {
			return d, cfg, err
		}
	}
	return d, cfg, nil
}

func (f *Factory) registerDomainActionTargets(targets []domains.ActionTarget) error {
	specs := make([]publictarget.Spec, 0, len(targets))
	for _, item := range targets {
		specs = append(specs, publictarget.Spec{
			Name: item.Name, Kind: item.Kind, URL: item.URL, StateURL: item.StateURL, LookupURL: item.LookupURL,
			Token: item.Token, Headers: item.Headers, TimeoutSeconds: item.TimeoutSeconds, Transport: item.Transport,
			Command: item.Command, Args: item.Args, Tool: item.Tool, StateTool: item.StateTool, LookupTool: item.LookupTool,
			UndoURL: item.UndoURL, ReadbackURL: item.ReadbackURL, UndoTool: item.UndoTool, Path: item.Path,
		})
	}
	return publictarget.RegisterWith(specs, f.TargetOptions(), f.RegisterTarget)
}

func provenanceFrom(loaded *domains.Domain) *model.DomainProvenance {
	if loaded == nil || loaded.Provenance == nil {
		return nil
	}
	out := &model.DomainProvenance{}
	for _, layer := range loaded.Provenance.Chain {
		out.Chain = append(out.Chain, model.DomainProvenanceLayer{
			Ref: layer.Ref, Dir: layer.Dir, ID: layer.ID, Version: layer.Version, Hash: layer.Hash,
			Commit: layer.Commit, Digest: layer.Digest, Depth: layer.Depth, Remote: layer.Remote,
		})
	}
	for _, section := range loaded.Provenance.SkillSections {
		out.SkillSections = append(out.SkillSections, model.DomainSkillSection{
			Source: section.Source, Ref: section.Ref, Mode: section.Mode, Role: section.Role, Hash: section.Hash,
		})
	}
	for _, section := range loaded.Provenance.RolePrompts {
		out.RolePrompts = append(out.RolePrompts, model.DomainSkillSection{
			Source: section.Source, Ref: section.Ref, Mode: section.Mode, Role: section.Role, Hash: section.Hash,
		})
	}
	return out
}
