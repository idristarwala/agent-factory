package engine

import (
	"context"

	"github.com/idristarwala/agent-factory/internal/checks"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/runtime"
)

type TurnResult = runtime.TurnResult
type BoardPostInput = runtime.BoardPostInput
type PruneStats = runtime.PruneStats
type EscalatingModel = runtime.EscalatingModel
type FailureDossier = runtime.FailureDossier
type DeferredPause = runtime.DeferredPause
type CompactionResult = runtime.CompactionResult
type CompactionOptions = runtime.CompactionOptions
type LoopHit = runtime.LoopHit
type ObservationRecord = runtime.ObservationRecord
type capabilityRuntime = runtime.CapabilityRuntime
type specialistBudget = runtime.SpecialistBudget
type specialistCall = runtime.SpecialistCall
type loopOutcome = runtime.LoopOutcome
type teamTalk = runtime.TeamTalk

func (f *Factory) CaseBoardView(caseID string) (model.CaseBoardView, error) {
	return f.runtimeRunner().CaseBoardView(caseID)
}
func (f *Factory) CaseRoster(caseID string) ([]model.SwarmRosterEntry, error) {
	return f.runtimeRunner().CaseRoster(caseID)
}
func (f *Factory) CaseTrajectory(caseID string) ([]model.TrajectoryStep, error) {
	return f.runtimeRunner().CaseTrajectory(caseID)
}
func (f *Factory) CaseView(caseID string) (map[string]any, error) {
	return f.runtimeRunner().CaseView(caseID)
}
func (f *Factory) ChallengeInvestigationFinding(investigationID, actorID, targetID, kind, body string) (model.InvestigationFinding, error) {
	return f.runtimeRunner().ChallengeInvestigationFinding(investigationID, actorID, targetID, kind, body)
}
func (f *Factory) CompactIfNeeded(c model.Case, d model.Domain, messages []model.ChatMessage, survival map[string]any, evidenceIDs []string) ([]model.ChatMessage, CompactionResult) {
	return f.runtimeRunner().CompactIfNeeded(c, d, messages, survival, evidenceIDs)
}
func (f *Factory) CompleteTurnWithFallback(c model.Case, d model.Domain, req providers.Request) (providers.Response, error) {
	return f.runtimeRunner().CompleteTurnWithFallback(c, d, req)
}
func (f *Factory) DisableSpecialists(domainID, actorID string) (model.Domain, error) {
	return f.runtimeRunner().DisableSpecialists(domainID, actorID)
}
func (f *Factory) EvaluateBaselineGate(domainID, actorID string, heldOut []string) (model.BaselineGate, error) {
	return f.runtimeRunner().EvaluateBaselineGate(domainID, actorID, heldOut)
}
func (f *Factory) ExpireDeferredPauses() (int, error) {
	return f.runtimeRunner().ExpireDeferredPauses()
}
func (f *Factory) GetDeferred(id string) (model.DeferredToolRequest, error) {
	return f.runtimeRunner().GetDeferred(id)
}
func (f *Factory) ListBoard(caseID string) ([]model.CaseBoardMessage, error) {
	return f.runtimeRunner().ListBoard(caseID)
}
func (f *Factory) ListDeferred(status, caseID string) ([]model.DeferredToolRequest, error) {
	return f.runtimeRunner().ListDeferred(status, caseID)
}
func (f *Factory) ListInvestigationFindings(investigationID string) ([]model.InvestigationFinding, error) {
	return f.runtimeRunner().ListInvestigationFindings(investigationID)
}
func (f *Factory) ListSpecialistTraces(caseID, domainID string) ([]model.SpecialistTrace, error) {
	return f.runtimeRunner().ListSpecialistTraces(caseID, domainID)
}
func (f *Factory) MaybeSpill(caseID, toolName, content string, h model.HarnessConfig) string {
	return f.runtimeRunner().MaybeSpill(caseID, toolName, content, h)
}
func (f *Factory) NoteToolObservation(c model.Case, trace model.ToolTrace) {
	f.runtimeRunner().NoteToolObservation(c, trace)
}
func (f *Factory) PostBoardMessage(caseID string, in BoardPostInput) (model.CaseBoardMessage, error) {
	return f.runtimeRunner().PostBoardMessage(caseID, in)
}
func (f *Factory) PostInvestigationFinding(finding model.InvestigationFinding, dryRun bool) (model.InvestigationFinding, error) {
	return f.runtimeRunner().PostInvestigationFinding(finding, dryRun)
}
func (f *Factory) PromoteSpecialists(domainID, actorID, overrideReason string, force bool) (model.Domain, error) {
	return f.runtimeRunner().PromoteSpecialists(domainID, actorID, overrideReason, force)
}
func (f *Factory) Propose(caseID, configurationID string) (model.Proposal, error) {
	return f.runtimeRunner().Propose(caseID, configurationID)
}
func (f *Factory) ResolveDeferred(id, actorID string, result model.DeferredToolResult) (TurnResult, error) {
	return f.runtimeRunner().ResolveDeferred(id, actorID, result)
}
func (f *Factory) ReviewProposal(caseID string) (map[string]any, error) {
	return f.runtimeRunner().ReviewProposal(caseID)
}
func (f *Factory) RunTurn(caseID, message string) (TurnResult, error) {
	return f.runtimeRunner().RunTurn(caseID, message)
}
func (f *Factory) SetTokenSink(caseID string, sink providers.TokenHandler) {
	f.runtimeRunner().SetTokenSink(caseID, sink)
}
func (f *Factory) SubscribeBoard(caseID string) (<-chan model.CaseBoardMessage, func()) {
	return f.runtimeRunner().SubscribeBoard(caseID)
}
func (f *Factory) addSpecialists(c model.Case, d model.Domain, req providers.Request, planned []model.SpecialistTemplate, runs []model.SpecialistRun, budget *specialistBudget, call specialistCall) ([]model.SpecialistTemplate, []model.TeamQuestion) {
	return f.runtimeRunner().AddSpecialists(c, d, req, planned, runs, budget, call)
}
func (f *Factory) adviseFromDossier(ctx context.Context, d model.Domain, dossier FailureDossier) (string, error) {
	return f.runtimeRunner().AdviseFromDossier(ctx, d, dossier)
}
func (f *Factory) applyToolResultGuardrail(ctx context.Context, c model.Case, d model.Domain, toolName string, result any) (any, checks.InjectionVerdict) {
	return f.runtimeRunner().ApplyToolResultGuardrail(ctx, c, d, toolName, result)
}
func (f *Factory) archiveObservation(c model.Case, toolName, body string) ObservationRecord {
	return f.runtimeRunner().ArchiveObservation(c, toolName, body)
}
func (f *Factory) asymmetricReview(ctx context.Context, d model.Domain, diff string) (string, error) {
	return f.runtimeRunner().AsymmetricReview(ctx, d, diff)
}
func (f *Factory) canAffordRetry(d model.Domain, c model.Case, cost float64, usage providers.Usage) bool {
	return f.runtimeRunner().CanAffordRetry(d, c, cost, usage)
}
func (f *Factory) coldVerifierBlocksAction(d model.Domain, prop model.Proposal, standing bool) error {
	return f.runtimeRunner().ColdVerifierBlocksAction(d, prop, standing)
}
func (f *Factory) completeProvider(ctx context.Context, d model.Domain, caseID string, provider providers.Provider, req providers.Request) (providers.Response, error) {
	return f.runtimeRunner().CompleteProvider(ctx, d, caseID, provider, req)
}
func (f *Factory) completeTurnCase(caseID string, d model.Domain, req providers.Request) (providers.Response, error) {
	return f.runtimeRunner().CompleteTurnCase(caseID, d, req)
}
func (f *Factory) completionTokenBudget(d model.Domain, usage providers.Usage) int {
	return f.runtimeRunner().CompletionTokenBudget(d, usage)
}
func (f *Factory) compressToolOutput(ctx context.Context, d model.Domain, toolName, raw string) string {
	return f.runtimeRunner().CompressToolOutput(ctx, d, toolName, raw)
}
func (f *Factory) executeToolCall(ctx context.Context, c model.Case, d model.Domain, tools []registeredTool, call providers.ToolCall, turn int, lessons []model.Lesson, rt *capabilityRuntime) (trace model.ToolTrace) {
	return f.runtimeRunner().ExecuteToolCall(ctx, c, d, tools, call, turn, lessons, rt)
}
func (f *Factory) findingContext(investigationID, authorID string, round int, limit int, share bool) string {
	return f.runtimeRunner().FindingContext(investigationID, authorID, round, limit, share)
}
func (f *Factory) flushTokenRedactor(caseID string) { f.runtimeRunner().FlushTokenRedactor(caseID) }
func (f *Factory) latestProposal(caseID string) (model.Proposal, error) {
	return f.runtimeRunner().LatestProposal(caseID)
}
func (f *Factory) loopTools(d model.Domain, rt *capabilityRuntime) ([]registeredTool, error) {
	return f.runtimeRunner().LoopTools(d, rt)
}
func (f *Factory) noteTurnFailure(c model.Case, d model.Domain, traces []model.ToolTrace, trace model.ToolTrace) string {
	return f.runtimeRunner().NoteTurnFailure(c, d, traces, trace)
}
func (f *Factory) planSpecialists(c model.Case, d model.Domain, req providers.Request, facts []model.Evidence, lessons []string, budget *specialistBudget, call specialistCall) []model.SpecialistTemplate {
	return f.runtimeRunner().PlanSpecialists(c, d, req, facts, lessons, budget, call)
}
func (f *Factory) promotedWorker(caseID string) providers.Provider {
	return f.runtimeRunner().PromotedWorker(caseID)
}
func (f *Factory) proposalSetOwnershipConflict(proposalIDs []string) error {
	return f.runtimeRunner().ProposalSetOwnershipConflict(proposalIDs)
}
func (f *Factory) publishToken(caseID, delta string) { f.runtimeRunner().PublishToken(caseID, delta) }
func (f *Factory) recallObservation(c model.Case, id string, offset, limit int) (map[string]any, error) {
	return f.runtimeRunner().RecallObservation(c, id, offset, limit)
}
func (f *Factory) runSpecialist(c model.Case, d model.Domain, req providers.Request, facts []model.Evidence, lessons []string, spec model.SpecialistTemplate, policy model.SpecialistPolicy, budget *specialistBudget, call specialistCall) model.SpecialistRun {
	return f.runtimeRunner().RunSpecialist(c, d, req, facts, lessons, spec, policy, budget, call)
}
func (f *Factory) runTeam(c model.Case, d model.Domain, req providers.Request, facts []model.Evidence, lessons []string, planned []model.SpecialistTemplate, policy model.SpecialistPolicy, budget *specialistBudget, call specialistCall) (outputs, runs []model.SpecialistRun, err error) {
	return f.runtimeRunner().RunTeam(c, d, req, facts, lessons, planned, policy, budget, call)
}
func (f *Factory) saveSpecialistTrace(c model.Case, trace model.SpecialistTrace) error {
	return f.runtimeRunner().SaveSpecialistTrace(c, trace)
}
func (f *Factory) wakeMentioned(c model.Case, d model.Domain, msg model.CaseBoardMessage) error {
	return f.runtimeRunner().WakeMentioned(c, d, msg)
}

func builtinTool(name, desc string, schema map[string]any) registeredTool {
	return runtime.BuiltinTool(name, desc, schema)
}
func findTool(tools []registeredTool, name string) (registeredTool, bool) {
	return runtime.FindTool(tools, name)
}
func repairChatToolPairing(messages []model.ChatMessage) []model.ChatMessage {
	return runtime.RepairChatToolPairing(messages)
}
func composeCapabilities(in []model.Capability) []model.Capability {
	return runtime.ComposeCapabilities(in)
}
func IsDeferredPause(err error) (DeferredPause, bool)      { return runtime.IsDeferredPause(err) }
func IsPausedTurn(err error) (model.PausedTurnError, bool) { return runtime.IsPausedTurn(err) }
func PruneToolOutput(toolName, content string, maxBytes int) (string, PruneStats) {
	return runtime.PruneToolOutput(toolName, content, maxBytes)
}
func ParseMentions(body string, extra []string) []string { return runtime.ParseMentions(body, extra) }
func NewEscalatingModel(worker, frontier providers.Provider, after int) *EscalatingModel {
	return runtime.NewEscalatingModel(worker, frontier, after)
}
func BuildFailureDossier(goal, artifact string, errors []string) FailureDossier {
	return runtime.BuildFailureDossier(goal, artifact, errors)
}
func normalizeEscalation(cfg model.EscalationConfig) model.EscalationConfig {
	return runtime.NormalizeEscalation(cfg)
}
func normalizeSpecialistPolicy(p model.SpecialistPolicy) model.SpecialistPolicy {
	return runtime.NormalizeSpecialistPolicy(p)
}
func normalizeSwarmPolicy(p model.SwarmPolicy, specialist model.SpecialistPolicy) model.SwarmPolicy {
	return runtime.NormalizeSwarmPolicy(p, specialist)
}
func normalizeSwarmDiscovery(p model.SwarmPolicy) model.SwarmPolicy {
	return runtime.NormalizeSwarmDiscovery(p)
}
func criticEnabled(p model.SwarmPolicy) bool { return runtime.CriticEnabled(p) }
func newCapabilityRuntime(d model.Domain, c model.Case) *capabilityRuntime {
	return runtime.NewCapabilityRuntime(d, c)
}
func sortedToolDefs(tools []registeredTool) []providers.ToolDef {
	return runtime.SortedToolDefs(tools)
}
func addUsageToProvider(a providers.Usage, b providers.Usage) providers.Usage {
	return runtime.AddUsageToProvider(a, b)
}
func truncatedAnswer(resp providers.Response) bool { return runtime.TruncatedAnswer(resp) }
func reasoningObserved(provider providers.Provider, resp providers.Response) bool {
	return runtime.ReasoningObserved(provider, resp)
}
func truncationRecoveryPrompt() string { return runtime.TruncationRecoveryPrompt() }
func missingCitations(cited []string, known map[string]bool) []string {
	return runtime.MissingCitations(cited, known)
}
func parseDeferredResult(result any) (map[string]any, bool) {
	return runtime.ParseDeferredResult(result)
}
func toolResultText(result any) string                    { return runtime.ToolResultText(result) }
func runContribution(run model.SpecialistRun) any         { return runtime.RunContribution(run) }
func canonicalReport(row map[string]any) map[string]any   { return runtime.CanonicalReport(row) }
func toolDefs(tools []registeredTool) []providers.ToolDef { return runtime.ToolDefs(tools) }
func proposalSchemaFor(d model.Domain) map[string]any     { return runtime.ProposalSchemaFor(d) }
func validateProposalSchema(parsed map[string]any, schema map[string]any) error {
	return runtime.ValidateProposalSchema(parsed, schema)
}
func checkpointFromResponse(resp providers.Response) map[string]any {
	return runtime.CheckpointFromResponse(resp)
}
func responseFromCheckpoint(payload map[string]any) providers.Response {
	return runtime.ResponseFromCheckpoint(payload)
}
func checkpointFromTrace(trace model.ToolTrace) map[string]any {
	return runtime.CheckpointFromTrace(trace)
}
func traceFromCheckpoint(payload map[string]any, turn int, call providers.ToolCall) model.ToolTrace {
	return runtime.TraceFromCheckpoint(payload, turn, call)
}

const dossierByteCap = runtime.DossierByteCap

type EdgeCompressConfig = model.EdgeCompressConfig

func validateSpecialistOwnership(specs []model.SpecialistTemplate) error {
	return runtime.ValidateSpecialistOwnership(specs)
}
func requireBaselineGate(p model.SpecialistPolicy) bool { return runtime.RequireBaselineGate(p) }
func normalizeVerifier(cfg model.AdversarialVerifier) model.AdversarialVerifier {
	return runtime.NormalizeVerifier(cfg)
}
func normalizeArbiter(cfg model.ArbiterConfig) model.ArbiterConfig {
	return runtime.NormalizeArbiter(cfg)
}
func normalizeInjectionConfig(cfg checks.InjectionConfig) checks.InjectionConfig {
	return runtime.NormalizeInjectionConfig(cfg)
}

func reportText(run model.SpecialistRun, room int) string { return runtime.ReportText(run, room) }
func reportRoom(c model.Case, facts []model.Evidence) int { return runtime.ReportRoom(c, facts) }
func withLostRuns(outputs, runs []model.SpecialistRun) []model.SpecialistRun {
	return runtime.WithLostRuns(outputs, runs)
}
func stringifyToolResult(result any) string { return runtime.StringifyToolResult(result) }
