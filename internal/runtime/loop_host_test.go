package runtime

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/checks"
	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/llm"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/store"
	"github.com/idristarwala/agent-factory/internal/streams"
)

// loopHost is a small factory stand-in for propose, the tool loop, deferred
// tools, specialists, the case board, and verifiers. It keeps records in SQLite
// and leaves domain loading, intake, and decisions to the engine.
type loopHost struct {
	*fakeHost
	mapMu          sync.Mutex
	store          *store.Store
	clk            clock.Clock
	provider       providers.Provider
	roles          providers.RoleSet
	cfg            model.Configuration
	facts          []model.Evidence
	tools          []RegisteredTool
	people         map[string]model.Person
	investigations map[string]model.InvestigationRun
	crashAfter     int
	edge           func(ctx context.Context, tool, raw string) (string, error)
	judge          checks.InjectionJudge
	frontier       providers.Provider
	escalation     providers.Provider
	verifier       providers.Provider
	arbiter        providers.Provider
	fallback       providers.Provider
	truth          map[string]any
}

func newLoopHost(t *testing.T, provider providers.Provider) *loopHost {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "runtime.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if provider == nil {
		provider = providers.NewOffline()
	}
	fake := newFakeHost()
	fake.bus = streams.NewBus(streams.NewLocal(st))
	return &loopHost{
		fakeHost:       fake,
		store:          st,
		clk:            clock.NewFrozen(),
		provider:       provider,
		roles:          providers.RoleSet{Default: provider, Worker: provider, Steward: provider, Verifier: provider},
		people:         map[string]model.Person{},
		investigations: map[string]model.InvestigationRun{},
		truth:          map[string]any{},
	}
}

func (h *loopHost) seedCase(t *testing.T, d model.Domain, c model.Case) {
	t.Helper()
	if d.ID == "" {
		d.ID = "dom"
	}
	if d.CurrentConfigurationID == "" {
		d.CurrentConfigurationID = "cfg"
	}
	if d.SpendingLimit == 0 && !d.UnlimitedSpending {
		d.SpendingLimit = 50
	}
	if len(d.AllowedAnswers) == 0 {
		d.AllowedAnswers = []string{"complete", "incomplete", "cannot_answer", "approve", "reject"}
	}
	if c.ID == "" {
		c.ID = "case-1"
	}
	c.DomainID = d.ID
	if c.Condition == "" {
		c.Condition = model.CaseInProgress
	}
	if c.SnapshotID == "" {
		c.SnapshotID = "snap-1"
	}
	if h.cfg.ID == "" {
		h.cfg = model.Configuration{ID: d.CurrentConfigurationID, DomainID: d.ID, Instructions: "decide from evidence"}
	}
	if len(h.facts) == 0 {
		h.facts = []model.Evidence{{ID: "ev-1", Name: "sku", Status: model.EvidencePresent, Value: "A1"}}
	}
	h.mapMu.Lock()
	h.domains[d.ID] = d
	h.cases[c.ID] = c
	h.mapMu.Unlock()
	if err := h.store.Put("domain", d.ID, d); err != nil {
		t.Fatal(err)
	}
	if err := h.store.Put("case", c.ID, c); err != nil {
		t.Fatal(err)
	}
	if err := h.store.Put("configuration", h.cfg.ID, h.cfg); err != nil {
		t.Fatal(err)
	}
	if err := h.store.Put("snapshot", c.SnapshotID, model.Snapshot{ID: c.SnapshotID, CaseID: c.ID, EvidenceIDs: []string{"ev-1"}}); err != nil {
		t.Fatal(err)
	}
}

func (h *loopHost) Store() *store.Store { return h.store }
func (h *loopHost) Clock() clock.Clock  { return h.clk }
func (h *loopHost) Now() time.Time      { return h.clk.Now() }
func (h *loopHost) NowISO() string      { return h.clk.NowISO() }

func (h *loopHost) Save(kind, id string, value any) error {
	if err := h.store.Put(kind, id, value); err != nil {
		return err
	}
	return h.fakeHost.Save(kind, id, value)
}

func (h *loopHost) Get(kind, id string) (map[string]any, error) {
	return h.store.Get(kind, id)
}

func (h *loopHost) GetCase(id string) (model.Case, error) {
	raw, err := h.store.Get("case", id)
	if err != nil {
		return model.Case{}, err
	}
	if raw != nil {
		return decode[model.Case](raw)
	}
	return h.fakeHost.GetCase(id)
}

func (h *loopHost) GetDomain(id string) (model.Domain, error) {
	raw, err := h.store.Get("domain", id)
	if err != nil {
		return model.Domain{}, err
	}
	if raw != nil {
		return decode[model.Domain](raw)
	}
	return h.fakeHost.GetDomain(id)
}

func (h *loopHost) GetConfig(id string) (model.Configuration, error) {
	if id == h.cfg.ID {
		return h.cfg, nil
	}
	raw, err := h.store.Get("configuration", id)
	if err != nil || raw == nil {
		return model.Configuration{}, h.Refuse("config", "missing config")
	}
	return decode[model.Configuration](raw)
}

func (h *loopHost) GetProposal(id string) (model.Proposal, error) {
	raw, err := h.store.Get("proposal", id)
	if err != nil || raw == nil {
		return model.Proposal{}, err
	}
	return decode[model.Proposal](raw)
}

func (h *loopHost) SaveCase(c model.Case) error {
	h.mapMu.Lock()
	h.cases[c.ID] = c
	h.mapMu.Unlock()
	return h.store.Put("case", c.ID, c)
}

func (h *loopHost) SetCondition(c model.Case, cond model.CaseCondition, reason string) (model.Case, error) {
	fresh, err := h.GetCase(c.ID)
	if err != nil {
		fresh = c
	}
	fresh.Condition = cond
	if err := h.SaveCase(fresh); err != nil {
		return model.Case{}, err
	}
	_ = reason
	return fresh, nil
}

func (h *loopHost) ObserveCase(ctx context.Context, caseID string, names []string, records []map[string]any) error {
	c, err := h.GetCase(caseID)
	if err != nil {
		return err
	}
	if c.SnapshotID == "" {
		c.SnapshotID = "snap-1"
		_ = h.store.Put("snapshot", c.SnapshotID, model.Snapshot{ID: c.SnapshotID, CaseID: c.ID, EvidenceIDs: []string{"ev-1"}})
	}
	return h.SaveCase(c)
}

func (h *loopHost) SnapshotFacts(ctx context.Context, snapshotID string) ([]model.Evidence, error) {
	return h.facts, nil
}

func (h *loopHost) ReserveBudget(domainID string, amount float64) (string, error) {
	d, err := h.GetDomain(domainID)
	if err != nil {
		return "", err
	}
	return h.store.ReserveBudget(domainID, amount, d.LimitUSD())
}

func (h *loopHost) BudgetSnapshot(domainID string) (map[string]float64, error) {
	d, err := h.GetDomain(domainID)
	if err != nil {
		return nil, err
	}
	return h.store.BudgetSnapshot(domainID, d.LimitUSD())
}

func (h *loopHost) SettleModelCall(d model.Domain, role, reservation string, fallback float64, usage providers.Usage, failed bool) error {
	if reservation == "" {
		return nil
	}
	cost := 0.0
	return h.store.SettleBudget(reservation, &cost)
}

func (h *loopHost) ChargeProvider(p providers.Provider) providers.Provider { return p }
func (h *loopHost) ChargeTeam(p providers.Provider) providers.Provider     { return p }
func (h *loopHost) FallbackProvider() providers.Provider                   { return h.fallback }
func (h *loopHost) Provider() providers.Provider                           { return h.provider }
func (h *loopHost) Roles() providers.RoleSet                               { return h.roles }
func (h *loopHost) WorkerProvider() providers.Provider                     { return h.ProviderFor("worker") }
func (h *loopHost) ProviderFor(role string) providers.Provider {
	if p := h.roles.For(role); p != nil {
		return p
	}
	if h.provider != nil {
		return h.provider
	}
	return providers.NewOffline()
}
func (h *loopHost) EscalationProvider() providers.Provider { return h.escalation }
func (h *loopHost) VerifierProvider() providers.Provider   { return h.verifier }
func (h *loopHost) ArbiterProvider() providers.Provider    { return h.arbiter }
func (h *loopHost) FrontierAdvisor() providers.Provider    { return h.frontier }

func (h *loopHost) Complete(d model.Domain, req providers.Request, facts []model.Evidence, lessons []string) (providers.Response, error) {
	return h.ProviderFor("worker").Complete(context.Background(), req)
}
func (h *loopHost) CompleteCase(caseID string, d model.Domain, req providers.Request, facts []model.Evidence, lessons []string) (providers.Response, error) {
	return h.Complete(d, req, facts, lessons)
}
func (h *loopHost) CompleteTurnCase(caseID string, d model.Domain, req providers.Request) (providers.Response, error) {
	return h.ProviderFor("worker").Complete(CallContext(caseID), req)
}

func (h *loopHost) ApplyLessons(ctx context.Context, caseID string, cfg model.Configuration, facts []model.Evidence, answer any) (any, []string) {
	return answer, nil
}
func (h *loopHost) ApplyOutcomeCalibration(d model.Domain, answer any) any { return answer }
func (h *loopHost) ApplyPinHold(prop model.Proposal, c model.Case, d model.Domain) (model.Proposal, error) {
	return prop, nil
}
func (h *loopHost) PreserveSettledCase(c model.Case) model.Case { return c }
func (h *loopHost) SkillAuthority(domainID string) string       { return llm.AuthorityOperator }
func (h *loopHost) CaseImages(c model.Case) []model.ImageEvidence {
	return nil
}
func (h *loopHost) MissingCited(caseID string, cited []string, known map[string]bool) []string {
	return MissingCitations(cited, known)
}
func (h *loopHost) WithFieldSources(caseID string, cited []string, fields any) []string {
	return cited
}
func (h *loopHost) CollectCited(fields []model.FieldProposal, fallback []string) []string {
	if len(fields) == 0 {
		return fallback
	}
	var out []string
	for _, field := range fields {
		out = append(out, field.CitedEvidence...)
	}
	if len(out) == 0 {
		return fallback
	}
	return out
}
func (h *loopHost) ParseFieldProposals(d model.Domain, parsed map[string]any, defaultCited []string) ([]model.FieldProposal, map[string]any, error) {
	values := map[string]any{}
	if answer, ok := parsed["answer"].(map[string]any); ok {
		values = answer
	}
	var fields []model.FieldProposal
	for _, spec := range d.AnswerFields {
		fields = append(fields, model.FieldProposal{Name: spec.Name, Value: values[spec.Name], CitedEvidence: defaultCited})
	}
	return fields, values, nil
}
func (h *loopHost) ApplyOfflineRules(rules []map[string]any, facts []model.Evidence, lessons []string, allowed []string) (string, []any) {
	for _, rule := range rules {
		if answer, ok := rule["answer"].(string); ok && answer != "" {
			return answer, []any{"offline"}
		}
	}
	if len(allowed) > 0 {
		return allowed[0], []any{"offline"}
	}
	return "complete", []any{"offline"}
}
func (h *loopHost) ScoreAgainstTruth(d model.Domain, answer, truth any) float64 {
	if fmt.Sprint(answer) == fmt.Sprint(truth) {
		return 1
	}
	return 0
}
func (h *loopHost) GroundTruth(c model.Case, opts AssessOptions) (any, bool) {
	if v, ok := h.truth[c.ID]; ok {
		return v, true
	}
	return nil, false
}

func (h *loopHost) RuntimeDomain(d model.Domain) (model.Domain, error) { return d, nil }
func (h *loopHost) DomainTools(d model.Domain) ([]RegisteredTool, error) {
	return append([]RegisteredTool{}, h.tools...), nil
}
func (h *loopHost) AdvertiseTools(tools []RegisteredTool) []providers.ToolDef {
	return ToolDefs(tools)
}
func (h *loopHost) MemoryBuiltinTools(d model.Domain) []RegisteredTool {
	if !d.Memory.Enabled {
		return nil
	}
	tool := BuiltinTool("memory_search", "Search case memory.", map[string]any{
		"type": "object", "properties": map[string]any{"query": map[string]any{"type": "string"}},
	})
	tool.ReadOnly = true
	return []RegisteredTool{tool}
}
func (h *loopHost) HandleMemoryTool(c model.Case, d model.Domain, name string, args map[string]any) (any, bool, error) {
	if name != "memory_search" {
		return nil, false, nil
	}
	return map[string]any{"hits": []any{"parcel"}, "query": args["query"]}, true, nil
}
func (h *loopHost) CompareRecordsTool() RegisteredTool {
	return BuiltinTool("compare_records", "Compare records.", map[string]any{"type": "object"})
}

func (h *loopHost) Person(id string) (model.Person, error) {
	person, ok := h.people[id]
	if !ok {
		return model.Person{}, fmt.Errorf("unknown person %s", id)
	}
	return person, nil
}
func (h *loopHost) RequireDecideAuthority(actorID, op string) error {
	person, err := h.Person(actorID)
	if err != nil {
		return err
	}
	if contains(person.Authorities, "decide") || contains(person.Authorities, "owner") {
		return nil
	}
	return h.Refuse(op, "decide authority required")
}
func (h *loopHost) RequirePolicyActor(actorID, op string) (model.Person, error) {
	person, err := h.Person(actorID)
	if err != nil {
		return model.Person{}, err
	}
	if contains(person.Authorities, "policy") || contains(person.Authorities, "owner") {
		return person, nil
	}
	return model.Person{}, h.Refuse(op, "policy authority required")
}

func (h *loopHost) ListKind(kind string) ([]map[string]any, error) {
	return h.store.List(kind, 0, 0)
}
func (h *loopHost) GetInvestigation(id string) (model.InvestigationRun, error) {
	run, ok := h.investigations[id]
	if !ok {
		return model.InvestigationRun{}, fmt.Errorf("unknown investigation %s", id)
	}
	return run, nil
}

func (h *loopHost) CrashAfterSteps() int { return h.crashAfter }
func (h *loopHost) EdgeCompressor() func(ctx context.Context, tool, raw string) (string, error) {
	return h.edge
}
func (h *loopHost) InjectionJudge() checks.InjectionJudge { return h.judge }

func (h *loopHost) RepairChatToolPairing(messages []model.ChatMessage) []model.ChatMessage {
	return RepairChatToolPairing(messages)
}

type scriptedProvider struct {
	name string
	fn   func(req providers.Request) (providers.Response, error)
}

func (p *scriptedProvider) Name() string { return p.name }
func (p *scriptedProvider) Complete(_ context.Context, req providers.Request) (providers.Response, error) {
	if p.fn == nil {
		parsed := map[string]any{"answer": "complete", "reasons": []any{"scripted"}, "doubt": 0.1, "cited_evidence": []any{"ev-1"}}
		return providers.Response{Text: "complete", Parsed: parsed, Usage: providers.Usage{TotalTokens: 4}}, nil
	}
	return p.fn(req)
}

func toolCall(id, name, args string) providers.ToolCall {
	return providers.ToolCall{ID: id, Type: "function", Function: providers.ToolCallFunction{Name: name, Arguments: args}}
}
