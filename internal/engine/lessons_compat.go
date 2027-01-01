package engine

import (
	"context"
	stdctx "context"
	"database/sql"
	"sync"

	"github.com/idristarwala/agent-factory/internal/governance"

	"github.com/idristarwala/agent-factory/internal/checks"
	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/discovery"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/lessons"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/source"
	"github.com/idristarwala/agent-factory/internal/store"
	"github.com/idristarwala/agent-factory/internal/target"
)

type AssessOptions = lessons.AssessOptions
type OutcomeInput = lessons.OutcomeInput
type ReplicationRequest = lessons.ReplicationRequest
type replicationEvidence = lessons.ReplicationEvidence
type driftSubjectSet = lessons.DriftSubjectSet
type replayReport = lessons.ReplayReport
type replayCheckpoint = lessons.ReplayCheckpoint
type DriftSubjectSet = lessons.DriftSubjectSet
type ReplayReport = lessons.ReplayReport
type ReplayCheckpoint = lessons.ReplayCheckpoint
type ReplicationEvidence = lessons.ReplicationEvidence
type ruleReading = lessons.RuleReading

type factoryLessonsHost struct{ f *Factory }

func (h factoryLessonsHost) Store() *store.Store {
	if h.f == nil {
		return nil
	}
	return h.f.Store
}
func (h factoryLessonsHost) Clock() clock.Clock {
	if h.f == nil {
		return nil
	}
	return h.f.Clock
}
func (h factoryLessonsHost) RuleMu() *sync.Mutex   { return h.f.ruleMu }
func (h factoryLessonsHost) Lock()                 { h.f.mu.Lock() }
func (h factoryLessonsHost) Unlock()               { h.f.mu.Unlock() }
func (h factoryLessonsHost) RLock()                { h.f.mu.RLock() }
func (h factoryLessonsHost) RUnlock()              { h.f.mu.RUnlock() }
func (h factoryLessonsHost) DesignMu() *sync.Mutex { return h.f.designMu }
func (h factoryLessonsHost) ReplicationScorer() func(lessons.ReplicationRequest) model.ReplicationRun {
	if h.f.ReplicationScorer == nil {
		return nil
	}
	return func(req lessons.ReplicationRequest) model.ReplicationRun {
		return h.f.ReplicationScorer(req)
	}
}
func (h factoryLessonsHost) WithPictures(ctx context.Context) context.Context {
	return withPictures(ctx)
}
func (h factoryLessonsHost) NewBudgetGuard(limit float64) lessons.BudgetGuard {
	return NewBudgetGuard(limit)
}
func (h factoryLessonsHost) Families() map[string]string { return h.f.Families }
func (h factoryLessonsHost) FinalIDs() map[string]bool   { return h.f.FinalIDs }
func (h factoryLessonsHost) AssessUse() map[string]int   { return h.f.AssessUse }

func (h factoryLessonsHost) ApplyHoldout(lesson model.Lesson, kept []string, opts lessons.AssessOptions) ([]string, map[string]any, error) {
	return h.f.applyHoldout(lesson, kept, opts)
}
func (h factoryLessonsHost) ListPatternReviews(domainID, status, since string, minConfidence float64) ([]lessons.PatternReviewView, error) {
	views, err := h.f.ListPatternReviews(domainID, status, since, minConfidence)
	if err != nil {
		return nil, err
	}
	out := make([]lessons.PatternReviewView, 0, len(views))
	for _, view := range views {
		out = append(out, lessons.PatternReviewView{ID: view.ID, LessonID: view.LessonID, Statement: view.Statement, Slice: view.Slice, Status: view.Status, Untrusted: view.Untrusted})
	}
	return out, nil
}
func (h factoryLessonsHost) ReplicateDiscoveryHoldout(plan discovery.DiscoveryQueryPlan, cand discovery.Pattern, holdout []map[string]any, d model.Domain, req lessons.InvestigationRequest) (bool, discovery.Pattern, error) {
	return h.f.replicateDiscoveryHoldout(plan, cand, holdout, d, InvestigationRequest{GroupBy: req.GroupBy, Measures: req.Measures})
}
func (h factoryLessonsHost) ScoreRules(ctx context.Context, d model.Domain, rules []model.Lesson, cases []LabeledCase) model.SwarmScore {
	return h.f.scoreRules(ctx, d, rules, cases)
}

func (h factoryLessonsHost) ActiveRules(d model.Domain) []model.Lesson {
	return h.f.activeRules(d)
}
func (h factoryLessonsHost) ApplicableLessons(ctx context.Context, cfg model.Configuration, caseID string, facts []model.Evidence) []model.Lesson {
	return h.f.applicableLessons(ctx, cfg, caseID, facts)
}
func (h factoryLessonsHost) ApplyFamilyCorrection(result map[string]any, runID string, extra int) {
	h.f.applyFamilyCorrection(result, runID, extra)
}
func (h factoryLessonsHost) ArbitrateDestructive(ctx context.Context, c model.Case, d model.Domain, proposal destructiveProposal) error {
	return h.f.arbitrateDestructive(ctx, c, d, proposal)
}
func (h factoryLessonsHost) AskOwner(rule model.Lesson) {
	h.f.askOwner(rule)
}
func (h factoryLessonsHost) AttachMatchedControls(d model.Domain, lesson model.Lesson, result map[string]any) {
	h.f.attachMatchedControls(d, lesson, result)
}
func (h factoryLessonsHost) CallContext(caseID string) context.Context {
	return h.f.callContext(caseID)
}
func (h factoryLessonsHost) CanSetRules(actorID string, d model.Domain) bool {
	return h.f.canSetRules(actorID, d)
}
func (h factoryLessonsHost) CaseEvidenceMissing(ctx context.Context, c model.Case) (bool, string) {
	return h.f.caseEvidenceMissing(ctx, c)
}
func (h factoryLessonsHost) CaseImages(c model.Case) []model.ImageEvidence {
	return h.f.caseImages(c)
}
func (h factoryLessonsHost) Check(proposalID string, skip map[string]bool) ([]model.CheckResult, error) {
	return h.f.Check(proposalID, skip)
}
func (h factoryLessonsHost) Complete(d model.Domain, req providers.Request, facts []model.Evidence, lessons []string) (providers.Response, error) {
	return h.f.complete(d, req, facts, lessons)
}
func (h factoryLessonsHost) DecidePinned(proposalID, actorID, verdict, comment, standingID string, fieldDecisions []model.FieldDecision, pin bool, pinReason string) (model.Decision, error) {
	return h.f.DecidePinned(proposalID, actorID, verdict, comment, standingID, fieldDecisions, pin, pinReason)
}
func (h factoryLessonsHost) DomainRules(domainID string) ([]model.Lesson, error) {
	return h.f.domainRules(domainID)
}
func (h factoryLessonsHost) EnsureHoldoutSplit(domainID string) (learning.HoldoutSplit, error) {
	return h.f.EnsureHoldoutSplit(domainID)
}
func (h factoryLessonsHost) EvaluateCaseDone(caseID string) (model.DoneEvaluation, error) {
	return h.f.EvaluateCaseDone(caseID)
}
func (h factoryLessonsHost) Event(kind string, body map[string]any) {
	h.f.event(kind, body)
}
func (h factoryLessonsHost) FindDomain(kind, domainID string) ([]map[string]any, error) {
	return h.f.findDomain(kind, domainID)
}
func (h factoryLessonsHost) FindField(kind, field, value string) ([]map[string]any, error) {
	return h.f.findField(kind, field, value)
}
func (h factoryLessonsHost) GetAction(id string) (model.Action, error) {
	return h.f.getAction(id)
}
func (h factoryLessonsHost) GetCase(id string) (model.Case, error) {
	return h.f.getCase(id)
}
func (h factoryLessonsHost) GetConfig(id string) (model.Configuration, error) {
	return h.f.getConfig(id)
}
func (h factoryLessonsHost) GetDomain(id string) (model.Domain, error) {
	return h.f.getDomain(id)
}
func (h factoryLessonsHost) GetFinding(id string) (model.FindingSubmission, error) {
	return h.f.GetFinding(id)
}
func (h factoryLessonsHost) GetLesson(id string) (model.Lesson, error) {
	return h.f.getLesson(id)
}
func (h factoryLessonsHost) GetPermission(id string) (model.StandingPermission, error) {
	return h.f.getPermission(id)
}
func (h factoryLessonsHost) GetProposal(id string) (model.Proposal, error) {
	return h.f.getProposal(id)
}
func (h factoryLessonsHost) Gov() *governance.Service {
	return h.f.gov()
}
func (h factoryLessonsHost) HarmPolicy(d model.Domain, kind model.LessonKind) learning.HarmPolicy {
	return h.f.harmPolicy(d, kind)
}
func (h factoryLessonsHost) HoldForConflict(lesson, other model.Lesson) (model.Lesson, error) {
	return h.f.holdForConflict(lesson, other)
}
func (h factoryLessonsHost) ImproveSwarm(ctx context.Context, domainID, actorID string) (model.SwarmBuild, error) {
	return h.f.ImproveSwarm(ctx, domainID, actorID)
}
func (h factoryLessonsHost) KeepRead(lesson model.Lesson, known []model.Lesson, report *model.RuleReport) error {
	return h.f.keepRead(lesson, known, report)
}
func (h factoryLessonsHost) LessonApplies(lesson model.Lesson, caseID string, facts []model.Evidence) bool {
	return h.f.lessonApplies(lesson, caseID, facts)
}
func (h factoryLessonsHost) ListDomains() ([]model.Domain, error) {
	return h.f.ListDomains()
}
func (h factoryLessonsHost) ListKind(kind string) ([]map[string]any, error) {
	return h.f.listKind(kind)
}
func (h factoryLessonsHost) LiveWorker() bool {
	return h.f.liveWorker()
}
func (h factoryLessonsHost) LookupSourceAsOf(ctx context.Context, src source.Source, req source.Request) source.Lookup {
	return h.f.lookupSourceAsOf(ctx, src, req)
}
func (h factoryLessonsHost) MarkHypothesis(rec model.HypothesisRecord, status string, rawP, adjP float64, refs []string) error {
	return h.f.markHypothesis(rec, status, rawP, adjP, refs)
}
func (h factoryLessonsHost) NewConfiguration(d model.Domain, parent *model.Configuration, lessons []string) model.Configuration {
	return h.f.newConfiguration(d, parent, lessons)
}
func (h factoryLessonsHost) NewRule(domainID, statement, source string) model.Lesson {
	return h.f.newRule(domainID, statement, source)
}
func (h factoryLessonsHost) Observe(caseID string, names []string) (model.Snapshot, error) {
	return h.f.Observe(caseID, names)
}
func (h factoryLessonsHost) PersistGovernance() {
	h.f.persistGovernance()
}
func (h factoryLessonsHost) Person(id string) (model.Person, error) {
	return h.f.person(id)
}
func (h factoryLessonsHost) ProviderFor(role string) providers.Provider {
	return h.f.ProviderFor(role)
}
func (h factoryLessonsHost) ReadTheWeb(c model.Case) bool {
	return h.f.readTheWeb(c)
}
func (h factoryLessonsHost) RecordAntiPrecedent(d model.Domain, c model.Case, prop model.Proposal, actorID, rationale string, rejected any) {
	h.f.recordAntiPrecedent(d, c, prop, actorID, rationale, rejected)
}
func (h factoryLessonsHost) RecordModelCall(domainID, role string, provider providers.Provider, resp providers.Response) {
	h.f.recordModelCall(domainID, role, provider, resp)
}
func (h factoryLessonsHost) Refuse(op, reason string) error {
	return h.f.refuse(op, reason)
}
func (h factoryLessonsHost) Reopen(caseID, reason string) (model.Case, error) {
	return h.f.Reopen(caseID, reason)
}
func (h factoryLessonsHost) ReplayPatternScores(d model.Domain, ids []string, statement string) (map[string][]float64, map[string][]float64) {
	return h.f.replayPatternScores(d, ids, statement)
}
func (h factoryLessonsHost) RequireDecideAuthority(actorID, op string) error {
	return h.f.requireDecideAuthority(actorID, op)
}
func (h factoryLessonsHost) RequirePolicyActor(actorID, op string) (model.Person, error) {
	return h.f.requirePolicyActor(actorID, op)
}
func (h factoryLessonsHost) RequireRuleAuthority(actorID string, d model.Domain) error {
	return h.f.requireRuleAuthority(actorID, d)
}
func (h factoryLessonsHost) ReserveBudget(domainID string, amount float64) (string, error) {
	return h.f.ReserveBudget(domainID, amount)
}
func (h factoryLessonsHost) RetrieveDecisionMemory(ctx context.Context, c model.Case, d model.Domain, facts []model.Evidence) ([]model.MemoryCitation, []string) {
	return h.f.retrieveDecisionMemory(ctx, c, d, facts)
}
func (h factoryLessonsHost) ReverseDelivery(actionID, actorID, reason string) (model.Action, error) {
	return h.f.reverseDelivery(actionID, actorID, reason)
}
func (h factoryLessonsHost) ReviewRules(ctx context.Context, d model.Domain, failed map[string]bool, recheck bool, report *model.RuleReport) error {
	return h.f.reviewRules(ctx, d, failed, recheck, report)
}
func (h factoryLessonsHost) RuleConflict(lesson model.Lesson, leaving ...string) (model.Lesson, bool) {
	return h.f.ruleConflict(lesson, leaving...)
}
func (h factoryLessonsHost) RuleRef(lesson model.Lesson) model.RuleRef {
	return h.f.ruleRef(lesson)
}
func (h factoryLessonsHost) RuleView(lesson model.Lesson) model.Rule {
	return h.f.ruleView(lesson)
}
func (h factoryLessonsHost) RulesInPlay(d model.Domain) []model.Lesson {
	return h.f.rulesInPlay(d)
}
func (h factoryLessonsHost) Save(kind string, id string, obj any) error {
	return h.f.save(kind, id, obj)
}
func (h factoryLessonsHost) SettleModelCall(d model.Domain, role, reservation string, fallback float64, usage providers.Usage, failed bool) error {
	return h.f.settleModelCall(d, role, reservation, fallback, usage, failed)
}
func (h factoryLessonsHost) SettleRules(conflict map[string]any, winnerID, actorID, reason string) error {
	return h.f.settleRules(conflict, winnerID, actorID, reason)
}
func (h factoryLessonsHost) SettledCases(domainID string, seen []string) ([]LabeledCase, []string, error) {
	return h.f.settledCases(domainID, seen)
}
func (h factoryLessonsHost) SnapshotFacts(snapshotID string) ([]model.Evidence, error) {
	return h.f.SnapshotFacts(snapshotID)
}
func (h factoryLessonsHost) SnapshotFactsCtx(ctx context.Context, snapshotID string) ([]model.Evidence, error) {
	return h.f.snapshotFacts(ctx, snapshotID)
}
func (h factoryLessonsHost) SourceFor(domainID string) source.Source {
	return h.f.sourceFor(domainID)
}
func (h factoryLessonsHost) SwitchOnRule(lesson model.Lesson, actorID string) (model.Lesson, error) {
	return h.f.switchOnRule(lesson, actorID)
}
func (h factoryLessonsHost) TargetFor(name string) target.Target {
	return h.f.targetFor(name)
}
func (h factoryLessonsHost) WithRolePrompt(domainID, role, instructions string) string {
	return h.f.withRolePrompt(domainID, role, instructions)
}

func (f *Factory) lessons() *lessons.Service {
	return lessons.NewWithState(factoryLessonsHost{f: f}, f.sharedLessonsState())
}

func (f *Factory) sharedLessonsState() *lessons.State {
	if f.lessonsMu == nil {
		f.lessonsMu = &sync.Mutex{}
	}
	f.lessonsMu.Lock()
	defer f.lessonsMu.Unlock()
	if f.lessonsState == nil {
		f.lessonsState = lessons.NewState()
	}
	return f.lessonsState
}

func (f *Factory) ActivateLesson(lessonID, actorID string, consented []string) (model.Configuration, error) {
	return f.lessons().ActivateLesson(lessonID, actorID, consented)
}
func (f *Factory) ActivateLessonForce(lessonID, actorID string, consented []string, force bool) (model.Configuration, error) {
	return f.lessons().ActivateLessonForce(lessonID, actorID, consented, force)
}
func (f *Factory) ActivateLessonForceReason(lessonID, actorID string, consented []string, force bool, overrideReason string) (model.Configuration, error) {
	return f.lessons().ActivateLessonForceReason(lessonID, actorID, consented, force, overrideReason)
}
func (f *Factory) AnswerQuestion(questionID, actorID string, choice int) (model.Feedback, error) {
	return f.lessons().AnswerQuestion(questionID, actorID, choice)
}
func (f *Factory) AssessLesson(lessonID string, baseline, candidate, identicalA, identicalB map[string][]float64) (map[string]any, error) {
	return f.lessons().AssessLesson(lessonID, baseline, candidate, identicalA, identicalB)
}
func (f *Factory) AssessLessonHeldOut(lessonID string, baseline, candidate, identicalA, identicalB map[string][]float64, heldOut bool) (map[string]any, error) {
	return f.lessons().AssessLessonHeldOut(lessonID, baseline, candidate, identicalA, identicalB, heldOut)
}
func (f *Factory) AssessLessonWithOptions(lessonID string, baseline, candidate, identicalA, identicalB map[string][]float64, opts AssessOptions) (map[string]any, error) {
	return f.lessons().AssessLessonWithOptions(lessonID, baseline, candidate, identicalA, identicalB, opts)
}
func (f *Factory) BacktestCheck(domainID string, raw map[string]any) (model.CheckBacktest, error) {
	return f.lessons().BacktestCheck(domainID, raw)
}
func (f *Factory) BacktestCheckDraft(draftID string) (model.CheckBacktest, error) {
	return f.lessons().BacktestCheckDraft(draftID)
}
func (f *Factory) CaptureLesson(domainID, statement, authority, origin string, scope map[string]any, kind model.LessonKind) (model.Lesson, error) {
	return f.lessons().CaptureLesson(domainID, statement, authority, origin, scope, kind)
}
func (f *Factory) ClassifyLesson(lessonID, actorID string, kind model.LessonKind) (model.Lesson, error) {
	return f.lessons().ClassifyLesson(lessonID, actorID, kind)
}
func (f *Factory) CloseAllOutcomeLoops() ([]model.OutcomeLoopReport, error) {
	return f.lessons().CloseAllOutcomeLoops()
}
func (f *Factory) CloseOutcomeLoop(domainID string) (model.OutcomeLoopReport, error) {
	return f.lessons().CloseOutcomeLoop(domainID)
}
func (f *Factory) ConfirmCheckDraft(draftID, actorID string) (model.Configuration, error) {
	return f.lessons().ConfirmCheckDraft(draftID, actorID)
}
func (f *Factory) ConfirmFindingTrust(domainID, findingType, actorID string) (model.FindingTypeTrust, error) {
	return f.lessons().ConfirmFindingTrust(domainID, findingType, actorID)
}
func (f *Factory) ConfirmUnderstanding(lessonID, actorID, statement string, scope map[string]any) (model.Lesson, error) {
	return f.lessons().ConfirmUnderstanding(lessonID, actorID, statement, scope)
}
func (f *Factory) Diagnose(domainID string, failed []string) (model.Gap, error) {
	return f.lessons().Diagnose(domainID, failed)
}
func (f *Factory) DraftFromGap(gapID, actorID, draftKind string) (map[string]any, error) {
	return f.lessons().DraftFromGap(gapID, actorID, draftKind)
}
func (f *Factory) EstimateLessonReplay(lessonID string, opts AssessOptions) (map[string]any, error) {
	return f.lessons().EstimateLessonReplay(lessonID, opts)
}
func (f *Factory) EvidenceStillCounts(lessonID, configurationID string) bool {
	return f.lessons().EvidenceStillCounts(lessonID, configurationID)
}
func (f *Factory) ForecastCalibration(domainID string) (model.LiveCalibrationReport, error) {
	return f.lessons().ForecastCalibration(domainID)
}
func (f *Factory) GetReplicationGate(id string) (model.ReplicationGate, error) {
	return f.lessons().GetReplicationGate(id)
}
func (f *Factory) HoldLesson(lessonID, reason string) (model.Lesson, error) {
	return f.lessons().HoldLesson(lessonID, reason)
}
func (f *Factory) Interpret(feedbackID string, context map[string]any) (model.Feedback, error) {
	return f.lessons().Interpret(feedbackID, context)
}
func (f *Factory) LearnRules(ctx context.Context, domainID, actorID string, discover bool) (model.RuleReport, error) {
	return f.lessons().LearnRules(ctx, domainID, actorID, discover)
}
func (f *Factory) LeaveOneOutDrift(domainID string) ([]model.DriftAttribution, error) {
	return f.lessons().LeaveOneOutDrift(domainID)
}
func (f *Factory) ListCheckBacktests(domainID string) ([]model.CheckBacktest, error) {
	return f.lessons().ListCheckBacktests(domainID)
}
func (f *Factory) ListCheckDrafts(domainID string) ([]model.CheckDraft, error) {
	return f.lessons().ListCheckDrafts(domainID)
}
func (f *Factory) ListCircuitBreakers(domainID string) ([]model.CircuitBreakerEvent, error) {
	return f.lessons().ListCircuitBreakers(domainID)
}
func (f *Factory) ListDriftMetrics(domainID string) ([]model.DriftMetric, error) {
	return f.lessons().ListDriftMetrics(domainID)
}
func (f *Factory) ListFindingTypeTrust(domainID string) ([]model.FindingTypeTrust, error) {
	return f.lessons().ListFindingTypeTrust(domainID)
}
func (f *Factory) ListGaps(domainID string) ([]model.Gap, error) {
	return f.lessons().ListGaps(domainID)
}
func (f *Factory) ListOutcomeAudit(domainID string) ([]model.OutcomeAuditEntry, error) {
	return f.lessons().ListOutcomeAudit(domainID)
}
func (f *Factory) ListOutcomes(domainID string) ([]model.LiveOutcome, error) {
	return f.lessons().ListOutcomes(domainID)
}
func (f *Factory) ListOwnerNotifications(domainID string) ([]model.OwnerNotification, error) {
	return f.lessons().ListOwnerNotifications(domainID)
}
func (f *Factory) ListPredictions(domainID string) ([]model.LivePrediction, error) {
	return f.lessons().ListPredictions(domainID)
}
func (f *Factory) ListReplicationGates(subjectKind, subjectID string) ([]model.ReplicationGate, error) {
	return f.lessons().ListReplicationGates(subjectKind, subjectID)
}
func (f *Factory) ListShadowRecords(domainID string) ([]model.ShadowRecord, error) {
	return f.lessons().ListShadowRecords(domainID)
}
func (f *Factory) MineAllDomains(window string) ([]model.Gap, error) {
	return f.lessons().MineAllDomains(window)
}
func (f *Factory) MineGaps(domainID, window string) ([]model.Gap, error) {
	return f.lessons().MineGaps(domainID, window)
}
func (f *Factory) OutcomeAutonomyStatus(domainID string) (model.OutcomeLoopReport, error) {
	return f.lessons().OutcomeAutonomyStatus(domainID)
}
func (f *Factory) PauseLesson(lessonID, actorID string) (map[string]any, error) {
	return f.lessons().PauseLesson(lessonID, actorID)
}
func (f *Factory) PrepareActivation(lessonID, actorID string, kind model.LessonKind) (model.Lesson, error) {
	return f.lessons().PrepareActivation(lessonID, actorID, kind)
}
func (f *Factory) PreviewActivation(lessonID string, settled map[string]any, candidateRuns map[string][]any, baseline, candidate, identicalA, identicalB map[string][]float64) (map[string]any, error) {
	return f.lessons().PreviewActivation(lessonID, settled, candidateRuns, baseline, candidate, identicalA, identicalB)
}
func (f *Factory) PullAllOutcomes() ([]model.LiveOutcome, error) {
	return f.lessons().PullAllOutcomes()
}
func (f *Factory) PullOutcomes(domainID, actorID string) ([]model.LiveOutcome, error) {
	return f.lessons().PullOutcomes(domainID, actorID)
}
func (f *Factory) RecordFeedback(speaker, words string, lookingAt map[string]any, caseID, proposalID string, correction any) (model.Feedback, error) {
	return f.lessons().RecordFeedback(speaker, words, lookingAt, caseID, proposalID, correction)
}
func (f *Factory) RecordFeedbackPin(speaker, words string, lookingAt map[string]any, caseID, proposalID string, correction any, pin bool, pinReason string) (model.Feedback, error) {
	return f.lessons().RecordFeedbackPin(speaker, words, lookingAt, caseID, proposalID, correction, pin, pinReason)
}
func (f *Factory) RecordOutcome(actorID string, in OutcomeInput) (model.LiveOutcome, error) {
	return f.lessons().RecordOutcome(actorID, in)
}
func (f *Factory) RecordOutcomeBatch(actorID string, items []OutcomeInput) ([]model.LiveOutcome, error) {
	return f.lessons().RecordOutcomeBatch(actorID, items)
}
func (f *Factory) RecordShadowOutcome(shadowID, caseID, actorID string, observed any) (model.ShadowRecord, error) {
	return f.lessons().RecordShadowOutcome(shadowID, caseID, actorID, observed)
}
func (f *Factory) ReplayProgressFor(lessonID string) (model.ReplayProgress, error) {
	return f.lessons().ReplayProgressFor(lessonID)
}
func (f *Factory) RequireReplication(domainID, subjectKind, subjectID string, baseline float64, passed bool) (model.ReplicationGate, error) {
	return f.lessons().RequireReplication(domainID, subjectKind, subjectID, baseline, passed)
}
func (f *Factory) RunReplicationGate(domainID, subjectKind, subjectID string, baseline float64, passed bool) (model.ReplicationGate, error) {
	return f.lessons().RunReplicationGate(domainID, subjectKind, subjectID, baseline, passed)
}
func (f *Factory) SetExecutionMode(domainID, actorID, mode string) (model.Domain, error) {
	return f.lessons().SetExecutionMode(domainID, actorID, mode)
}
func (f *Factory) SettleConflict(conflictID, actorID, winner, reason string) (map[string]any, error) {
	return f.lessons().SettleConflict(conflictID, actorID, winner, reason)
}
func (f *Factory) ShadowSummary(domainID string) (map[string]any, error) {
	return f.lessons().ShadowSummary(domainID)
}
func (f *Factory) StartLearning(domainID, actorID string) error {
	return f.lessons().StartLearning(domainID, actorID)
}
func (f *Factory) StartTrial(lessonID string, caseIDs []string) (model.Lesson, error) {
	return f.lessons().StartTrial(lessonID, caseIDs)
}
func (f *Factory) WithdrawLesson(lessonID, actorID string) (map[string]any, error) {
	return f.lessons().WithdrawLesson(lessonID, actorID)
}
func (f *Factory) actionReadyToMeasure(cfg model.OutcomeAutonomyConfig, action model.Action) bool {
	return f.lessons().ActionReadyToMeasure(cfg, action)
}
func (f *Factory) activeLessons() []model.Lesson {
	return f.lessons().ActiveLessons()
}
func (f *Factory) answerFeedback(fb model.Feedback, outcome model.FeedbackOutcome, reason string) (model.Feedback, error) {
	return f.lessons().AnswerFeedback(fb, outcome, reason)
}
func (f *Factory) appendOutcomeAudit(entry model.OutcomeAuditEntry) error {
	return f.lessons().AppendOutcomeAudit(entry)
}
func (f *Factory) applyHumanCorrection(c model.Case, d model.Domain, speaker, words string, correction any, pin bool, pinReason string) error {
	return f.lessons().ApplyHumanCorrection(c, d, speaker, words, correction, pin, pinReason)
}
func (f *Factory) applyImpact(measured model.Lesson, impact model.RuleImpact, report *model.RuleReport) error {
	return f.lessons().ApplyImpact(measured, impact, report)
}
func (f *Factory) applyLessonList(caseID string, facts []model.Evidence, answer any, lessons []model.Lesson) (any, []string) {
	return f.lessons().ApplyLessonList(caseID, facts, answer, lessons)
}
func (f *Factory) applyOutcomeCalibration(d model.Domain, answer any) any {
	return f.lessons().ApplyOutcomeCalibration(d, answer)
}
func (f *Factory) applyOutcomeForecastPolicy(d model.Domain, args map[string]any) map[string]any {
	return f.lessons().ApplyOutcomeForecastPolicy(d, args)
}
func (f *Factory) applyTrustFromScores(d model.Domain, findingType string) (model.FindingTypeTrust, error) {
	return f.lessons().ApplyTrustFromScores(d, findingType)
}
func (f *Factory) arbiterAllowsExpansion(d model.Domain, findingType, from, to string) error {
	return f.lessons().ArbiterAllowsExpansion(d, findingType, from, to)
}
func (f *Factory) askAboutRules(ctx context.Context, d model.Domain, role, purpose string, extra map[string]any, known []model.Lesson) (map[string]any, error) {
	return f.lessons().AskAboutRules(ctx, d, role, purpose, extra, known)
}
func (f *Factory) askFeedbackQuestion(fb model.Feedback, context map[string]any, readings []learning.Reading, q string) (model.Feedback, error) {
	return f.lessons().AskFeedbackQuestion(fb, context, readings, q)
}
func (f *Factory) askForRules(ctx context.Context, d model.Domain, purpose string, extra map[string]any, known []model.Lesson) (map[string]any, error) {
	return f.lessons().AskForRules(ctx, d, purpose, extra, known)
}
func (f *Factory) assessLessonWithOptions(ctx stdctx.Context, lessonID string, baseline, candidate, identicalA, identicalB map[string][]float64, opts AssessOptions) (map[string]any, error) {
	return f.lessons().AssessLessonWithOptionsCtx(ctx, lessonID, baseline, candidate, identicalA, identicalB, opts)
}
func (f *Factory) assessPolicyLesson(ctx stdctx.Context, lesson model.Lesson, d model.Domain, cfg model.Configuration, baseline, candidate map[string][]float64, replay map[string]any, inScope, minCases int) map[string]any {
	return f.lessons().AssessPolicyLesson(ctx, lesson, d, cfg, baseline, candidate, replay, inScope, minCases)
}
func (f *Factory) assessmentFresh(lesson model.Lesson, d model.Domain, cfg model.Configuration) string {
	return f.lessons().AssessmentFresh(lesson, d, cfg)
}
func (f *Factory) attachFindingToAction(d model.Domain, action *model.Action) {
	f.lessons().AttachFindingToAction(d, action)
}
func (f *Factory) attributeCorrectionDrift(originalProposalID string) {
	f.lessons().AttributeCorrectionDrift(originalProposalID)
}
func (f *Factory) attributeDecisionDrift(prop model.Proposal, dec model.Decision) {
	f.lessons().AttributeDecisionDrift(prop, dec)
}
func (f *Factory) attributeShadowDrift(rec model.ShadowRecord) {
	f.lessons().AttributeShadowDrift(rec)
}
func (f *Factory) attributeUndoDrift(action model.Action) {
	f.lessons().AttributeUndoDrift(action)
}
func (f *Factory) awaitRule(fb model.Feedback) model.Feedback {
	return f.lessons().AwaitRule(fb)
}
func (f *Factory) changeDesign(domainID string, change func(*swarmDesign)) (swarmDesign, error) {
	return f.lessons().ChangeDesign(domainID, change)
}
func (f *Factory) closeOutcomeAfterRecord(d model.Domain, in OutcomeInput, out model.LiveOutcome, pred model.LivePrediction, matched bool) {
	f.lessons().CloseOutcomeAfterRecord(d, in, out, pred, matched)
}
func (f *Factory) collectActionOutcomes(d model.Domain) (int, error) {
	return f.lessons().CollectActionOutcomes(d)
}
func (f *Factory) completePreviewReplay(ctx stdctx.Context, lesson model.Lesson, d model.Domain, cfg model.Configuration) error {
	return f.lessons().CompletePreviewReplay(ctx, lesson, d, cfg)
}
func (f *Factory) describeCase(fb model.Feedback, brief map[string]any) {
	f.lessons().DescribeCase(fb, brief)
}
func (f *Factory) discoverRules(ctx context.Context, d model.Domain, design swarmDesign, report *model.RuleReport) error {
	return f.lessons().DiscoverRules(ctx, d, design, report)
}
func (f *Factory) domainCases(domainID string) (swarmDesign, error) {
	return f.lessons().DomainCases(domainID)
}
func (f *Factory) domainFieldNames(domainID string) []string {
	return f.lessons().DomainFieldNames(domainID)
}
func (f *Factory) driftSubjects(prop model.Proposal, c model.Case) DriftSubjectSet {
	return f.lessons().DriftSubjects(prop, c)
}
func (f *Factory) eligibleReplayCases(lesson model.Lesson, opts AssessOptions) ([]model.Case, map[string]any, []map[string]any, error) {
	return f.lessons().EligibleReplayCases(lesson, opts)
}
func (f *Factory) executeShadow(action model.Action, d model.Domain, send map[string]any) (model.Receipt, error) {
	return f.lessons().ExecuteShadow(action, d, send)
}
func (f *Factory) feedOutcomePolicy(d model.Domain) error {
	return f.lessons().FeedOutcomePolicy(d)
}
func (f *Factory) feedbackDomain(fb model.Feedback) string {
	return f.lessons().FeedbackDomain(fb)
}
func (f *Factory) findOutcomeByKey(domainID, key string) (model.LiveOutcome, bool) {
	return f.lessons().FindOutcomeByKey(domainID, key)
}
func (f *Factory) findingTypeBelowVerificationFloor(d model.Domain, findingType string) bool {
	return f.lessons().FindingTypeBelowVerificationFloor(d, findingType)
}
func (f *Factory) findingTypeForAction(d model.Domain, action model.Action) string {
	return f.lessons().FindingTypeForAction(d, action)
}
func (f *Factory) findingTypeForOutcome(d model.Domain, in OutcomeInput, pred model.LivePrediction) string {
	return f.lessons().FindingTypeForOutcome(d, in, pred)
}
func (f *Factory) flagLessonWork(lessonID, reason string) ([]string, []string) {
	return f.lessons().FlagLessonWork(lessonID, reason)
}
func (f *Factory) flagPaused(lessonID, configurationID, flag, reason string) map[string]any {
	return f.lessons().FlagPaused(lessonID, configurationID, flag, reason)
}
func (f *Factory) forecastModelForCase(caseID string) string {
	return f.lessons().ForecastModelForCase(caseID)
}
func (f *Factory) gateOutcomeAutonomyExecute(d model.Domain, action model.Action) error {
	return f.lessons().GateOutcomeAutonomyExecute(d, action)
}
func (f *Factory) getGap(id string) (model.Gap, error) {
	return f.lessons().GetGap(id)
}
func (f *Factory) getOutcome(id string) (model.LiveOutcome, error) {
	return f.lessons().GetOutcome(id)
}
func (f *Factory) groundTruth(c model.Case, opts AssessOptions) (any, bool) {
	return f.lessons().GroundTruth(c, opts)
}
func (f *Factory) heldOutCaseEligible(c model.Case, opts AssessOptions) bool {
	return f.lessons().HeldOutCaseEligible(c, opts)
}
func (f *Factory) installRules(domainID string, rules []model.Lesson) error {
	return f.lessons().InstallRules(domainID, rules)
}
func (f *Factory) interpretReadings(fb model.Feedback, context map[string]any) []learning.Reading {
	return f.lessons().InterpretReadings(fb, context)
}
func (f *Factory) learnInBackground(ctx context.Context) {
	f.lessons().LearnInBackground(ctx)
}
func (f *Factory) learnRules(ctx context.Context, domainID string, discover bool) (model.RuleReport, error) {
	return f.lessons().LearnRulesNow(ctx, domainID, discover)
}
func (f *Factory) leaveOneOutHarm(domainID, kind, subjectID string, subjectSamples []model.DriftSample) float64 {
	return f.lessons().LeaveOneOutHarm(domainID, kind, subjectID, subjectSamples)
}
func (f *Factory) lessonPerson(lesson model.Lesson) string {
	return f.lessons().LessonPerson(lesson)
}
func (f *Factory) listAllOutcomeScores(domainID string) ([]model.OutcomeScore, error) {
	return f.lessons().ListAllOutcomeScores(domainID)
}
func (f *Factory) listOutcomeScores(domainID, findingType string) ([]model.OutcomeScore, error) {
	return f.lessons().ListOutcomeScores(domainID, findingType)
}
func (f *Factory) listOutcomeScoresFiltered(domainID, findingType string, scoredOnly bool) ([]model.OutcomeScore, error) {
	return f.lessons().ListOutcomeScoresFiltered(domainID, findingType, scoredOnly)
}
func (f *Factory) listTrust(domainID string) ([]model.FindingTypeTrust, error) {
	return f.lessons().ListTrust(domainID)
}
func (f *Factory) liveActionsForType(domainID, findingType, excludeActionID string) (int, float64, error) {
	return f.lessons().LiveActionsForType(domainID, findingType, excludeActionID)
}
func (f *Factory) liveActionsForTypeTx(tx *sql.Tx, domainID, findingType, excludeActionID string) (int, float64, error) {
	return f.lessons().LiveActionsForTypeTx(tx, domainID, findingType, excludeActionID)
}
func (f *Factory) loadDesign(domainID string) (swarmDesign, error) {
	return f.lessons().LoadDesign(domainID)
}
func (f *Factory) loadDriftSamples() []model.DriftSample {
	return f.lessons().LoadDriftSamples()
}
func (f *Factory) loadPolicy(d model.Domain) model.OutcomePolicy {
	return f.lessons().LoadPolicy(d)
}
func (f *Factory) loadReplayCheckpoint(lessonID, lessonFP, domainFP, cfgID string) (ReplayCheckpoint, bool) {
	return f.lessons().LoadReplayCheckpoint(lessonID, lessonFP, domainFP, cfgID)
}
func (f *Factory) loadTrust(domainID, findingType string) model.FindingTypeTrust {
	return f.lessons().LoadTrust(domainID, findingType)
}
func (f *Factory) loopSpendInWindow(domainID, excludeActionID string) (float64, error) {
	return f.lessons().LoopSpendInWindow(domainID, excludeActionID)
}
func (f *Factory) loopSpendInWindowTx(tx *sql.Tx, domainID, excludeActionID string) (float64, error) {
	return f.lessons().LoopSpendInWindowTx(tx, domainID, excludeActionID)
}
func (f *Factory) matchPrediction(in OutcomeInput) (model.LivePrediction, bool) {
	return f.lessons().MatchPrediction(in)
}
func (f *Factory) maybeCaptureOutcomeLesson(domainID string) (model.Lesson, error) {
	return f.lessons().MaybeCaptureOutcomeLesson(domainID)
}
func (f *Factory) maybeTripLessonBreaker(domainID, lessonID string) error {
	return f.lessons().MaybeTripLessonBreaker(domainID, lessonID)
}
func (f *Factory) maybeTripPermissionBreaker(domainID, standingID string) error {
	return f.lessons().MaybeTripPermissionBreaker(domainID, standingID)
}
func (f *Factory) measureRule(ctx context.Context, d model.Domain, rule model.Lesson, cases []LabeledCase, runs int, alpha float64) (model.RuleImpact, error) {
	return f.lessons().MeasureRule(ctx, d, rule, cases, runs, alpha)
}
func (f *Factory) notifyLessonConflict(left, right model.Lesson, settlement map[string]any) {
	f.lessons().NotifyLessonConflict(left, right, settlement)
}
func (f *Factory) patternReplicationPassed(base, cand map[string][]float64) (bool, float64, error) {
	return f.lessons().PatternReplicationPassed(base, cand)
}
func (f *Factory) pauseHarmfulOutcomeRules(d model.Domain, score model.OutcomeScore) error {
	return f.lessons().PauseHarmfulOutcomeRules(d, score)
}
func (f *Factory) pauseLessonAs(lessonID, actor, reason string) (map[string]any, error) {
	return f.lessons().PauseLessonAs(lessonID, actor, reason)
}
func (f *Factory) pauseLessonAutomatic(lessonID, reason string) (map[string]any, error) {
	return f.lessons().PauseLessonAutomatic(lessonID, reason)
}
func (f *Factory) peerLessons(candidate model.Lesson) []model.Lesson {
	return f.lessons().PeerLessons(candidate)
}
func (f *Factory) pendingFeedback() ([]model.Feedback, error) {
	return f.lessons().PendingFeedback()
}
func (f *Factory) practiceDomain(d model.Domain) bool {
	return f.lessons().PracticeDomain(d)
}
func (f *Factory) predictionForOutcome(out model.LiveOutcome) (model.LivePrediction, bool) {
	return f.lessons().PredictionForOutcome(out)
}
func (f *Factory) predictionValue(out model.LiveOutcome) any {
	return f.lessons().PredictionValue(out)
}
func (f *Factory) previewActivation(ctx stdctx.Context, lessonID string, settled map[string]any, candidateRuns map[string][]any, baseline, candidate, identicalA, identicalB map[string][]float64) (map[string]any, error) {
	return f.lessons().PreviewActivationCtx(ctx, lessonID, settled, candidateRuns, baseline, candidate, identicalA, identicalB)
}
func (f *Factory) rawPredictionValue(out model.LiveOutcome, pred model.LivePrediction) any {
	return f.lessons().RawPredictionValue(out, pred)
}
func (f *Factory) readRule(ctx context.Context, d model.Domain, extra map[string]any, known []model.Lesson) (ruleReading, error) {
	return f.lessons().ReadRule(ctx, d, extra, known)
}
func (f *Factory) recentDriftSamples(domainID, lessonID, standingID, checkID, ruleID string) []model.DriftSample {
	return f.lessons().RecentDriftSamples(domainID, lessonID, standingID, checkID, ruleID)
}
func (f *Factory) recordActionBaseline(d model.Domain, action *model.Action) {
	f.lessons().RecordActionBaseline(d, action)
}
func (f *Factory) recordCorrectionProposal(c model.Case, d model.Domain, answer any, words string) (model.Proposal, error) {
	return f.lessons().RecordCorrectionProposal(c, d, answer, words)
}
func (f *Factory) recordDriftForProposal(prop model.Proposal, standingID, kind string, harm float64, actionID, unused string) {
	f.lessons().RecordDriftForProposal(prop, standingID, kind, harm, actionID, unused)
}
func (f *Factory) recordDriftSample(domainID, lessonID, standingID, checkID, ruleID, caseID, proposalID, actionID, kind string, harm float64, subjects DriftSubjectSet) {
	f.lessons().RecordDriftSample(domainID, lessonID, standingID, checkID, ruleID, caseID, proposalID, actionID, kind, harm, subjects)
}
func (f *Factory) recordJudge(lesson model.Lesson, result map[string]any, cases int) {
	f.lessons().RecordJudge(lesson, result, cases)
}
func (f *Factory) recordLessonConflict(lesson, other model.Lesson) {
	f.lessons().RecordLessonConflict(lesson, other)
}
func (f *Factory) recordLivePrediction(d model.Domain, c model.Case, prop model.Proposal, raw any) {
	f.lessons().RecordLivePrediction(d, c, prop, raw)
}
func (f *Factory) recordReplicationOnHypothesis(domainID, subjectID string, gate model.ReplicationGate) {
	f.lessons().RecordReplicationOnHypothesis(domainID, subjectID, gate)
}
func (f *Factory) recordShadowDelivery(d model.Domain, action model.Action, payload map[string]any) (model.ShadowRecord, error) {
	return f.lessons().RecordShadowDelivery(d, action, payload)
}
func (f *Factory) recordShadowProposalTx(tx *sql.Tx, d model.Domain, c model.Case, prop model.Proposal, dec model.Decision) error {
	return f.lessons().RecordShadowProposalTx(tx, d, c, prop, dec)
}
func (f *Factory) recoverTruncatedReplay(d model.Domain, req providers.Request, facts []model.Evidence, lessons []string, resp providers.Response) (providers.Response, providers.Usage, error) {
	return f.lessons().RecoverTruncatedReplay(d, req, facts, lessons, resp)
}
func (f *Factory) refreshDriftMetric(domainID, lessonID, standingID string) model.DriftMetric {
	return f.lessons().RefreshDriftMetric(domainID, lessonID, standingID)
}
func (f *Factory) refuseForeignOutcomeLinks(in OutcomeInput) error {
	return f.lessons().RefuseForeignOutcomeLinks(in)
}
func (f *Factory) rememberForecastModel(caseID string, result any) {
	f.lessons().RememberForecastModel(caseID, result)
}
func (f *Factory) rememberReplicationHoldout(subjectID string, evidence ReplicationEvidence) {
	f.lessons().RememberReplicationHoldout(subjectID, evidence)
}
func (f *Factory) replayAnswer(ctx context.Context, c model.Case, d model.Domain, cfg model.Configuration, candidate *model.Lesson) (any, error) {
	return f.lessons().ReplayAnswer(ctx, c, d, cfg, candidate)
}
func (f *Factory) replayAnswerUsage(ctx context.Context, c model.Case, d model.Domain, cfg model.Configuration, candidate *model.Lesson) (any, providers.Usage, error) {
	return f.lessons().ReplayAnswerUsage(ctx, c, d, cfg, candidate)
}
func (f *Factory) replayCallReserve(d model.Domain) float64 {
	return f.lessons().ReplayCallReserve(d)
}
func (f *Factory) replayCaseInScope(ctx context.Context, lesson model.Lesson, c model.Case) bool {
	return f.lessons().ReplayCaseInScope(ctx, lesson, c)
}
func (f *Factory) replayHeldOut(ctx context.Context, lesson model.Lesson, opts AssessOptions) (map[string][]float64, map[string][]float64, map[string]any, ReplayReport, error) {
	return f.lessons().ReplayHeldOut(ctx, lesson, opts)
}
func (f *Factory) replayPaidAnswer(ctx context.Context, d model.Domain, c model.Case, cfg model.Configuration, candidate *model.Lesson, reserve float64) (any, providers.Usage, float64, error) {
	return f.lessons().ReplayPaidAnswer(ctx, d, c, cfg, candidate, reserve)
}
func (f *Factory) replicateSubject(req ReplicationRequest) model.ReplicationRun {
	return f.lessons().ReplicateSubject(req)
}
func (f *Factory) replicationDoneOK(d model.Domain, subjectKind, subjectID string) bool {
	return f.lessons().ReplicationDoneOK(d, subjectKind, subjectID)
}
func (f *Factory) replicationPolicy(d model.Domain) (int, float64, float64) {
	return f.lessons().ReplicationPolicy(d)
}
func (f *Factory) requireMeasurableAction(d model.Domain, action model.Action) error {
	return f.lessons().RequireMeasurableAction(d, action)
}
func (f *Factory) rescoreDetectedPattern(subjectID string) (bool, float64, error) {
	return f.lessons().RescoreDetectedPattern(subjectID)
}
func (f *Factory) rescorePromotedSubject(req ReplicationRequest) (bool, float64, error) {
	return f.lessons().RescorePromotedSubject(req)
}
func (f *Factory) reserveOutcomeAutonomySlotTx(tx *sql.Tx, d model.Domain, action model.Action) error {
	return f.lessons().ReserveOutcomeAutonomySlotTx(tx, d, action)
}
func (f *Factory) rollbackDegradedAction(d model.Domain, score model.OutcomeScore, out model.LiveOutcome) error {
	return f.lessons().RollbackDegradedAction(d, score, out)
}
func (f *Factory) rulesFromFeedback(ctx context.Context, d model.Domain, report *model.RuleReport) error {
	return f.lessons().RulesFromFeedback(ctx, d, report)
}
func (f *Factory) samplesWithoutSubject(domainID, kind, subjectID string) []model.DriftSample {
	return f.lessons().SamplesWithoutSubject(domainID, kind, subjectID)
}
func (f *Factory) saveEvidence(assessed model.Lesson) error {
	return f.lessons().SaveEvidence(assessed)
}
func (f *Factory) saveReplayCheckpoint(lesson model.Lesson, lessonFP, domainFP, cfgID string, baseline, candidate map[string][]float64, replay map[string]any, missing []string, status string, report ReplayReport) {
	f.lessons().SaveReplayCheckpoint(lesson, lessonFP, domainFP, cfgID, baseline, candidate, replay, missing, status, report)
}
func (f *Factory) saveTrust(rec model.FindingTypeTrust) error {
	return f.lessons().SaveTrust(rec)
}
func (f *Factory) scoreCheckBacktest(domainID, draftID string, spec checks.Spec) (model.CheckBacktest, error) {
	return f.lessons().ScoreCheckBacktest(domainID, draftID, spec)
}
func (f *Factory) scoreOutcomeRecord(d model.Domain, in OutcomeInput, out model.LiveOutcome, pred model.LivePrediction, matched bool) (model.OutcomeScore, error) {
	return f.lessons().ScoreOutcomeRecord(d, in, out, pred, matched)
}
func (f *Factory) scorePrediction(d model.Domain, pred model.LivePrediction, actual any, field string) (float64, map[string]any) {
	return f.lessons().ScorePrediction(d, pred, actual, field)
}
func (f *Factory) scoredActionIDs(domainID string) map[string]bool {
	return f.lessons().ScoredActionIDs(domainID)
}
func (f *Factory) shapeTeam(ctx context.Context, domainID string, report *model.RuleReport) error {
	return f.lessons().ShapeTeam(ctx, domainID, report)
}
func (f *Factory) stewardDraft(gap model.Gap, d model.Domain, kind string) (string, map[string]any) {
	return f.lessons().StewardDraft(gap, d, kind)
}
func (f *Factory) stewardLive() bool {
	return f.lessons().StewardLive()
}
func (f *Factory) storedBaselineAnswers(lesson model.Lesson) map[string][]any {
	return f.lessons().StoredBaselineAnswers(lesson)
}
func (f *Factory) surfaceLessonConflicts(lesson model.Lesson) {
	f.lessons().SurfaceLessonConflicts(lesson)
}
func (f *Factory) tellOwner(rule model.Lesson, title, why string) {
	f.lessons().TellOwner(rule, title, why)
}
func (f *Factory) testRules(ctx context.Context, d model.Domain, design swarmDesign, recheck bool, report *model.RuleReport) (bool, error) {
	return f.lessons().TestRules(ctx, d, design, recheck, report)
}
func (f *Factory) unknownReadingField(fb model.Feedback, context map[string]any, readings []learning.Reading) (string, []string) {
	return f.lessons().UnknownReadingField(fb, context, readings)
}
func (f *Factory) unusedFindings(domainID string, known []model.Lesson) ([]map[string]any, map[string]bool, error) {
	return f.lessons().UnusedFindings(domainID, known)
}
func (f *Factory) whyRuleWaits(rule model.Lesson, d model.Domain, impact model.RuleImpact) string {
	return f.lessons().WhyRuleWaits(rule, d, impact)
}

func normalizeOutcomeAutonomy(cfg model.OutcomeAutonomyConfig) model.OutcomeAutonomyConfig {
	return lessons.NormalizeOutcomeAutonomy(cfg)
}
func outcomeAutonomyOn(d model.Domain) bool { return lessons.OutcomeAutonomyOn(d) }
func readOnlyToolTraces(traces []model.ToolTrace) []model.ToolTrace {
	return lessons.ReadOnlyToolTraces(traces)
}
func replicationRefuseReason(gate model.ReplicationGate) string {
	return lessons.ReplicationRefuseReason(gate)
}
func scoreAgainstTruth(d model.Domain, answer, truth any) float64 {
	return lessons.ScoreAgainstTruth(d, answer, truth)
}
func settleLessonOrder(lessonsIn []model.Lesson) []model.Lesson {
	return lessons.SettleLessonOrder(lessonsIn)
}

func applyNonRegressionVerdict(result map[string]any, evaluated, minCases int, policy learning.HarmPolicy, degradedCases []learning.HarmCase) {
	lessons.ApplyNonRegressionVerdict(result, evaluated, minCases, policy, degradedCases)
}
func activationBlockReason(lesson model.Lesson) string { return lessons.ActivationBlockReason(lesson) }
func replicationScoreFromVerdict(verdict string) (float64, bool) {
	return lessons.ReplicationScoreFromVerdict(verdict)
}
func filterRecentDriftSamples(all []model.DriftSample, domainID, lessonID, standingID, checkID, ruleID string) []model.DriftSample {
	return lessons.FilterRecentDriftSamples(all, domainID, lessonID, standingID, checkID, ruleID)
}
