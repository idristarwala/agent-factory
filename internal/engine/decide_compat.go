package engine

import (
	"database/sql"
	"math/rand"
	"sync"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/decide"
	"github.com/idristarwala/agent-factory/internal/egress"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/store"
)

type factoryDecideHost struct{ f *Factory }

func (h factoryDecideHost) Store() *store.Store {
	if h.f == nil {
		return nil
	}
	return h.f.Store
}
func (h factoryDecideHost) Clock() clock.Clock {
	if h.f == nil {
		return nil
	}
	return h.f.Clock
}
func (h factoryDecideHost) RNG() *rand.Rand { return h.f.RNG }
func (h factoryDecideHost) Checker() map[string]map[string]int {
	return h.f.Checker
}
func (h factoryDecideHost) Mu() *sync.RWMutex { return h.f.mu }
func (h factoryDecideHost) Save(kind, id string, obj any) error {
	return h.f.save(kind, id, obj)
}
func (h factoryDecideHost) SaveCase(c model.Case) error { return h.f.saveCase(c) }
func (h factoryDecideHost) Event(kind string, body map[string]any) {
	h.f.event(kind, body)
}
func (h factoryDecideHost) Refuse(op, reason string) error { return h.f.refuse(op, reason) }
func (h factoryDecideHost) GetCase(id string) (model.Case, error) {
	return h.f.getCase(id)
}
func (h factoryDecideHost) GetCaseTx(tx *sql.Tx, id string) (model.Case, error) {
	return h.f.getCaseTx(tx, id)
}
func (h factoryDecideHost) GetDomain(id string) (model.Domain, error) {
	return h.f.getDomain(id)
}
func (h factoryDecideHost) GetConfig(id string) (model.Configuration, error) {
	return h.f.getConfig(id)
}
func (h factoryDecideHost) GetProposal(id string) (model.Proposal, error) {
	return h.f.getProposal(id)
}
func (h factoryDecideHost) GetProposalTx(tx *sql.Tx, id string) (model.Proposal, error) {
	return h.f.getProposalTx(tx, id)
}
func (h factoryDecideHost) GetPermission(id string) (model.StandingPermission, error) {
	return h.f.getPermission(id)
}
func (h factoryDecideHost) Person(id string) (model.Person, error) { return h.f.person(id) }
func (h factoryDecideHost) ListKind(kind string) ([]map[string]any, error) {
	return h.f.listKind(kind)
}
func (h factoryDecideHost) LoadedDomain(id string) decide.LoadedDomain {
	loaded := h.f.loadedDomain(id)
	hooks := make([]func(payload map[string]any) (map[string]any, error), 0, len(loaded.Hooks))
	for _, hook := range loaded.Hooks {
		hooks = append(hooks, hook)
	}
	return decide.LoadedDomain{ID: loaded.ID, Hooks: hooks}
}
func (h factoryDecideHost) RuntimeDomain(d model.Domain) (model.Domain, error) {
	return h.f.runtimeDomain(d)
}
func (h factoryDecideHost) SetCondition(c model.Case, cond model.CaseCondition, reason string) (model.Case, error) {
	return h.f.setCondition(c, cond, reason)
}
func (h factoryDecideHost) PreserveSettledCase(c model.Case) model.Case {
	return h.f.preserveSettledCase(c)
}
func (h factoryDecideHost) SnapshotFacts(snapshotID string) ([]model.Evidence, error) {
	return h.f.SnapshotFacts(snapshotID)
}
func (h factoryDecideHost) MissingCited(caseID string, cited []string, known map[string]bool) []string {
	return h.f.missingCited(caseID, cited, known)
}
func (h factoryDecideHost) CheckCaseCitations(prop model.Proposal, d model.Domain) (model.CheckFinding, string) {
	return h.f.checkCaseCitations(prop, d)
}
func (h factoryDecideHost) ApplyOfflineRules(rules []map[string]any, facts []model.Evidence, lessons []string, allowed []string) (string, []any) {
	return applyOfflineRules(rules, facts, lessons, allowed)
}
func (h factoryDecideHost) Propose(caseID, configurationID string) (model.Proposal, error) {
	return h.f.Propose(caseID, configurationID)
}
func (h factoryDecideHost) Observe(caseID string, names []string) (model.Snapshot, error) {
	return h.f.Observe(caseID, names)
}
func (h factoryDecideHost) ObserveRecords(caseID string, records []InlineEvidence) (model.Snapshot, error) {
	return h.f.ObserveRecords(caseID, records)
}
func (h factoryDecideHost) AdmitCase(in AdmitOptions) (model.Case, error) {
	return h.f.AdmitCase(in)
}
func (h factoryDecideHost) MatchingPermission(d model.Domain, c model.Case, action string) *model.StandingPermission {
	return h.f.matchingPermission(d, c, action)
}
func (h factoryDecideHost) AssertPermission(perm model.StandingPermission, d model.Domain, c model.Case, action string, amount float64) error {
	return h.f.assertPermission(perm, d, c, action, amount)
}
func (h factoryDecideHost) TraceDecision(caseID string, commit func() (model.Decision, error)) (model.Decision, error) {
	return traced(h.f, caseID, "case.decide", func(span *obs.Span) (model.Decision, error) {
		out, err := commit()
		if err == nil {
			traceDecision(span, out, "")
		}
		return out, err
	})
}
func (h factoryDecideHost) ArbiterReady(d model.Domain) bool { return h.f.ArbiterReady(d) }

// ArbiterReady says whether an arbiter can settle answers in the domain.
func (f *Factory) ArbiterReady(d model.Domain) bool { return f.gov().ArbiterReady(d) }

func (h factoryDecideHost) ArbitrateAnswer(c model.Case, d model.Domain, prop model.Proposal) (model.ArbiterReceipt, error) {
	return h.f.gov().ArbitrateAnswer(h.f.callContext(c.ID), c, d, prop)
}
func (h factoryDecideHost) ColdVerifierBlocksAction(d model.Domain, prop model.Proposal, standing bool) error {
	return h.f.coldVerifierBlocksAction(d, prop, standing)
}
func (h factoryDecideHost) RecordAntiPrecedent(d model.Domain, c model.Case, prop model.Proposal, actorID, rationale string, rejected any) {
	h.f.recordAntiPrecedent(d, c, prop, actorID, rationale, rejected)
}
func (h factoryDecideHost) AttributeMemoryOutcomes(c model.Case, d model.Domain, dec model.Decision, prop model.Proposal) {
	h.f.attributeMemoryOutcomes(c, d, dec, prop)
}
func (h factoryDecideHost) SyncSettledMemory(d model.Domain) error {
	return h.f.syncSettledMemory(d)
}
func (h factoryDecideHost) AttributeDecisionDrift(prop model.Proposal, dec model.Decision) {
	h.f.attributeDecisionDrift(prop, dec)
}
func (h factoryDecideHost) RecordShadowProposalTx(tx *sql.Tx, d model.Domain, c model.Case, prop model.Proposal, dec model.Decision) error {
	return h.f.recordShadowProposalTx(tx, d, c, prop, dec)
}
func (h factoryDecideHost) SpawnDownstream(c model.Case, d model.Domain, prop model.Proposal, dec model.Decision, trigger string) error {
	return h.f.spawnDownstream(c, d, prop, dec, trigger)
}
func (h factoryDecideHost) ProposalSetOwnershipConflict(proposalIDs []string) error {
	return h.f.proposalSetOwnershipConflict(proposalIDs)
}
func (h factoryDecideHost) Explain(subjectID string) map[string]any {
	return h.f.Explain(subjectID)
}
func (h factoryDecideHost) EgressPolicy() egress.Policy { return h.f.EgressPolicy() }

// decide builds the service from the calling factory so a WithTenant copy
// uses that tenant's store.
func (f *Factory) decide() *decide.Service {
	return decide.New(factoryDecideHost{f: f})
}

func (f *Factory) Check(proposalID string, skip map[string]bool) ([]model.CheckResult, error) {
	return traced(f, f.caseOfProposal(proposalID), "case.check", func(span *obs.Span) ([]model.CheckResult, error) {
		out, err := f.decide().Check(proposalID, skip)
		if err == nil {
			traceChecks(span, out)
		}
		return out, err
	})
}
func (f *Factory) MeasureChecker(name string, knownWrong []model.Proposal) map[string]any {
	return f.decide().MeasureChecker(name, knownWrong)
}
func (f *Factory) Decide(proposalID, actorID, verdict, comment, standingID string) (model.Decision, error) {
	return traced(f, f.caseOfProposal(proposalID), "case.decide", func(span *obs.Span) (model.Decision, error) {
		out, err := f.decide().Decide(proposalID, actorID, verdict, comment, standingID)
		if err == nil {
			traceDecision(span, out, standingID)
		}
		return out, err
	})
}
func (f *Factory) DecideFields(proposalID, actorID, verdict, comment, standingID string, fieldDecisions []model.FieldDecision) (model.Decision, error) {
	return traced(f, f.caseOfProposal(proposalID), "case.decide", func(span *obs.Span) (model.Decision, error) {
		out, err := f.decide().DecideFields(proposalID, actorID, verdict, comment, standingID, fieldDecisions)
		if err == nil {
			traceDecision(span, out, standingID)
		}
		return out, err
	})
}
func (f *Factory) DecidePinned(proposalID, actorID, verdict, comment, standingID string, fieldDecisions []model.FieldDecision, pin bool, pinReason string) (model.Decision, error) {
	return traced(f, f.caseOfProposal(proposalID), "case.decide", func(span *obs.Span) (model.Decision, error) {
		out, err := f.decide().DecidePinned(proposalID, actorID, verdict, comment, standingID, fieldDecisions, pin, pinReason)
		if err == nil {
			traceDecision(span, out, standingID)
		}
		return out, err
	})
}
func (f *Factory) beginHumanReview(c model.Case) model.Case {
	return f.decide().BeginHumanReview(c)
}
func (f *Factory) ClaimCase(caseID, actorID, sessionID string) (model.ReviewClaim, error) {
	return f.decide().ClaimCase(caseID, actorID, sessionID)
}
func (f *Factory) RenewClaim(caseID, actorID, sessionID string) (model.ReviewClaim, error) {
	return f.decide().RenewClaim(caseID, actorID, sessionID)
}
func (f *Factory) ReleaseClaim(caseID, actorID string) error {
	return f.decide().ReleaseClaim(caseID, actorID)
}
func (f *Factory) ReviewQueue(actorID, domainID, skill string) ([]model.ReviewQueueItem, error) {
	return f.decide().ReviewQueue(actorID, domainID, skill)
}
func (f *Factory) CalibrationReport(domainID string) (model.CalibrationReport, error) {
	return f.decide().CalibrationReport(domainID)
}
func (f *Factory) TickReviewOps() error { return f.decide().TickReviewOps() }
func (f *Factory) ListPins(domainID string, activeOnly bool) ([]model.DecisionPin, error) {
	return f.decide().ListPins(domainID, activeOnly)
}
func (f *Factory) PinValue(domainID, subjectID, field, actorID, reason string, value any) (model.DecisionPin, error) {
	return f.decide().PinValue(domainID, subjectID, field, actorID, reason, value)
}
func (f *Factory) ReleasePin(pinID, actorID, reason string) (model.DecisionPin, error) {
	return f.decide().ReleasePin(pinID, actorID, reason)
}
func (f *Factory) applyPinHold(prop model.Proposal, c model.Case, d model.Domain) (model.Proposal, error) {
	return f.decide().ApplyPinHold(prop, c, d)
}
func (f *Factory) activePinsForCase(c model.Case) ([]model.DecisionPin, error) {
	return f.decide().ActivePinsForCase(c)
}
func (f *Factory) pinConflictsFor(c model.Case, d model.Domain, answer any, fields []model.FieldProposal) ([]model.PinConflict, error) {
	return f.decide().PinConflictsFor(c, d, answer, fields)
}
func (f *Factory) refusePinOverwrite(c model.Case, d model.Domain, answer any, fields []model.FieldProposal, automated bool) error {
	return f.decide().RefusePinOverwrite(c, d, answer, fields, automated)
}
func (f *Factory) ListProposalSets(domainID string) ([]model.ProposalSet, error) {
	return f.decide().ListProposalSets(domainID)
}
func (f *Factory) ProposalSetView(setID string) (map[string]any, error) {
	return f.decide().ProposalSetView(setID)
}
func (f *Factory) CreateProposalSet(in CreateSetInput) (model.ProposalSet, error) {
	return f.decide().CreateProposalSet(in)
}
func (f *Factory) attachProposalToOpenSet(c model.Case, prop model.Proposal) error {
	return f.decide().AttachProposalToOpenSet(c, prop)
}
func (f *Factory) DecideProposalSet(setID, actorID, verdict, comment string, expectedVersion int) (model.ProposalSet, error) {
	return traced(f, "", "proposal_set.decide", func(span *obs.Span) (model.ProposalSet, error) {
		out, err := f.decide().DecideProposalSet(setID, actorID, verdict, comment, expectedVersion)
		if err == nil {
			span.Set("agent_factory.decision.verdict", verdict)
		}
		return out, err
	})
}
func (f *Factory) attachAdmitCriteria(c *model.Case, d model.Domain, requested *model.DoneCriteria) error {
	return f.decide().AttachAdmitCriteria(c, d, requested)
}
func (f *Factory) EvaluateCaseDone(caseID string) (model.DoneEvaluation, error) {
	return traced(f, caseID, "case.evaluate_done", func(span *obs.Span) (model.DoneEvaluation, error) {
		out, err := f.decide().EvaluateCaseDone(caseID)
		if err == nil {
			traceDone(span, out)
		}
		return out, err
	})
}
func (f *Factory) gateCaseCompletion(c model.Case) (model.Case, bool, error) {
	return f.decide().GateCaseCompletion(c)
}
func (f *Factory) finishInvestigationDone(run model.InvestigationRun) (model.InvestigationRun, error) {
	return f.decide().FinishInvestigationDone(run)
}
func (f *Factory) ListDoneEvaluations(subjectKind, subjectID string) ([]model.DoneEvaluation, error) {
	return f.decide().ListDoneEvaluations(subjectKind, subjectID)
}
func (f *Factory) GetDoneEvaluation(id string) (model.DoneEvaluation, error) {
	return f.decide().GetDoneEvaluation(id)
}

type CreateSetInput = decide.CreateSetInput
type SetMemberInput = decide.SetMemberInput

func domainHasFields(d model.Domain) bool { return decide.DomainHasFields(d) }
func parseFieldProposals(d model.Domain, parsed map[string]any, defaultCited []string) ([]model.FieldProposal, map[string]any, error) {
	return decide.ParseFieldProposals(d, parsed, defaultCited)
}
func (f *Factory) applyOfflineFieldRules(d model.Domain, facts []model.Evidence, lessons []string, input map[string]any) (map[string]any, []model.FieldProposal, []any) {
	return f.decide().ApplyOfflineFieldRules(d, facts, lessons, input)
}
func syncParsedFieldsWithAnswer(d model.Domain, parsed map[string]any, answer any, annotation string) {
	decide.SyncParsedFieldsWithAnswer(d, parsed, answer, annotation)
}
func collectCited(fields []model.FieldProposal, fallback []string) []string {
	return decide.CollectCited(fields, fallback)
}
func fieldAnswerDocs(fields []model.FieldProposal) []map[string]any {
	return decide.FieldAnswerDocs(fields)
}
func proposalVersion(prop model.Proposal) string { return decide.ProposalVersion(prop) }
func validDecisionVerdict(verdict string) bool   { return decide.ValidDecisionVerdict(verdict) }
func ValidateDoneCriteria(criteria model.DoneCriteria) (model.DoneCriteria, error) {
	return decide.ValidateDoneCriteria(criteria)
}
func mergeFieldEffect(current, effect any) any { return decide.MergeFieldEffect(current, effect) }
func answersEqual(a, b any) bool               { return decide.AnswersEqual(a, b) }
func asStructuredMap(v any) (map[string]any, bool) {
	return decide.AsStructuredMap(v)
}
func fieldDocMaps(raw any) []map[string]any { return decide.FieldDocMaps(raw) }
