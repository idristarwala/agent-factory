package engine

import (
	"context"
	"sync"
	"time"

	"github.com/idristarwala/agent-factory/internal/checks"
	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/llm"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/runtime"
	"github.com/idristarwala/agent-factory/internal/store"
	"github.com/idristarwala/agent-factory/internal/streams"
)

type loopHit = runtime.LoopHit
type compactionResult = runtime.CompactionResult

const (
	maxCustomerReplyRetries = runtime.MaxCustomerReplyRetries
	customerReplyFallback   = runtime.CustomerReplyFallback
)

func (f *Factory) runtimeRunner() *runtime.Runner {
	state := f.loopState()
	r := runtime.New(factoryRuntimeHost{f: f})
	r.BindState(state)
	return r
}

// loopState is the process-wide token, board, and escalation state. WithTenant
// copies the factory, so the runner itself is built per call and uses that
// copy's store. The shared state stays on one pointer.
func (f *Factory) loopState() *runtime.Runner {
	if f.loopMu == nil {
		f.loopMu = &sync.Mutex{}
	}
	f.loopMu.Lock()
	defer f.loopMu.Unlock()
	if f.loopRunner == nil {
		f.loopRunner = runtime.New(factoryRuntimeHost{f: f})
	}
	return f.loopRunner
}

func (f *Factory) ClaimWork(workerID string, leaseSeconds float64) (*model.WorkItem, error) {
	return f.runtimeRunner().ClaimWork(workerID, leaseSeconds)
}

func (f *Factory) CompleteWork(workID, token string, result map[string]any) (bool, error) {
	return f.runtimeRunner().CompleteWork(workID, token, result)
}

func (f *Factory) FailWork(workID, token string) error {
	return f.runtimeRunner().FailWork(workID, token)
}

func (f *Factory) RequeueWork(workID, token string) error {
	if f == nil || f.Store == nil {
		return nil
	}
	return f.Store.RequeueWork(workID, token)
}

func (f *Factory) RenewLease(workID, token string, leaseSeconds float64) (bool, error) {
	return f.runtimeRunner().RenewLease(workID, token, leaseSeconds)
}

func (f *Factory) Recover() error {
	return f.runtimeRunner().Recover()
}

func (f *Factory) AdvanceCase(caseID string) (model.Case, error) {
	return f.runtimeRunner().AdvanceCase(caseID)
}

func (f *Factory) AdvanceCaseFenced(caseID, workID, fencingToken string) (model.Case, error) {
	return f.runtimeRunner().AdvanceCaseFenced(caseID, workID, fencingToken)
}

func (f *Factory) BindWorkContext(caseID string, ctx context.Context) {
	runtime.BindWorkContext(caseID, ctx)
}

func (f *Factory) UnbindWorkContext(caseID string) {
	runtime.UnbindWorkContext(caseID)
}

func (f *Factory) CaseTraceContext(ctx context.Context, caseID string) (context.Context, error) {
	return f.runtimeRunner().CaseTraceContext(ctx, caseID)
}

func StampTrace(ctx context.Context, metadata map[string]any) map[string]any {
	return runtime.StampTrace(ctx, metadata)
}

func (f *Factory) NoteClaim(caseID, workID string) {
	runtime.NoteClaim(caseID, workID)
}

func (f *Factory) observeProposal(caseID string) {
	runtime.ObserveProposal(caseID)
}

func (f *Factory) maybeSpill(caseID, toolName, content string, h model.HarnessConfig) string {
	return f.runtimeRunner().MaybeSpill(caseID, toolName, content, h)
}

func (f *Factory) compactIfNeeded(c model.Case, d model.Domain, messages []model.ChatMessage, survival map[string]any, evidenceIDs []string) ([]model.ChatMessage, compactionResult) {
	return f.runtimeRunner().CompactIfNeeded(c, d, messages, survival, evidenceIDs)
}

func (f *Factory) ReadArtifactSlice(artifactID string, offset, length int) (map[string]any, error) {
	return f.runtimeRunner().ReadArtifactSlice(artifactID, offset, length)
}

func (f *Factory) ReadArtifactSliceForCase(caseID, artifactID string, offset, length int) (map[string]any, error) {
	return f.runtimeRunner().ReadArtifactSliceForCase(caseID, artifactID, offset, length)
}

func (f *Factory) completeTurnWithFallback(c model.Case, d model.Domain, req providers.Request) (providers.Response, error) {
	return f.runtimeRunner().CompleteTurnWithFallback(c, d, req)
}

func (f *Factory) noteToolObservation(c model.Case, trace model.ToolTrace) {
	f.runtimeRunner().NoteToolObservation(c, trace)
}

func harnessOf(d model.Domain) model.HarnessConfig { return runtime.HarnessOf(d) }
func cachePrefix(messages []model.ChatMessage) string {
	return runtime.CachePrefix(messages)
}
func prefixHash(prefix string) string { return runtime.PrefixHash(prefix) }
func reinjectSurvival(messages []model.ChatMessage, survival map[string]any) []model.ChatMessage {
	return runtime.ReinjectSurvival(messages, survival)
}
func loopBreakMessage(hit *loopHit) model.ChatMessage { return runtime.LoopBreakMessage(hit) }
func repairPrompt(tool, schemaErr string) string      { return runtime.RepairPrompt(tool, schemaErr) }
func wrapUpMessage(remainingSteps, remainingTokens int, remainingCost float64) model.ChatMessage {
	return runtime.WrapUpMessage(remainingSteps, remainingTokens, remainingCost)
}
func remainingBudgetMessage(remainingSteps, remainingTokens int, remainingCost float64) model.ChatMessage {
	return runtime.RemainingBudgetMessage(remainingSteps, remainingTokens, remainingCost)
}
func shouldWrapUp(steps, maxSteps, remaining int, usage model.TokenUsage, d model.Domain) bool {
	return runtime.ShouldWrapUp(steps, maxSteps, remaining, usage, d)
}
func isBareCustomerLabel(text string) bool { return runtime.IsBareCustomerLabel(text) }
func customerReplyFromModel(resp providers.Response) (string, []providers.ToolCall, bool) {
	return runtime.CustomerReplyFromModel(resp)
}
func customerReplyRepairMessage() model.ChatMessage { return runtime.CustomerReplyRepairMessage() }

func DetectLoops(traces []model.ToolTrace, window, repeats int) *loopHit {
	return runtime.DetectLoops(traces, window, repeats)
}
func RepairToolArguments(raw string, schema map[string]any) (map[string]any, string, error) {
	return runtime.RepairToolArguments(raw, schema)
}
func WarnOnCacheBust(previous, current string) bool {
	return runtime.WarnOnCacheBust(previous, current)
}

type factoryRuntimeHost struct{ f *Factory }

func (h factoryRuntimeHost) Now() time.Time {
	if h.f == nil || h.f.Clock == nil {
		return time.Now()
	}
	return h.f.Clock.Now()
}

func (h factoryRuntimeHost) NowISO() string {
	if h.f == nil || h.f.Clock == nil {
		return ""
	}
	return h.f.Clock.NowISO()
}

func (h factoryRuntimeHost) Event(kind string, payload map[string]any) {
	if h.f != nil {
		h.f.event(kind, payload)
	}
}

func (h factoryRuntimeHost) Refuse(op, reason string) error {
	return h.f.refuse(op, reason)
}

func (h factoryRuntimeHost) Save(kind, id string, value any) error {
	return h.f.save(kind, id, value)
}

func (h factoryRuntimeHost) Get(kind, id string) (map[string]any, error) {
	return h.f.Store.Get(kind, id)
}

func (h factoryRuntimeHost) ClaimWork(workerID, token, now, leaseUntil string) (*model.WorkItem, error) {
	return h.f.Store.ClaimWork(workerID, token, now, leaseUntil)
}

func (h factoryRuntimeHost) CompleteWork(workID, token string, result map[string]any) (bool, error) {
	return h.f.Store.CompleteWork(workID, token, result)
}

func (h factoryRuntimeHost) FailWork(workID, token, nextAttempt string) error {
	return h.f.Store.FailWork(workID, token, nextAttempt)
}

func (h factoryRuntimeHost) DeadLetterWork(workID, token string) error {
	return h.f.Store.DeadLetterWork(workID, token)
}

func (h factoryRuntimeHost) RenewLease(workID, token, leaseUntil string) (bool, error) {
	return h.f.Store.RenewLease(workID, token, leaseUntil)
}

func (h factoryRuntimeHost) RecoverLeases(now string) error {
	return h.f.Store.RecoverLeases(now)
}

func (h factoryRuntimeHost) LiveLeasedCases(now string) (map[string]bool, error) {
	return h.f.Store.LiveLeasedCases(now)
}

func (h factoryRuntimeHost) WorkFenceMatches(workID, token string) (bool, error) {
	return h.f.Store.WorkFenceMatches(workID, token)
}

func (h factoryRuntimeHost) PendingDeferred(caseID string) bool {
	pending, _ := h.f.Store.PendingDeferredForCase(caseID)
	return pending != nil
}

func (h factoryRuntimeHost) SentActions() ([]model.Action, error) {
	return store.FindTyped[model.Action](h.f.Store, "action", "state", string(model.ActionSent))
}

func (h factoryRuntimeHost) InterruptAction(actionID string, receipt model.Receipt) error {
	return h.f.Store.InterruptAction(actionID, receipt)
}

func (h factoryRuntimeHost) GetCase(id string) (model.Case, error) {
	return h.f.getCase(id)
}

func (h factoryRuntimeHost) GetDomain(id string) (model.Domain, error) {
	return h.f.getDomain(id)
}

func (h factoryRuntimeHost) IntakeBlocksWork(kind, id string) error {
	return h.f.intakeBlocksWork(kind, id)
}

func (h factoryRuntimeHost) Observe(caseID string) error {
	_, err := h.f.Observe(caseID, nil)
	return err
}

func (h factoryRuntimeHost) Propose(caseID string) (model.Proposal, error) {
	return h.f.runtimeRunner().Propose(caseID, "")
}

func (h factoryRuntimeHost) Check(proposalID string) error {
	_, err := h.f.Check(proposalID, nil)
	return err
}

func (h factoryRuntimeHost) SetCondition(c model.Case, cond model.CaseCondition, reason string) (model.Case, error) {
	return h.f.setCondition(c, cond, reason)
}

func (h factoryRuntimeHost) RepairChatToolPairing(messages []model.ChatMessage) []model.ChatMessage {
	return repairChatToolPairing(messages)
}

func (h factoryRuntimeHost) FallbackProvider() providers.Provider {
	if h.f == nil {
		return nil
	}
	return h.f.Fallback
}

func (h factoryRuntimeHost) ChargeProvider(p providers.Provider) providers.Provider {
	if h.f == nil {
		return p
	}
	return h.f.build.Charge(p, teamCalls)
}

func (h factoryRuntimeHost) ChargeTeam(p providers.Provider) providers.Provider {
	return h.ChargeProvider(p)
}

func (h factoryRuntimeHost) WorkerProvider() providers.Provider {
	if h.f == nil {
		return nil
	}
	return h.f.ProviderFor("worker")
}

func (h factoryRuntimeHost) CompleteTurnCase(caseID string, d model.Domain, req providers.Request) (providers.Response, error) {
	return h.f.completeTurnCase(caseID, d, req)
}

func (h factoryRuntimeHost) CanAffordRetry(d model.Domain, c model.Case, cost float64, usage providers.Usage) bool {
	return h.f.canAffordRetry(d, c, cost, usage)
}

func (h factoryRuntimeHost) CallContext(caseID string) context.Context {
	return h.f.callContext(caseID)
}

func (h factoryRuntimeHost) Store() *store.Store {
	if h.f == nil {
		return nil
	}
	return h.f.Store
}
func (h factoryRuntimeHost) Clock() clock.Clock {
	if h.f == nil {
		return nil
	}
	return h.f.Clock
}
func (h factoryRuntimeHost) GetConfig(id string) (model.Configuration, error) {
	return h.f.getConfig(id)
}
func (h factoryRuntimeHost) GetProposal(id string) (model.Proposal, error) {
	return h.f.getProposal(id)
}
func (h factoryRuntimeHost) SaveCase(c model.Case) error { return h.f.saveCase(c) }
func (h factoryRuntimeHost) ObserveCase(ctx context.Context, caseID string, names []string, records []map[string]any) error {
	_, err := h.f.observe(ctx, caseID, names, inlineEvidenceFromMaps(records))
	return err
}

func inlineEvidenceFromMaps(records []map[string]any) []InlineEvidence {
	if len(records) == 0 {
		return nil
	}
	out := make([]InlineEvidence, 0, len(records))
	for _, rec := range records {
		item := InlineEvidence{Value: rec["value"]}
		if name, ok := rec["name"].(string); ok {
			item.Name = name
		}
		if status, ok := rec["status"].(string); ok {
			item.Status = model.EvidenceStatus(status)
		}
		if source, ok := rec["source"].(string); ok {
			item.Source = source
		}
		if provenance, ok := rec["provenance"].(string); ok {
			item.Provenance = provenance
		}
		out = append(out, item)
	}
	return out
}
func (h factoryRuntimeHost) Provider() providers.Provider {
	if h.f == nil {
		return nil
	}
	return h.f.Provider
}
func (h factoryRuntimeHost) Roles() providers.RoleSet {
	if h.f == nil {
		return providers.RoleSet{}
	}
	return h.f.Roles
}
func (h factoryRuntimeHost) ProviderFor(role string) providers.Provider { return h.f.ProviderFor(role) }
func (h factoryRuntimeHost) EscalationProvider() providers.Provider {
	if h.f == nil {
		return nil
	}
	return h.f.EscalationProvider
}
func (h factoryRuntimeHost) VerifierProvider() providers.Provider {
	if h.f == nil {
		return nil
	}
	return h.f.VerifierProvider
}
func (h factoryRuntimeHost) ArbiterProvider() providers.Provider {
	if h.f == nil {
		return nil
	}
	return h.f.ArbiterProvider
}
func (h factoryRuntimeHost) FrontierAdvisor() providers.Provider {
	if h.f == nil {
		return nil
	}
	return h.f.FrontierAdvisor
}
func (h factoryRuntimeHost) ApplicableLessons(ctx context.Context, cfg model.Configuration, caseID string, facts []model.Evidence) []model.Lesson {
	return h.f.applicableLessons(ctx, cfg, caseID, facts)
}
func (h factoryRuntimeHost) ActiveLessonStatements(ctx context.Context, cfg model.Configuration, caseID string, facts []model.Evidence) []string {
	return h.f.activeLessonStatements(ctx, cfg, caseID, facts)
}
func (h factoryRuntimeHost) ApplyLessons(ctx context.Context, caseID string, cfg model.Configuration, facts []model.Evidence, answer any) (any, []string) {
	return h.f.applyLessons(ctx, caseID, cfg, facts, answer)
}
func (h factoryRuntimeHost) WithRolePrompt(domainID, role, instructions string) string {
	return h.f.withRolePrompt(domainID, role, instructions)
}
func (h factoryRuntimeHost) RolePrompt(domainID, role string) string {
	return h.f.rolePrompt(domainID, role)
}
func (h factoryRuntimeHost) UsageCostFor(d model.Domain, usage providers.Usage, fallback float64, provider providers.Provider) float64 {
	return h.f.usageCostFor(d, usage, fallback, provider)
}
func (h factoryRuntimeHost) RecordModelCall(domainID, role string, provider providers.Provider, resp providers.Response) {
	h.f.recordModelCall(domainID, role, provider, resp)
}
func (h factoryRuntimeHost) SettleModelCall(d model.Domain, role, reservation string, fallback float64, usage providers.Usage, failed bool) error {
	return h.f.settleModelCall(d, role, reservation, fallback, usage, failed)
}
func (h factoryRuntimeHost) FailModelCall(c model.Case, d model.Domain, reason string) error {
	return h.f.failModelCall(c, d, reason)
}
func (h factoryRuntimeHost) FailModelCallErr(c model.Case, d model.Domain, reason string, cause error) error {
	return h.f.failModelCallErr(c, d, reason, cause)
}
func (h factoryRuntimeHost) Complete(d model.Domain, req providers.Request, facts []model.Evidence, lessons []string) (providers.Response, error) {
	return h.f.complete(d, req, facts, lessons)
}
func (h factoryRuntimeHost) CompleteCase(caseID string, d model.Domain, req providers.Request, facts []model.Evidence, lessons []string) (providers.Response, error) {
	return h.f.completeCase(caseID, d, req, facts, lessons)
}
func (h factoryRuntimeHost) ReserveBudget(domainID string, amount float64) (string, error) {
	return h.f.ReserveBudget(domainID, amount)
}
func (h factoryRuntimeHost) BudgetSnapshot(domainID string) (map[string]float64, error) {
	return h.f.BudgetSnapshot(domainID)
}
func (h factoryRuntimeHost) SnapshotFacts(ctx context.Context, snapshotID string) ([]model.Evidence, error) {
	return h.f.snapshotFacts(ctx, snapshotID)
}
func (h factoryRuntimeHost) LoadedDomain(id string) runtime.LoadedDomain {
	loaded := h.f.loadedDomain(id)
	hooks := make([]runtime.Hook, 0, len(loaded.Hooks))
	for _, hook := range loaded.Hooks {
		hooks = append(hooks, runtime.Hook(hook))
	}
	return runtime.LoadedDomain{
		ID: loaded.ID, MCP: loaded.MCP, Dir: loaded.Dir, MaxToolSteps: loaded.MaxToolSteps, MaxTurns: loaded.MaxTurns,
		MCPReadOnly: loaded.MCPReadOnly, MutatingTools: loaded.MutatingTools, ReadOnlyTools: loaded.ReadOnlyTools,
		ToolTimeoutSeconds: loaded.ToolTimeoutSeconds, OperatorLoaded: loaded.OperatorLoaded, Hooks: hooks,
	}
}
func (h factoryRuntimeHost) CaseImages(c model.Case) []model.ImageEvidence { return h.f.caseImages(c) }
func (h factoryRuntimeHost) MissingCited(caseID string, cited []string, known map[string]bool) []string {
	return h.f.missingCited(caseID, cited, known)
}
func (h factoryRuntimeHost) WithFieldSources(caseID string, cited []string, fields any) []string {
	return h.f.withFieldSources(caseID, cited, fields)
}
func (h factoryRuntimeHost) WithWebSources(caseID string, cited []string, snapshot map[string]any) map[string]any {
	return h.f.withWebSources(caseID, cited, snapshot)
}
func (h factoryRuntimeHost) CitedWeb(caseID string, cited []string) ([]model.WebSource, []string) {
	return h.f.citedWeb(caseID, cited)
}
func (h factoryRuntimeHost) RetrieveDecisionMemory(ctx context.Context, c model.Case, d model.Domain, facts []model.Evidence) ([]model.MemoryCitation, []string) {
	return h.f.retrieveDecisionMemory(ctx, c, d, facts)
}
func (h factoryRuntimeHost) AssembleWindow(c model.Case, d model.Domain, cfg model.Configuration, lessons []string, snapshot map[string]any, userText string) llm.Window {
	return h.f.assembleWindow(c, d, cfg, lessons, snapshot, userText)
}
func (h factoryRuntimeHost) PersistProvenance(c *model.Case, window llm.Window, kind string) {
	h.f.persistProvenance(c, window, kind)
}
func (h factoryRuntimeHost) SkillAuthority(domainID string) string {
	return h.f.skillAuthority(domainID)
}
func (h factoryRuntimeHost) ApplyOutcomeCalibration(d model.Domain, answer any) any {
	return h.f.applyOutcomeCalibration(d, answer)
}
func (h factoryRuntimeHost) ApplyPinHold(prop model.Proposal, c model.Case, d model.Domain) (model.Proposal, error) {
	return h.f.applyPinHold(prop, c, d)
}
func (h factoryRuntimeHost) AttachProposalToOpenSet(c model.Case, prop model.Proposal) error {
	return h.f.attachProposalToOpenSet(c, prop)
}
func (h factoryRuntimeHost) PreserveSettledCase(c model.Case) model.Case {
	return h.f.preserveSettledCase(c)
}
func (h factoryRuntimeHost) RecordLivePrediction(d model.Domain, c model.Case, prop model.Proposal, raw any) {
	h.f.recordLivePrediction(d, c, prop, raw)
}
func (h factoryRuntimeHost) RuleRefs(lessonIDs []string) []model.RuleRef {
	return h.f.ruleRefs(lessonIDs)
}
func (h factoryRuntimeHost) ObserveProposal(caseID string) { h.f.observeProposal(caseID) }
func (h factoryRuntimeHost) ParseFieldProposals(d model.Domain, parsed map[string]any, defaultCited []string) ([]model.FieldProposal, map[string]any, error) {
	return parseFieldProposals(d, parsed, defaultCited)
}
func (h factoryRuntimeHost) ApplyOfflineFieldRules(d model.Domain, facts []model.Evidence, lessons []string, input map[string]any) (map[string]any, []model.FieldProposal, []any) {
	return h.f.applyOfflineFieldRules(d, facts, lessons, input)
}
func (h factoryRuntimeHost) SyncParsedFieldsWithAnswer(d model.Domain, parsed map[string]any, answer any, annotation string) {
	syncParsedFieldsWithAnswer(d, parsed, answer, annotation)
}
func (h factoryRuntimeHost) CollectCited(fields []model.FieldProposal, fallback []string) []string {
	return collectCited(fields, fallback)
}
func (h factoryRuntimeHost) FieldAnswerDocs(fields []model.FieldProposal) []map[string]any {
	return fieldAnswerDocs(fields)
}
func (h factoryRuntimeHost) ScoreAgainstTruth(d model.Domain, answer, truth any) float64 {
	return scoreAgainstTruth(d, answer, truth)
}
func (h factoryRuntimeHost) ApplyOfflineRules(rules []map[string]any, facts []model.Evidence, lessons []string, allowed []string) (string, []any) {
	return applyOfflineRules(rules, facts, lessons, allowed)
}
func (h factoryRuntimeHost) RuntimeDomain(d model.Domain) (model.Domain, error) {
	return h.f.runtimeDomain(d)
}
func (h factoryRuntimeHost) DomainTools(d model.Domain) ([]runtime.RegisteredTool, error) {
	return h.f.domainTools(d)
}
func (h factoryRuntimeHost) PinnedHTTPTools(d model.Domain) []runtime.RegisteredTool {
	return h.f.pinnedHTTPTools(d)
}
func (h factoryRuntimeHost) MemoryBuiltinTools(d model.Domain) []runtime.RegisteredTool {
	return h.f.memoryBuiltinTools(d)
}
func (h factoryRuntimeHost) WikiBuiltinTools() []runtime.RegisteredTool {
	return h.f.wikiBuiltinTools()
}
func (h factoryRuntimeHost) MCPResourceTools(d model.Domain) []runtime.RegisteredTool {
	return h.f.mcpResourceTools(d)
}
func (h factoryRuntimeHost) DiscoverAgents(q model.AgentQuery) ([]model.AgentCard, error) {
	return h.f.DiscoverAgents(q)
}
func (h factoryRuntimeHost) CompareRecordsTool() runtime.RegisteredTool {
	return h.f.compareRecordsTool()
}
func (h factoryRuntimeHost) PatternBuiltinTools() []runtime.RegisteredTool {
	return h.f.patternBuiltinTools()
}
func (h factoryRuntimeHost) DomainForecastTools(d model.Domain) []runtime.RegisteredTool {
	return h.f.domainForecastTools(d)
}
func (h factoryRuntimeHost) WebSearchTools(d model.Domain) []runtime.RegisteredTool {
	return h.f.webSearchTools(d)
}
func (h factoryRuntimeHost) NamedForecastTools(d model.Domain, names []string) []runtime.RegisteredTool {
	return h.f.namedForecastTools(d, names)
}
func (h factoryRuntimeHost) InvestigationBuiltinTools(d model.Domain) []runtime.RegisteredTool {
	return h.f.investigationBuiltinTools(d)
}
func (h factoryRuntimeHost) NamedInvestigationTools(d model.Domain, names []string) []runtime.RegisteredTool {
	return h.f.namedInvestigationTools(d, names)
}
func (h factoryRuntimeHost) HandleInvestigationTool(ctx context.Context, c model.Case, d model.Domain, name string, args map[string]any) (any, bool, error) {
	return h.f.handleInvestigationTool(ctx, c, d, name, args)
}
func (h factoryRuntimeHost) StartDatasetInvestigation(ctx context.Context, domainID, question string) (model.InvestigationRun, error) {
	return h.f.StartRuntimeInvestigation(ctx, domainID, question)
}
func (h factoryRuntimeHost) AdvertiseTools(tools []runtime.RegisteredTool) []providers.ToolDef {
	return h.f.advertiseTools(tools)
}
func (h factoryRuntimeHost) HandlePatternTool(name string, args map[string]any) (any, bool, error) {
	return h.f.handlePatternTool(name, args)
}
func (h factoryRuntimeHost) HandleForecastTool(name string, args map[string]any) (any, bool, error) {
	return h.f.handleForecastTool(name, args)
}
func (h factoryRuntimeHost) FillSeries(ctx context.Context, c model.Case, args map[string]any) (map[string]any, error) {
	return h.f.fillSeries(ctx, c, args)
}
func (h factoryRuntimeHost) ApplyOutcomeForecastPolicy(d model.Domain, args map[string]any) map[string]any {
	return h.f.applyOutcomeForecastPolicy(d, args)
}
func (h factoryRuntimeHost) RememberForecastModel(caseID string, result any) {
	h.f.rememberForecastModel(caseID, result)
}
func (h factoryRuntimeHost) SearchWeb(ctx context.Context, c model.Case, d model.Domain, query string) (string, model.TokenUsage, error) {
	return h.f.searchWeb(ctx, c, d, query)
}
func (h factoryRuntimeHost) HandleCompareRecordsTool(name string, args map[string]any) (any, bool, error) {
	return h.f.handleCompareRecordsTool(name, args)
}
func (h factoryRuntimeHost) HandleMCPResourceTool(ctx context.Context, d model.Domain, name string, args map[string]any) (any, bool, error) {
	return h.f.handleMCPResourceTool(ctx, d, name, args)
}
func (h factoryRuntimeHost) HandleMemoryTool(c model.Case, d model.Domain, name string, args map[string]any) (any, bool, error) {
	return h.f.handleMemoryTool(c, d, name, args)
}
func (h factoryRuntimeHost) HandleWikiTool(c model.Case, d model.Domain, name string, args map[string]any) (any, bool, error) {
	return h.f.handleWikiTool(c, d, name, args)
}
func (h factoryRuntimeHost) CallAddonHTTPTool(ctx context.Context, d model.Domain, name string, args map[string]any) (any, error) {
	return h.f.callAddonHTTPTool(ctx, d, name, args)
}
func (h factoryRuntimeHost) ScanToolSecrets(d model.Domain, toolName string, payload any) ([]model.SecretFinding, any, error) {
	return h.f.scanToolSecrets(d, toolName, payload)
}
func (h factoryRuntimeHost) ApplyToolOutcome(d model.Domain, agentID, toolName, outcome string) (model.ToolTrustRecord, error) {
	return h.f.applyToolOutcome(d, agentID, toolName, outcome)
}
func (h factoryRuntimeHost) BlockToolAsOf(ctx context.Context, tool string) (bool, string) {
	return h.f.blockToolAsOf(ctx, tool)
}
func (h factoryRuntimeHost) RefuseProtectedWrite(args map[string]any) error {
	return h.f.refuseProtectedWrite(args)
}
func (h factoryRuntimeHost) EnforceNeverAndNotYet(d model.Domain, agentID, toolName string) error {
	return h.f.enforceNeverAndNotYet(d, agentID, toolName)
}
func (h factoryRuntimeHost) DestructiveToolGate(ctx context.Context, c model.Case, d model.Domain, toolName string, args map[string]any) (map[string]any, error) {
	return h.f.destructiveToolGate(ctx, c, d, toolName, args)
}
func (h factoryRuntimeHost) ArbitrateDeferred(ctx context.Context, c model.Case, d model.Domain, pause model.DeferredToolRequest, args map[string]any) model.ArbiterReceipt {
	return h.f.gov().ArbitrateDeferred(ctx, c, d, pause, args)
}
func (h factoryRuntimeHost) GateCriticForTool(c model.Case, d model.Domain, toolName string, args map[string]any) (map[string]any, error) {
	return h.f.gateCriticForTool(c, d, toolName, args)
}
func (h factoryRuntimeHost) TaintedWriteBlocked(c model.Case, d model.Domain, mutating bool) error {
	return h.f.taintedWriteBlocked(c, d, mutating)
}
func (h factoryRuntimeHost) RequireDecideAuthority(actorID, op string) error {
	return h.f.requireDecideAuthority(actorID, op)
}
func (h factoryRuntimeHost) RequirePolicyActor(actorID, op string) (model.Person, error) {
	return h.f.requirePolicyActor(actorID, op)
}
func (h factoryRuntimeHost) Person(id string) (model.Person, error) { return h.f.person(id) }
func (h factoryRuntimeHost) ListKind(kind string) ([]map[string]any, error) {
	return h.f.listKind(kind)
}
func (h factoryRuntimeHost) GetInvestigation(id string) (model.InvestigationRun, error) {
	return h.f.getInvestigation(id)
}
func (h factoryRuntimeHost) AppendStreamJSON(streamID string, payload map[string]any) {
	h.f.appendStreamJSON(streamID, payload)
}
func (h factoryRuntimeHost) ActivePinsForCase(c model.Case) ([]model.DecisionPin, error) {
	return h.f.activePinsForCase(c)
}
func (h factoryRuntimeHost) CaseLineage(caseID string) (map[string]any, error) {
	return h.f.CaseLineage(caseID)
}
func (h factoryRuntimeHost) GroundTruth(c model.Case, opts runtime.AssessOptions) (any, bool) {
	return h.f.groundTruth(c, AssessOptions{IncludeProposed: opts.IncludeProposed})
}
func (h factoryRuntimeHost) AsOfActive(ctx context.Context) bool { return asOfActive(ctx) }
func (h factoryRuntimeHost) AsOfCutoff(ctx context.Context) string {
	return currentAsOf(ctx).Cutoff
}
func (h factoryRuntimeHost) Bus() *streams.Bus { return h.f.StreamBus() }
func (h factoryRuntimeHost) CrashAfterSteps() int {
	if h.f == nil {
		return 0
	}
	return h.f.CrashAfterSteps
}
func (h factoryRuntimeHost) EdgeCompressor() func(ctx context.Context, tool, raw string) (string, error) {
	if h.f == nil {
		return nil
	}
	return h.f.EdgeCompressor
}
func (h factoryRuntimeHost) InjectionJudge() checks.InjectionJudge {
	if h.f == nil {
		return nil
	}
	return h.f.InjectionJudge
}
