package engine

import (
	"context"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/runtime"
	"github.com/idristarwala/agent-factory/internal/store"
)

type loopHit = runtime.LoopHit
type compactionResult = runtime.CompactionResult

const (
	maxCustomerReplyRetries = runtime.MaxCustomerReplyRetries
	customerReplyFallback   = runtime.CustomerReplyFallback
)

func (f *Factory) runtimeRunner() *runtime.Runner {
	return runtime.New(factoryRuntimeHost{f: f})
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

func (f *Factory) callContext(caseID string) context.Context {
	return runtime.CallContext(caseID)
}

func (f *Factory) CaseTraceContext(caseID string) (context.Context, error) {
	return f.runtimeRunner().CaseTraceContext(caseID)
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
func IsModelRefusal(resp providers.Response, err error) bool {
	return runtime.IsModelRefusal(resp, err)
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
	return h.f.Propose(caseID, "")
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
	return runtime.CallContext(caseID)
}
