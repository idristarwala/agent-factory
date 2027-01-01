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
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/mcp"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/redact"
	"github.com/idristarwala/agent-factory/internal/secrets"
	"github.com/idristarwala/agent-factory/internal/source"
	"github.com/idristarwala/agent-factory/internal/store"
	"github.com/idristarwala/agent-factory/internal/streams"
	"github.com/idristarwala/agent-factory/internal/supply"
	"github.com/idristarwala/agent-factory/internal/target"
	publictarget "github.com/idristarwala/agent-factory/pkg/target"
)

type Factory struct {
	// ruleMu orders changes to which rules are on. learnMu keeps one round of
	// learning at a time.
	ruleMu, learnMu *sync.Mutex
	// designMu is held only while a saved swarm design is read and written back.
	designMu  *sync.Mutex
	learnedAt time.Time
	// build is the budget a steward build's throwaway factory pays from.
	build              *buildBudget
	Store              *store.Store
	Provider           providers.Provider
	Roles              providers.RoleSet
	Clock              clock.Clock
	RNG                *mathrand.Rand
	Sources            map[string]source.Source
	CustomSources      map[string]source.Source
	Declaratives       map[string]*source.Declarative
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
	driftMu            *sync.Mutex
	driftCache         []model.DriftSample
	driftCacheOK       bool
	driftCacheTenant   string
	runtimeReady       map[string]bool
	investMu           *sync.Mutex
	investCancel       map[string]context.CancelFunc
	swarmMu            *sync.Mutex
	ReplicationScorer  func(ReplicationRequest) model.ReplicationRun
	replicationMu      *sync.Mutex
	replicationHoldout map[string]replicationEvidence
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
}

type replicationEvidence struct {
	Slice     map[string]any
	Mechanism string
	Holdout   []map[string]any
	Vocab     model.PatternVocab
	SliceKeys []string
	Query     string
	QueryKind string
	Measure   string
	SQLSchema discovery.SQLSchema
	// Effect and LevelShift let a finding without a query repeat its own test.
	Effect     float64
	LevelShift bool
	EventOver  bool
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
	clients    []*mcp.Client
	tools      []registeredTool
	advertised map[*mcp.Client]map[string]bool
}

type registeredTool struct {
	Server       string
	Name         string
	OriginalName string
	Description  string
	InputSchema  map[string]any
	ReadOnly     bool
	Client       *mcp.Client
}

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
		ruleMu:       &sync.Mutex{}, learnMu: &sync.Mutex{}, designMu: &sync.Mutex{},
		mcpMu: &sync.Mutex{}, mu: &sync.RWMutex{}, boardMu: &sync.Mutex{}, tokenMu: &sync.Mutex{},
		oauthMu: &sync.Mutex{}, driftMu: &sync.Mutex{}, investMu: &sync.Mutex{}, swarmMu: &sync.Mutex{},
		replicationMu: &sync.Mutex{}, replicationHoldout: map[string]replicationEvidence{},
		criticMu: &sync.Mutex{}, redactMu: &sync.Mutex{}, tokenRedactors: map[string]*redact.StreamRedactor{},
		escalateMu: &sync.Mutex{}, caseEscalation: map[string]*EscalatingModel{},
		brokerLeases: map[string]string{},
	}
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
	clone := *f
	if f.Store != nil {
		clone.Store = f.Store.For(ctx)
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
	if f.replicationMu != nil {
		f.replicationMu.Lock()
		if f.replicationHoldout == nil {
			f.replicationHoldout = map[string]replicationEvidence{}
		}
		f.replicationMu.Unlock()
	}
	if f.investMu != nil {
		f.investMu.Lock()
		if f.investCancel == nil {
			f.investCancel = map[string]context.CancelFunc{}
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
		f.driftMu.Lock()
		f.driftCacheOK = false
		f.driftCache = nil
		f.driftMu.Unlock()
	}
	if kind == "domain" {
		if d, ok := obj.(model.Domain); ok {
			if err := f.persistDomainSecrets(&d); err != nil {
				return err
			}
			obj = d
		}
	}
	return f.Store.Put(kind, id, obj)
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
	f.People[p.ID] = p
	f.mu.Unlock()
	return f.save("person", p.ID, p)
}

func (f *Factory) RegisterSource(domainID string, src source.Source) {
	f.mu.Lock()
	if f.CustomSources == nil {
		f.CustomSources = map[string]source.Source{}
	}
	f.CustomSources[domainID] = src
	f.Sources[domainID] = source.Bind(src, f.Declaratives[domainID])
	f.mu.Unlock()
}
func (f *Factory) RegisterTarget(name string, t target.Target) {
	f.mu.Lock()
	f.Targets[name] = t
	f.mu.Unlock()
}

func (f *Factory) UnregisterTarget(name string) {
	f.mu.Lock()
	item := f.Targets[name]
	delete(f.Targets, name)
	f.mu.Unlock()
	closeTarget(item)
}

func (f *Factory) ListTargetNames() []string {
	f.mu.RLock()
	defer f.mu.RUnlock()
	names := make([]string, 0, len(f.Targets))
	for name := range f.Targets {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func (f *Factory) sourceFor(domainID string) source.Source {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.Sources[domainID]
}

func (f *Factory) targetFor(name string) target.Target {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.Targets[name]
}

func (f *Factory) loadedDomain(id string) LoadedDomain {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.Domains[id]
}

func (f *Factory) person(id string) (model.Person, error) {
	f.mu.RLock()
	if p, ok := f.People[id]; ok {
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
		f.People[id] = p
		f.mu.Unlock()
	}
	return p, err
}

func hasAuthority(person model.Person, domain model.Domain, action string) bool {
	for authority, actions := range domain.Authorities {
		ok := false
		for _, a := range actions {
			if a == action || a == "*" {
				ok = true
			}
		}
		if !ok {
			continue
		}
		for _, role := range person.Authorities {
			if role == authority {
				return true
			}
		}
	}
	return false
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
	if len(in.AllowedAnswers) == 0 && len(in.AnswerFields) == 0 {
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
		PackID: in.PackID, PackVersion: in.PackVersion, MaxAttempts: in.MaxAttempts,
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
		DecisionMemory: in.DecisionMemory, Memory: normalizeMemoryConfig(in.Memory, in.DecisionMemory), Triggers: append([]model.TriggerSpec{}, in.Triggers...),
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
	if in.TriageCascade != nil {
		normalized, cascadeErr := normalizeTriageCascade(in.TriageCascade)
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
	if prevDomain != nil && len(d.PinnedAddons) == 0 {
		d.PinnedAddons = append([]string{}, prevDomain.PinnedAddons...)
	}
	cfg := f.newConfiguration(d, parent, preserved)
	d.CurrentConfigurationID = cfg.ID
	if err := f.save("domain", d.ID, d); err != nil {
		return d, cfg, err
	}
	if err := f.save("configuration", cfg.ID, cfg); err != nil {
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
	return model.Configuration{
		ID: ids.New("cfg"), DomainID: d.ID, Version: version, Goal: d.Goal, Instructions: instructions,
		Models: map[string]any{
			"provider": f.Provider.Name(),
			"worker":   providers.ModelOf(f.ProviderFor(providers.RoleWorker)),
			"steward":  providers.ModelOf(f.ProviderFor(providers.RoleSteward)),
			"judge":    providers.ModelOf(f.ProviderFor(providers.RoleJudge)),
		}, Tools: append([]string{}, d.AllowedActions...),
		Checks: checks, Team: configurationTeam(d), ActiveLessonIDs: append([]string{}, lessons...),
		PackID: d.PackID, PackVersion: d.PackVersion, CreatedAt: f.Clock.NowISO(), ParentID: parentID,
	}
}

type AdmitOptions struct {
	DomainID     string
	ItemID       string
	Related      []string
	Kind         string
	Evidence     []InlineEvidence
	Observations []InlineEvidence
	AutoAdvance  *bool
	Input        map[string]any
	Metadata     map[string]any
	Images       []model.ImageEvidence
	DoneCriteria *model.DoneCriteria
	Intake       *bool
	Question     string
	Unattended   bool
}

func (f *Factory) Admit(domainID, itemID string, related []string, kind string) (model.Case, error) {
	return f.AdmitCase(AdmitOptions{DomainID: domainID, ItemID: itemID, Related: related, Kind: kind})
}

func (f *Factory) AdmitCase(in AdmitOptions) (model.Case, error) {
	d, err := f.getDomain(in.DomainID)
	if err != nil {
		return model.Case{}, err
	}
	kind := in.Kind
	if kind == "" {
		kind = d.CaseDefinition
	}
	members := unique(append([]string{in.ItemID}, in.Related...))
	now := f.Clock.NowISO()
	c := model.Case{
		ID: ids.New("case"), DomainID: in.DomainID, Kind: kind, Members: members,
		Condition: model.CaseInProgress, ConfigurationID: d.CurrentConfigurationID,
		CreatedAt: now, UpdatedAt: now, Input: in.Input, Metadata: in.Metadata,
		RootCaseID: "", HopDepth: 0,
	}
	c.RootCaseID = c.ID
	if err := f.attachAdmitCriteria(&c, d, in.DoneCriteria); err != nil {
		return model.Case{}, err
	}
	if err := f.startCaseIntake(&c, d, in.Intake, first(in.Question, first(stringFromMap(in.Input, "question"), stringFromMap(in.Input, "goal"))), in.Unattended); err != nil {
		return model.Case{}, err
	}
	if c.IntakeStatus == model.IntakeStatusPending {
		auto := false
		in.AutoAdvance = &auto
	}
	records := in.Evidence
	if len(records) == 0 {
		records = in.Observations
	}
	if len(records) > 0 {
		c.SubmittedEvidence = submittedFromInline(records)
	}
	autoAdvance := true
	if in.AutoAdvance != nil {
		autoAdvance = *in.AutoAdvance
	}
	err = f.Store.Tx(func(tx *sql.Tx) error {
		if err := f.Store.InsertOpenMembers(tx, in.DomainID, kind, c.ID, members); err != nil {
			return err
		}
		if err := f.Store.PutTx(tx, "case", c.ID, c); err != nil {
			return err
		}
		if len(records) > 0 {
			snap, facts, err := f.buildInlineSnapshot(c, records, now)
			if err != nil {
				return err
			}
			for _, ev := range facts {
				if err := f.Store.PutTx(tx, "evidence", ev.ID, ev); err != nil {
					return err
				}
			}
			if err := f.Store.PutTx(tx, "snapshot", snap.ID, snap); err != nil {
				return err
			}
			c.SnapshotID = snap.ID
			c.EvidenceVersion = snap.ID
			c.UpdatedAt = now
			if err := f.Store.PutTx(tx, "case", c.ID, c); err != nil {
				return err
			}
		}
		if !autoAdvance {
			return nil
		}
		work := model.WorkItem{ID: ids.New("work"), CaseID: c.ID, Kind: "advance", Status: "ready", NextAttemptAt: now, CreatedAt: now}
		return f.Store.EnqueueWork(tx, work)
	})
	if err != nil {
		return model.Case{}, f.refuse("Admit", err.Error())
	}
	if len(in.Images) > 0 {
		if err := f.attachImages(&c, in.Images); err != nil {
			return model.Case{}, err
		}
	}
	f.event("admit", map[string]any{"case_id": c.ID, "members": members, "inline_evidence": len(records) > 0, "auto_advance": autoAdvance, "images": len(c.Images)})
	if c.SnapshotID != "" {
		f.event("observe", map[string]any{"case_id": c.ID, "snapshot_id": c.SnapshotID})
	}
	return c, nil
}

func (f *Factory) buildInlineSnapshot(c model.Case, records []InlineEvidence, now string) (model.Snapshot, []model.Evidence, error) {
	var facts []model.Evidence
	var evidenceIDs []string
	for _, rec := range records {
		status := rec.Status
		if status == "" {
			status = model.EvidenceUnknown
		}
		lookup := source.Lookup{
			Name: rec.Name, Status: status, Value: rec.Value, Source: rec.Source,
			Sensitivity: rec.Sensitivity, Provenance: rec.Provenance,
		}
		if lookup.Name == "" {
			return model.Snapshot{}, nil, fmt.Errorf("inline evidence needs a name")
		}
		if lookup.Source == "" {
			lookup.Source = "inline"
		}
		if lookup.Provenance == "" {
			lookup.Provenance = lookup.Source
		}
		if lookup.Status != model.EvidencePresent {
			lookup.Value = nil
		}
		ev := model.Evidence{
			ID: ids.New("ev"), CaseID: c.ID, Name: lookup.Name, Value: lookup.Value, Source: lookup.Source,
			ObservedAt: now, Status: lookup.Status, Sensitivity: lookup.Sensitivity, Provenance: lookup.Provenance, CopiedFrom: lookup.CopiedFrom,
			RowCount: lookup.RowCount, Truncated: lookup.Truncated, Complete: lookup.Complete, NextCursor: lookup.NextCursor, Warning: lookup.Warning,
		}
		if ev.Sensitivity == "" {
			ev.Sensitivity = model.SensitivityInternal
		}
		if err := ev.Validate(); err != nil {
			return model.Snapshot{}, nil, err
		}
		facts = append(facts, ev)
		evidenceIDs = append(evidenceIDs, ev.ID)
	}
	snap := model.Snapshot{ID: ids.New("snap"), CaseID: c.ID, EvidenceIDs: evidenceIDs, CreatedAt: now}
	return snap, facts, nil
}

func Float64Ptr(v float64) *float64 { return &v }

func unique(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

func (f *Factory) setCondition(c model.Case, cond model.CaseCondition, reason string) (model.Case, error) {
	c = f.preserveSettledCase(c)
	if !c.Condition.Open() && cond.Open() {
		return c, nil
	}
	if cond == model.CaseCompleted {
		gated, allowed, err := f.gateCaseCompletion(c)
		if err != nil {
			return gated, err
		}
		if !allowed {
			return gated, nil
		}
		c = gated
	}
	c.Condition = cond
	if cond == model.CaseFailed {
		c.FailureReason = reason
	}
	c.UpdatedAt = f.Clock.NowISO()
	err := f.Store.Tx(func(tx *sql.Tx) error {
		if !cond.Open() {
			if err := f.Store.CloseMembers(tx, c.ID); err != nil {
				return err
			}
		}
		return f.Store.PutTx(tx, "case", c.ID, c)
	})
	f.event("case_condition", map[string]any{"case_id": c.ID, "condition": cond, "reason": reason})
	if err == nil && cond == model.CaseWaitingForPerson {
		c = f.beginHumanReview(c)
	}
	return c, err
}

func (f *Factory) Cancel(caseID, reason string) (model.Case, error) {
	c, err := f.getCase(caseID)
	if err != nil {
		return c, err
	}
	return f.setCondition(c, model.CaseCancelled, reason)
}

func (f *Factory) Reopen(caseID, reason string) (model.Case, error) {
	c, err := f.getCase(caseID)
	if err != nil {
		return c, err
	}
	if c.Condition != model.CaseCompleted {
		return c, f.refuse("reopen", "only a completed case can be reopened")
	}
	if c.DecisionID != "" {
		c.HistoryDecisionIDs = append(c.HistoryDecisionIDs, c.DecisionID)
		raw, err := f.Store.Get("decision", c.DecisionID)
		if err != nil {
			return c, err
		}
		if raw != nil {
			dec, err := decode[model.Decision](raw)
			if err != nil {
				return c, err
			}
			dec.Reopened = true
			if err := f.save("decision", dec.ID, dec); err != nil {
				return c, err
			}
		}
	}
	c.Condition = model.CaseInProgress
	if c.SnapshotID != "" {
		c.RetainedSnapshotID = c.SnapshotID
		f.rememberSnapshotEvidence(&c)
	}
	c.SnapshotID, c.ProposalID, c.EvidenceVersion = "", "", ""
	c.UpdatedAt = f.Clock.NowISO()
	now := c.UpdatedAt
	err = f.Store.Tx(func(tx *sql.Tx) error {
		for _, member := range c.Members {
			if _, err := f.Store.ExecTx(tx, `INSERT INTO open_members(domain_id, case_kind, member_id, case_id, tenant_id) VALUES (?, ?, ?, ?, ?)
				ON CONFLICT(tenant_id, domain_id, case_kind, member_id) DO UPDATE SET case_id = excluded.case_id`, c.DomainID, c.Kind, member, c.ID, f.Store.CurrentTenant()); err != nil {
				return err
			}
		}
		if err := f.Store.PutTx(tx, "case", c.ID, c); err != nil {
			return err
		}
		work := model.WorkItem{ID: ids.New("work"), CaseID: c.ID, Kind: "advance", Status: "ready", NextAttemptAt: now, CreatedAt: now}
		return f.Store.EnqueueWork(tx, work)
	})
	if err != nil {
		return c, err
	}
	f.event("reopen", map[string]any{"case_id": c.ID, "reason": reason})
	return c, nil
}

func (f *Factory) ContradictWithEvidence(caseID, reason string) (model.Case, error) {
	c, err := f.getCase(caseID)
	if err != nil {
		return c, err
	}
	if c.DecisionID == "" {
		return c, f.refuse("reopen", "there is no person's decision to reopen")
	}
	return f.Reopen(caseID, reason)
}

type InlineEvidence struct {
	Name        string               `json:"name"`
	Status      model.EvidenceStatus `json:"status"`
	Value       any                  `json:"value"`
	Source      string               `json:"source"`
	Sensitivity model.Sensitivity    `json:"sensitivity"`
	Provenance  string               `json:"provenance"`
}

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
	if loaded.ID == "" || loaded.Goal == "" || loaded.CaseDefinition == "" {
		return model.Domain{}, model.Configuration{}, fmt.Errorf("domain manifest is missing id, goal, or case_definition")
	}
	if loaded.HMax <= 0 || loaded.ExpertTimeLimit <= 0 {
		return model.Domain{}, model.Configuration{}, fmt.Errorf("harm limit h_max and expert time T must be positive")
	}
	if err := model.CheckSpending(loaded.SpendingLimit, loaded.UnlimitedSpending); err != nil {
		return model.Domain{}, model.Configuration{}, err
	}
	if len(loaded.AllowedAnswers) == 0 && len(loaded.AnswerFields) == 0 {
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
	if loaded.ID == "" || loaded.Goal == "" || loaded.CaseDefinition == "" {
		return model.Domain{}, model.Configuration{}, fmt.Errorf("domain manifest is missing id, goal, or case_definition")
	}
	if loaded.HMax <= 0 || loaded.ExpertTimeLimit <= 0 {
		return model.Domain{}, model.Configuration{}, fmt.Errorf("harm limit h_max and expert time T must be positive")
	}
	if err := model.CheckSpending(loaded.SpendingLimit, loaded.UnlimitedSpending); err != nil {
		return model.Domain{}, model.Configuration{}, err
	}
	if len(loaded.AllowedAnswers) == 0 && len(loaded.AnswerFields) == 0 {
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
		PackID: loaded.ID, PackVersion: loaded.Version, DomainID: loaded.ID, Sources: loaded.Sources, Checks: loaded.Checks,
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
	f.Domains[d.ID] = LoadedDomain{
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
	return publictarget.Register(specs, f.RegisterTarget)
}

func (f *Factory) Observe(caseID string, names []string) (model.Snapshot, error) {
	return f.observe(liveContext(), caseID, names, nil)
}

func (f *Factory) ObserveRecords(caseID string, records []InlineEvidence) (model.Snapshot, error) {
	return f.observe(liveContext(), caseID, nil, records)
}

func (f *Factory) observe(ctx context.Context, caseID string, names []string, records []InlineEvidence) (model.Snapshot, error) {
	c, err := f.getCase(caseID)
	if err != nil {
		return model.Snapshot{}, err
	}
	d, err := f.getDomain(c.DomainID)
	if err != nil {
		return model.Snapshot{}, err
	}
	src := f.sourceFor(c.DomainID)
	if src == nil {
		src = source.NewMemory()
	}
	lookupReq := func(name string) source.Lookup {
		return f.lookupSourceAsOf(ctx, src, source.Request{CaseID: c.ID, Members: c.Members, Fact: name, Input: c.Input, Metadata: c.Metadata})
	}
	if len(names) == 0 {
		for _, item := range d.Sources {
			if name, ok := item["name"].(string); ok {
				names = append(names, name)
			}
		}
		if len(names) == 0 {
			names = []string{"status"}
		}
	}
	now := f.Clock.NowISO()
	var evidenceIDs []string
	saveFact := func(lookup source.Lookup) error {
		if lookup.Status != model.EvidencePresent {
			lookup.Value = nil
		}
		ev := model.Evidence{
			ID: ids.New("ev"), CaseID: c.ID, Name: lookup.Name, Value: lookup.Value, Source: lookup.Source,
			ObservedAt: now, Status: lookup.Status, Sensitivity: lookup.Sensitivity, Provenance: lookup.Provenance, CopiedFrom: lookup.CopiedFrom,
			RowCount: lookup.RowCount, Truncated: lookup.Truncated, Complete: lookup.Complete, NextCursor: lookup.NextCursor, Warning: lookup.Warning,
		}
		if ev.Sensitivity == "" {
			ev.Sensitivity = model.SensitivityInternal
		}
		if err := ev.Validate(); err != nil {
			return err
		}
		if err := f.save("evidence", ev.ID, ev); err != nil {
			return err
		}
		evidenceIDs = append(evidenceIDs, ev.ID)
		return nil
	}
	if len(records) > 0 {
		for _, rec := range records {
			status := rec.Status
			if status == "" {
				status = model.EvidenceUnknown
			}
			lookup := source.Lookup{
				Name: rec.Name, Status: status, Value: rec.Value, Source: rec.Source,
				Sensitivity: rec.Sensitivity, Provenance: rec.Provenance,
			}
			if lookup.Name == "" {
				return model.Snapshot{}, f.refuse("Observe", "inline evidence needs a name")
			}
			if lookup.Source == "" {
				lookup.Source = "inline"
			}
			if lookup.Provenance == "" {
				lookup.Provenance = lookup.Source
			}
			if err := saveFact(lookup); err != nil {
				return model.Snapshot{}, err
			}
		}
		f.rememberSubmittedEvidence(&c, records)
	} else {
		if len(c.SubmittedEvidence) == 0 {
			f.rememberSnapshotEvidence(&c)
		}
		for _, name := range names {
			if err := saveFact(f.reuseRetainedLookup(c, lookupReq(name))); err != nil {
				return model.Snapshot{}, err
			}
		}
		for name, kept := range f.retainedFactsByName(c) {
			seen := false
			for _, existing := range names {
				if existing == name {
					seen = true
					break
				}
			}
			if !seen {
				if err := saveFact(kept); err != nil {
					return model.Snapshot{}, err
				}
			}
		}
	}
	snap := model.Snapshot{ID: ids.New("snap"), CaseID: c.ID, EvidenceIDs: evidenceIDs, CreatedAt: now}
	if err := f.save("snapshot", snap.ID, snap); err != nil {
		return snap, err
	}
	c.SnapshotID = snap.ID
	c.EvidenceVersion = snap.ID
	c.UpdatedAt = now
	if err := f.save("case", c.ID, c); err != nil {
		return snap, err
	}
	f.event("observe", map[string]any{"case_id": c.ID, "snapshot_id": snap.ID, "provenance": evidenceProvenance(evidenceIDs, f)})
	return snap, nil
}

func (f *Factory) MutateSnapshot(snapshotID string, evidenceIDs []string) error {
	raw, err := f.Store.Get("snapshot", snapshotID)
	if err != nil || raw == nil {
		return errs.Refuse("unknown snapshot")
	}
	snap, err := decode[model.Snapshot](raw)
	if err != nil {
		return err
	}
	if snap.Frozen || snap.UsedByProposalID != "" {
		return f.refuse("Observe", "a snapshot never changes after use")
	}
	snap.EvidenceIDs = evidenceIDs
	return f.save("snapshot", snap.ID, snap)
}

func (f *Factory) SnapshotFacts(snapshotID string) ([]model.Evidence, error) {
	return f.snapshotFacts(liveContext(), snapshotID)
}

func (f *Factory) snapshotFacts(ctx context.Context, snapshotID string) ([]model.Evidence, error) {
	raw, err := f.Store.Get("snapshot", snapshotID)
	if err != nil || raw == nil {
		return nil, errs.Refuse("unknown snapshot")
	}
	snap, err := decode[model.Snapshot](raw)
	if err != nil {
		return nil, err
	}
	var facts []model.Evidence
	for _, id := range snap.EvidenceIDs {
		er, _ := f.Store.Get("evidence", id)
		if er == nil {
			continue
		}
		ev, err := decode[model.Evidence](er)
		if err != nil {
			return nil, err
		}
		facts = append(facts, ev)
	}
	return f.filterEvidenceAsOf(ctx, facts), nil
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
