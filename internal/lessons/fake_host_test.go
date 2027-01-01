package lessons

import (
	"context"
	"fmt"
	"sync"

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

type fakeHost struct {
	store     *store.Store
	clock     clock.Clock
	ruleMu    sync.Mutex
	designMu  sync.Mutex
	mu        sync.RWMutex
	people    map[string]model.Person
	domains   map[string]model.Domain
	families  map[string]string
	finalIDs  map[string]bool
	assessUse map[string]int
	provider  providers.Provider
}

func newFakeHost(st *store.Store) *fakeHost {
	return &fakeHost{
		store: st, clock: clock.NewFrozen(),
		people: map[string]model.Person{}, domains: map[string]model.Domain{},
		families: map[string]string{}, finalIDs: map[string]bool{}, assessUse: map[string]int{},
		provider: providers.NewOffline(),
	}
}

type testGuard struct{ limit float64 }

func (g testGuard) Reserve(float64) bool    { return true }
func (g testGuard) Commit(float64, float64) {}
func (g testGuard) Release(float64)         {}
func (g testGuard) Stopped() (bool, string) { return false, "" }
func (g testGuard) Spent() float64          { return 0 }
func (g testGuard) Remaining() float64      { return g.limit }

func (h *fakeHost) ReplicationScorer() func(ReplicationRequest) model.ReplicationRun { return nil }
func (h *fakeHost) ActiveRules(d model.Domain) []model.Lesson                        { return nil }
func (h *fakeHost) ApplicableLessons(ctx context.Context, cfg model.Configuration, caseID string, facts []model.Evidence) []model.Lesson {
	return nil
}
func (h *fakeHost) ApplyFamilyCorrection(result map[string]any, runID string, extra int) {}
func (h *fakeHost) ApplyHoldout(lesson model.Lesson, kept []string, opts AssessOptions) ([]string, map[string]any, error) {
	return nil, nil, nil
}
func (h *fakeHost) ArbitrateDestructive(ctx context.Context, c model.Case, d model.Domain, proposal governance.DestructiveProposal) error {
	return nil
}
func (h *fakeHost) AskOwner(rule model.Lesson) {}
func (h *fakeHost) AttachMatchedControls(d model.Domain, lesson model.Lesson, result map[string]any) {
}
func (h *fakeHost) CallContext(caseID string) context.Context       { return context.Background() }
func (h *fakeHost) CanSetRules(actorID string, d model.Domain) bool { return false }
func (h *fakeHost) CaseEvidenceMissing(ctx context.Context, c model.Case) (bool, string) {
	return false, ""
}
func (h *fakeHost) CaseImages(c model.Case) []model.ImageEvidence { return nil }
func (h *fakeHost) Check(proposalID string, skip map[string]bool) ([]model.CheckResult, error) {
	return nil, nil
}
func (h *fakeHost) Complete(d model.Domain, req providers.Request, facts []model.Evidence, lessons []string) (providers.Response, error) {
	return providers.Response{}, nil
}
func (h *fakeHost) DecidePinned(proposalID, actorID, verdict, comment, standingID string, fieldDecisions []model.FieldDecision, pin bool, pinReason string) (model.Decision, error) {
	return model.Decision{}, nil
}
func (h *fakeHost) DomainRules(domainID string) ([]model.Lesson, error) { return nil, nil }
func (h *fakeHost) EnsureHoldoutSplit(domainID string) (learning.HoldoutSplit, error) {
	return learning.HoldoutSplit{}, nil
}
func (h *fakeHost) EvaluateCaseDone(caseID string) (model.DoneEvaluation, error) {
	return model.DoneEvaluation{}, nil
}
func (h *fakeHost) GetFinding(id string) (model.FindingSubmission, error) {
	return model.FindingSubmission{}, nil
}
func (h *fakeHost) GetPermission(id string) (model.StandingPermission, error) {
	return model.StandingPermission{}, nil
}
func (h *fakeHost) Gov() *governance.Service { return nil }
func (h *fakeHost) HarmPolicy(d model.Domain, kind model.LessonKind) learning.HarmPolicy {
	return learning.HarmPolicy{}
}
func (h *fakeHost) HoldForConflict(lesson, other model.Lesson) (model.Lesson, error) {
	return model.Lesson{}, nil
}
func (h *fakeHost) ImproveSwarm(ctx context.Context, domainID, actorID string) (model.SwarmBuild, error) {
	return model.SwarmBuild{}, nil
}
func (h *fakeHost) KeepRead(lesson model.Lesson, known []model.Lesson, report *model.RuleReport) error {
	return nil
}
func (h *fakeHost) LessonApplies(lesson model.Lesson, caseID string, facts []model.Evidence) bool {
	return false
}
func (h *fakeHost) ListPatternReviews(domainID, status, since string, minConfidence float64) ([]PatternReviewView, error) {
	return nil, nil
}
func (h *fakeHost) LiveWorker() bool { return false }
func (h *fakeHost) LookupSourceAsOf(ctx context.Context, src source.Source, req source.Request) source.Lookup {
	return source.Lookup{}
}
func (h *fakeHost) MarkHypothesis(rec model.HypothesisRecord, status string, rawP, adjP float64, refs []string) error {
	return nil
}
func (h *fakeHost) NewConfiguration(d model.Domain, parent *model.Configuration, lessons []string) model.Configuration {
	return model.Configuration{}
}
func (h *fakeHost) NewRule(domainID, statement, source string) model.Lesson { return model.Lesson{} }
func (h *fakeHost) Observe(caseID string, names []string) (model.Snapshot, error) {
	return model.Snapshot{}, nil
}
func (h *fakeHost) PersistGovernance()           {}
func (h *fakeHost) ReadTheWeb(c model.Case) bool { return false }
func (h *fakeHost) RecordAntiPrecedent(d model.Domain, c model.Case, prop model.Proposal, actorID, rationale string, rejected any) {
}
func (h *fakeHost) RecordModelCall(domainID, role string, provider providers.Provider, resp providers.Response) {
}
func (h *fakeHost) Reopen(caseID, reason string) (model.Case, error) { return model.Case{}, nil }
func (h *fakeHost) ReplayPatternScores(d model.Domain, ids []string, statement string) (map[string][]float64, map[string][]float64) {
	return nil, nil
}
func (h *fakeHost) ReplicateDiscoveryHoldout(plan discovery.DiscoveryQueryPlan, cand discovery.Pattern, holdout []map[string]any, d model.Domain, req InvestigationRequest) (bool, discovery.Pattern, error) {
	return false, discovery.Pattern{}, nil
}
func (h *fakeHost) RequireDecideAuthority(actorID, op string) error { return nil }
func (h *fakeHost) RequirePolicyActor(actorID, op string) (model.Person, error) {
	return model.Person{}, nil
}
func (h *fakeHost) RequireRuleAuthority(actorID string, d model.Domain) error     { return nil }
func (h *fakeHost) ReserveBudget(domainID string, amount float64) (string, error) { return "", nil }
func (h *fakeHost) RetrieveDecisionMemory(ctx context.Context, c model.Case, d model.Domain, facts []model.Evidence) ([]model.MemoryCitation, []string) {
	return nil, nil
}
func (h *fakeHost) ReverseDelivery(actionID, actorID, reason string) (model.Action, error) {
	return model.Action{}, nil
}
func (h *fakeHost) ReviewRules(ctx context.Context, d model.Domain, failed map[string]bool, recheck bool, report *model.RuleReport) error {
	return nil
}
func (h *fakeHost) RuleConflict(lesson model.Lesson, leaving ...string) (model.Lesson, bool) {
	return model.Lesson{}, false
}
func (h *fakeHost) RuleRef(lesson model.Lesson) model.RuleRef { return model.RuleRef{} }
func (h *fakeHost) RuleView(lesson model.Lesson) model.Rule   { return model.Rule{} }
func (h *fakeHost) RulesInPlay(d model.Domain) []model.Lesson { return nil }
func (h *fakeHost) ScoreRules(ctx context.Context, d model.Domain, rules []model.Lesson, cases []steward.Case) model.SwarmScore {
	return model.SwarmScore{}
}
func (h *fakeHost) SettleModelCall(d model.Domain, role, reservation string, fallback float64, usage providers.Usage, failed bool) error {
	return nil
}
func (h *fakeHost) SettleRules(conflict map[string]any, winnerID, actorID, reason string) error {
	return nil
}
func (h *fakeHost) SettledCases(domainID string, seen []string) ([]steward.Case, []string, error) {
	return nil, nil, nil
}
func (h *fakeHost) SnapshotFacts(snapshotID string) ([]model.Evidence, error) { return nil, nil }
func (h *fakeHost) SnapshotFactsCtx(ctx context.Context, snapshotID string) ([]model.Evidence, error) {
	return nil, nil
}
func (h *fakeHost) SourceFor(domainID string) source.Source { return nil }
func (h *fakeHost) SwitchOnRule(lesson model.Lesson, actorID string) (model.Lesson, error) {
	return model.Lesson{}, nil
}
func (h *fakeHost) TargetFor(name string) target.Target                       { return nil }
func (h *fakeHost) WithRolePrompt(domainID, role, instructions string) string { return "" }

func (h *fakeHost) Store() *store.Store                              { return h.store }
func (h *fakeHost) Clock() clock.Clock                               { return h.clock }
func (h *fakeHost) RuleMu() *sync.Mutex                              { return &h.ruleMu }
func (h *fakeHost) Lock()                                            { h.mu.Lock() }
func (h *fakeHost) Unlock()                                          { h.mu.Unlock() }
func (h *fakeHost) RLock()                                           { h.mu.RLock() }
func (h *fakeHost) RUnlock()                                         { h.mu.RUnlock() }
func (h *fakeHost) DesignMu() *sync.Mutex                            { return &h.designMu }
func (h *fakeHost) Families() map[string]string                      { return h.families }
func (h *fakeHost) FinalIDs() map[string]bool                        { return h.finalIDs }
func (h *fakeHost) AssessUse() map[string]int                        { return h.assessUse }
func (h *fakeHost) NewBudgetGuard(limit float64) BudgetGuard         { return testGuard{limit: limit} }
func (h *fakeHost) WithPictures(ctx context.Context) context.Context { return ctx }
func (h *fakeHost) ProviderFor(string) providers.Provider            { return h.provider }
func (h *fakeHost) Save(kind, id string, obj any) error              { return h.store.Put(kind, id, obj) }
func (h *fakeHost) Event(string, map[string]any)                     {}
func (h *fakeHost) Refuse(op, reason string) error                   { return fmt.Errorf("%s: %s", op, reason) }
func (h *fakeHost) Person(id string) (model.Person, error) {
	if p, ok := h.people[id]; ok {
		return p, nil
	}
	return model.Person{}, fmt.Errorf("unknown actor")
}
func (h *fakeHost) GetDomain(id string) (model.Domain, error) {
	if d, ok := h.domains[id]; ok {
		return d, nil
	}
	raw, err := h.store.Get("domain", id)
	if err != nil || raw == nil {
		return model.Domain{}, fmt.Errorf("unknown domain")
	}
	return decode[model.Domain](raw)
}
func (h *fakeHost) GetLesson(id string) (model.Lesson, error) {
	raw, err := h.store.Get("lesson", id)
	if err != nil || raw == nil {
		return model.Lesson{}, fmt.Errorf("unknown lesson")
	}
	return decode[model.Lesson](raw)
}
func (h *fakeHost) GetCase(id string) (model.Case, error) {
	raw, err := h.store.Get("case", id)
	if err != nil || raw == nil {
		return model.Case{}, fmt.Errorf("unknown case")
	}
	return decode[model.Case](raw)
}
func (h *fakeHost) GetConfig(id string) (model.Configuration, error) {
	raw, err := h.store.Get("configuration", id)
	if err != nil || raw == nil {
		return model.Configuration{}, fmt.Errorf("unknown configuration")
	}
	return decode[model.Configuration](raw)
}
func (h *fakeHost) GetProposal(id string) (model.Proposal, error) {
	raw, err := h.store.Get("proposal", id)
	if err != nil || raw == nil {
		return model.Proposal{}, fmt.Errorf("unknown proposal")
	}
	return decode[model.Proposal](raw)
}
func (h *fakeHost) GetAction(id string) (model.Action, error) {
	raw, err := h.store.Get("action", id)
	if err != nil || raw == nil {
		return model.Action{}, fmt.Errorf("unknown action")
	}
	return decode[model.Action](raw)
}
func (h *fakeHost) ListKind(kind string) ([]map[string]any, error) {
	return h.store.ListWhere(kind, nil, 0, 0)
}
func (h *fakeHost) FindDomain(kind, domainID string) ([]map[string]any, error) {
	rows, err := h.ListKind(kind)
	if err != nil {
		return nil, err
	}
	var out []map[string]any
	for _, raw := range rows {
		if fmt.Sprint(raw["domain_id"]) == domainID || fmt.Sprint(raw["DomainID"]) == domainID {
			out = append(out, raw)
		}
	}
	return out, nil
}
func (h *fakeHost) FindField(kind, field, value string) ([]map[string]any, error) {
	return h.store.Find(kind, field, value)
}
func (h *fakeHost) ListDomains() ([]model.Domain, error) {
	rows, err := h.ListKind("domain")
	if err != nil {
		return nil, err
	}
	out := make([]model.Domain, 0, len(rows))
	for _, raw := range rows {
		d, err := decode[model.Domain](raw)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, nil
}
