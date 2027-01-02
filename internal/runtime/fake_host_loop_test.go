package runtime

import (
	"context"

	"github.com/idristarwala/agent-factory/internal/checks"
	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/llm"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/store"
	"github.com/idristarwala/agent-factory/internal/streams"
)

func (h *fakeHost) Store() *store.Store {
	return nil
}

func (h *fakeHost) Clock() clock.Clock {
	return nil
}

func (h *fakeHost) GetConfig(id string) (model.Configuration, error) {
	return model.Configuration{}, nil
}

func (h *fakeHost) GetProposal(id string) (model.Proposal, error) {
	return model.Proposal{}, nil
}

func (h *fakeHost) SaveCase(c model.Case) error {
	return nil
}

func (h *fakeHost) ObserveCase(ctx context.Context, caseID string, names []string, records []map[string]any) error {
	return nil
}

func (h *fakeHost) ChargeTeam(p providers.Provider) providers.Provider {
	return nil
}

func (h *fakeHost) Provider() providers.Provider {
	return nil
}

func (h *fakeHost) Roles() providers.RoleSet {
	return providers.RoleSet{}
}

func (h *fakeHost) ProviderFor(role string) providers.Provider {
	return nil
}

func (h *fakeHost) EscalationProvider() providers.Provider {
	return nil
}

func (h *fakeHost) VerifierProvider() providers.Provider {
	return nil
}

func (h *fakeHost) ArbiterProvider() providers.Provider {
	return nil
}

func (h *fakeHost) FrontierAdvisor() providers.Provider {
	return nil
}

func (h *fakeHost) ApplicableLessons(ctx context.Context, cfg model.Configuration, caseID string, facts []model.Evidence) []model.Lesson {
	return nil
}

func (h *fakeHost) ActiveLessonStatements(ctx context.Context, cfg model.Configuration, caseID string, facts []model.Evidence) []string {
	return nil
}

func (h *fakeHost) ApplyLessons(ctx context.Context, caseID string, cfg model.Configuration, facts []model.Evidence, answer any) (any, []string) {
	return nil, nil
}

func (h *fakeHost) WithRolePrompt(domainID, role, instructions string) string {
	return ""
}

func (h *fakeHost) RolePrompt(domainID, role string) string {
	return ""
}

func (h *fakeHost) UsageCostFor(d model.Domain, usage providers.Usage, fallback float64, provider providers.Provider) float64 {
	return 0
}

func (h *fakeHost) RecordModelCall(domainID, role string, provider providers.Provider, resp providers.Response) {
}

func (h *fakeHost) SettleModelCall(d model.Domain, role, reservation string, fallback float64, usage providers.Usage, failed bool) error {
	return nil
}

func (h *fakeHost) FailModelCall(c model.Case, d model.Domain, reason string) error {
	return nil
}

func (h *fakeHost) FailModelCallErr(c model.Case, d model.Domain, reason string, cause error) error {
	return nil
}

func (h *fakeHost) Complete(d model.Domain, req providers.Request, facts []model.Evidence, lessons []string) (providers.Response, error) {
	return providers.Response{}, nil
}

func (h *fakeHost) CompleteCase(caseID string, d model.Domain, req providers.Request, facts []model.Evidence, lessons []string) (providers.Response, error) {
	return providers.Response{}, nil
}

func (h *fakeHost) ReserveBudget(domainID string, amount float64) (string, error) {
	return "", nil
}

func (h *fakeHost) BudgetSnapshot(domainID string) (map[string]float64, error) {
	return nil, nil
}

func (h *fakeHost) SnapshotFacts(ctx context.Context, snapshotID string) ([]model.Evidence, error) {
	return nil, nil
}

func (h *fakeHost) LoadedDomain(id string) LoadedDomain {
	return LoadedDomain{}
}

func (h *fakeHost) CaseImages(c model.Case) []model.ImageEvidence {
	return nil
}

func (h *fakeHost) MissingCited(caseID string, cited []string, known map[string]bool) []string {
	return nil
}

func (h *fakeHost) WithFieldSources(caseID string, cited []string, fields any) []string {
	return nil
}

func (h *fakeHost) WithWebSources(caseID string, cited []string, snapshot map[string]any) map[string]any {
	return nil
}

func (h *fakeHost) CitedWeb(caseID string, cited []string) ([]model.WebSource, []string) {
	return nil, nil
}

func (h *fakeHost) RetrieveDecisionMemory(ctx context.Context, c model.Case, d model.Domain, facts []model.Evidence) ([]model.MemoryCitation, []string) {
	return nil, nil
}

func (h *fakeHost) AssembleWindow(c model.Case, d model.Domain, cfg model.Configuration, lessons []string, snapshot map[string]any, userText string) llm.Window {
	return llm.Window{}
}

func (h *fakeHost) PersistProvenance(c *model.Case, window llm.Window, kind string) {
}

func (h *fakeHost) SkillAuthority(domainID string) string {
	return ""
}

func (h *fakeHost) ApplyOutcomeCalibration(d model.Domain, answer any) any {
	return nil
}

func (h *fakeHost) ApplyPinHold(prop model.Proposal, c model.Case, d model.Domain) (model.Proposal, error) {
	return model.Proposal{}, nil
}

func (h *fakeHost) AttachProposalToOpenSet(c model.Case, prop model.Proposal) error {
	return nil
}

func (h *fakeHost) PreserveSettledCase(c model.Case) model.Case {
	return model.Case{}
}

func (h *fakeHost) RecordLivePrediction(d model.Domain, c model.Case, prop model.Proposal, raw any) {
}

func (h *fakeHost) RuleRefs(lessonIDs []string) []model.RuleRef {
	return nil
}

func (h *fakeHost) ObserveProposal(caseID string) {
}

func (h *fakeHost) ParseFieldProposals(d model.Domain, parsed map[string]any, defaultCited []string) ([]model.FieldProposal, map[string]any, error) {
	return nil, nil, nil
}

func (h *fakeHost) ApplyOfflineFieldRules(d model.Domain, facts []model.Evidence, lessons []string, input map[string]any) (map[string]any, []model.FieldProposal, []any) {
	return nil, nil, nil
}

func (h *fakeHost) SyncParsedFieldsWithAnswer(d model.Domain, parsed map[string]any, answer any, annotation string) {
}

func (h *fakeHost) CollectCited(fields []model.FieldProposal, fallback []string) []string {
	return nil
}

func (h *fakeHost) FieldAnswerDocs(fields []model.FieldProposal) []map[string]any {
	return nil
}

func (h *fakeHost) ScoreAgainstTruth(d model.Domain, answer, truth any) float64 {
	return 0
}

func (h *fakeHost) ApplyOfflineRules(rules []map[string]any, facts []model.Evidence, lessons []string, allowed []string) (string, []any) {
	return "", nil
}

func (h *fakeHost) RuntimeDomain(d model.Domain) (model.Domain, error) {
	return model.Domain{}, nil
}

func (h *fakeHost) DomainTools(d model.Domain) ([]RegisteredTool, error) {
	return nil, nil
}

func (h *fakeHost) PinnedHTTPTools(d model.Domain) []RegisteredTool {
	return nil
}

func (h *fakeHost) MemoryBuiltinTools(d model.Domain) []RegisteredTool {
	return nil
}

func (h *fakeHost) WikiBuiltinTools() []RegisteredTool {
	return nil
}

func (h *fakeHost) MCPResourceTools(d model.Domain) []RegisteredTool {
	return nil
}

func (h *fakeHost) CompareRecordsTool() RegisteredTool {
	return RegisteredTool{}
}

func (h *fakeHost) PatternBuiltinTools() []RegisteredTool {
	return nil
}

func (h *fakeHost) DomainForecastTools(d model.Domain) []RegisteredTool {
	return nil
}

func (h *fakeHost) WebSearchTools(d model.Domain) []RegisteredTool {
	return nil
}

func (h *fakeHost) NamedForecastTools(d model.Domain, names []string) []RegisteredTool {
	return nil
}

func (h *fakeHost) InvestigationBuiltinTools(model.Domain) []RegisteredTool    { return nil }
func (h *fakeHost) DiscoverAgents(model.AgentQuery) ([]model.AgentCard, error) { return h.cards, nil }
func (h *fakeHost) NamedInvestigationTools(model.Domain, []string) []RegisteredTool {
	return nil
}
func (h *fakeHost) HandleInvestigationTool(context.Context, model.Case, model.Domain, string, map[string]any) (any, bool, error) {
	return nil, false, nil
}
func (h *fakeHost) StartDatasetInvestigation(context.Context, string, string) (model.InvestigationRun, error) {
	return model.InvestigationRun{}, nil
}

func (h *fakeHost) AdvertiseTools(tools []RegisteredTool) []providers.ToolDef {
	return nil
}

func (h *fakeHost) HandlePatternTool(name string, args map[string]any) (any, bool, error) {
	return nil, false, nil
}

func (h *fakeHost) HandleForecastTool(name string, args map[string]any) (any, bool, error) {
	return nil, false, nil
}

func (h *fakeHost) FillSeries(ctx context.Context, c model.Case, args map[string]any) (map[string]any, error) {
	return nil, nil
}

func (h *fakeHost) ApplyOutcomeForecastPolicy(d model.Domain, args map[string]any) map[string]any {
	return nil
}

func (h *fakeHost) RememberForecastModel(caseID string, result any) {
}

func (h *fakeHost) SearchWeb(ctx context.Context, c model.Case, d model.Domain, query string) (string, model.TokenUsage, error) {
	return "", model.TokenUsage{}, nil
}

func (h *fakeHost) HandleCompareRecordsTool(name string, args map[string]any) (any, bool, error) {
	return nil, false, nil
}

func (h *fakeHost) HandleMCPResourceTool(ctx context.Context, d model.Domain, name string, args map[string]any) (any, bool, error) {
	return nil, false, nil
}

func (h *fakeHost) HandleMemoryTool(c model.Case, d model.Domain, name string, args map[string]any) (any, bool, error) {
	return nil, false, nil
}

func (h *fakeHost) HandleWikiTool(c model.Case, d model.Domain, name string, args map[string]any) (any, bool, error) {
	return nil, false, nil
}

func (h *fakeHost) CallAddonHTTPTool(ctx context.Context, d model.Domain, name string, args map[string]any) (any, error) {
	return nil, nil
}

func (h *fakeHost) ScanToolSecrets(d model.Domain, toolName string, payload any) ([]model.SecretFinding, any, error) {
	return nil, nil, nil
}

func (h *fakeHost) ApplyToolOutcome(d model.Domain, agentID, toolName, outcome string) (model.ToolTrustRecord, error) {
	return model.ToolTrustRecord{}, nil
}

func (h *fakeHost) BlockToolAsOf(ctx context.Context, tool string) (bool, string) {
	return false, ""
}

func (h *fakeHost) RefuseProtectedWrite(args map[string]any) error {
	return nil
}

func (h *fakeHost) EnforceNeverAndNotYet(d model.Domain, agentID, toolName string) error {
	return nil
}

func (h *fakeHost) DestructiveToolGate(ctx context.Context, c model.Case, d model.Domain, toolName string, args map[string]any) (map[string]any, error) {
	return nil, nil
}

func (h *fakeHost) ArbitrateDeferred(ctx context.Context, c model.Case, d model.Domain, pause model.DeferredToolRequest, args map[string]any) model.ArbiterReceipt {
	if h.arbitrate != nil {
		return h.arbitrate(pause, args)
	}
	return model.ArbiterReceipt{ID: "arb-none", Reason: "no arbiter"}
}

func (h *fakeHost) GateCriticForTool(c model.Case, d model.Domain, toolName string, args map[string]any) (map[string]any, error) {
	return nil, nil
}

func (h *fakeHost) TaintedWriteBlocked(c model.Case, d model.Domain, mutating bool) error {
	return nil
}

func (h *fakeHost) RequireDecideAuthority(actorID, op string) error {
	return nil
}

func (h *fakeHost) RequirePolicyActor(actorID, op string) (model.Person, error) {
	return model.Person{}, nil
}

func (h *fakeHost) Person(id string) (model.Person, error) {
	return model.Person{}, nil
}

func (h *fakeHost) ListKind(kind string) ([]map[string]any, error) {
	return nil, nil
}

func (h *fakeHost) GetInvestigation(id string) (model.InvestigationRun, error) {
	return model.InvestigationRun{}, nil
}

func (h *fakeHost) AppendStreamJSON(streamID string, payload map[string]any) {
}

func (h *fakeHost) ActivePinsForCase(c model.Case) ([]model.DecisionPin, error) {
	return nil, nil
}

func (h *fakeHost) CaseLineage(caseID string) (map[string]any, error) {
	return nil, nil
}

func (h *fakeHost) GroundTruth(c model.Case, opts AssessOptions) (any, bool) {
	return nil, false
}

func (h *fakeHost) AsOfActive(ctx context.Context) bool {
	return false
}

func (h *fakeHost) CrashAfterSteps() int {
	return 0
}

func (h *fakeHost) EdgeCompressor() func(ctx context.Context, tool, raw string) (string, error) {
	return nil
}

func (h *fakeHost) InjectionJudge() checks.InjectionJudge {
	return nil
}

func (h *fakeHost) Bus() *streams.Bus { return h.bus }

func (h *fakeHost) AsOfCutoff(ctx context.Context) string { return h.cutoff }
