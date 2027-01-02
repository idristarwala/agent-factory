package engine

import (
	"context"
	"log/slog"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/egress"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/observe"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/source"
	"github.com/idristarwala/agent-factory/internal/store"
)

type factoryObserveHost struct{ f *Factory }

func (h factoryObserveHost) Store() *store.Store {
	if h.f == nil {
		return nil
	}
	return h.f.Store
}
func (h factoryObserveHost) Clock() clock.Clock {
	if h.f == nil {
		return nil
	}
	return h.f.Clock
}
func (h factoryObserveHost) Provider() providers.Provider {
	if h.f == nil {
		return nil
	}
	return h.f.Provider
}
func (h factoryObserveHost) Save(kind, id string, obj any) error { return h.f.save(kind, id, obj) }
func (h factoryObserveHost) SaveCase(c model.Case) error         { return h.f.saveCase(c) }
func (h factoryObserveHost) Event(kind string, body map[string]any) {
	h.f.event(kind, body)
}
func (h factoryObserveHost) Refuse(op, reason string) error { return h.f.refuse(op, reason) }
func (h factoryObserveHost) GetCase(id string) (model.Case, error) {
	return h.f.getCase(id)
}
func (h factoryObserveHost) GetDomain(id string) (model.Domain, error) {
	return h.f.getDomain(id)
}
func (h factoryObserveHost) GetInvestigation(id string) (model.InvestigationRun, error) {
	return h.f.getInvestigation(id)
}
func (h factoryObserveHost) SourceFor(domainID string) source.Source { return h.f.sourceFor(domainID) }
func (h factoryObserveHost) CallContext(caseID string) context.Context {
	return h.f.callContext(caseID)
}
func (h factoryObserveHost) LookupSourceAsOf(ctx context.Context, src source.Source, req source.Request) source.Lookup {
	return h.f.lookupSourceAsOf(ctx, src, req)
}
func (h factoryObserveHost) FilterEvidenceAsOf(ctx context.Context, facts []model.Evidence) []model.Evidence {
	return h.f.filterEvidenceAsOf(ctx, facts)
}
func (h factoryObserveHost) EvidenceProvenance(ids []string) []map[string]any {
	return evidenceProvenance(ids, h.f)
}
func (h factoryObserveHost) EgressPolicy() egress.Policy { return h.f.EgressPolicy() }
func (h factoryObserveHost) AttachAdmitCriteria(c *model.Case, d model.Domain, requested *model.DoneCriteria) error {
	return h.f.attachAdmitCriteria(c, d, requested)
}
func (h factoryObserveHost) PreserveSettledCase(c model.Case) model.Case {
	return h.f.preserveSettledCase(c)
}
func (h factoryObserveHost) GateCaseCompletion(c model.Case) (model.Case, bool, error) {
	return h.f.gateCaseCompletion(c)
}
func (h factoryObserveHost) BeginHumanReview(c model.Case) model.Case {
	return h.f.beginHumanReview(c)
}
func (h factoryObserveHost) ResumeInvestigation(run model.InvestigationRun) {
	req := requestFromRun(run)
	req.Records = append([]map[string]any{}, run.IntakeRecords...)
	if err := h.f.resumeInvestigation(run, req); err != nil {
		slog.Error("queue investigation after intake failed", "investigation_id", run.ID, "err", err)
	}
}

// observe builds the service from the calling factory so a WithTenant copy
// uses that tenant's store.
func (f *Factory) observeSvc() *observe.Service {
	return observe.New(factoryObserveHost{f: f})
}

func (f *Factory) Admit(domainID, itemID string, related []string, kind string) (model.Case, error) {
	return f.AdmitCase(AdmitOptions{DomainID: domainID, ItemID: itemID, Related: related, Kind: kind})
}
func (f *Factory) AdmitCase(in AdmitOptions) (model.Case, error) {
	return f.admitCase(in)
}
func (f *Factory) Observe(caseID string, names []string) (model.Snapshot, error) {
	return f.observe(f.live(caseID), caseID, names, nil)
}
func (f *Factory) ObserveRecords(caseID string, records []InlineEvidence) (model.Snapshot, error) {
	return f.observe(f.live(caseID), caseID, nil, records)
}
func (f *Factory) observe(ctx context.Context, caseID string, names []string, records []InlineEvidence) (model.Snapshot, error) {
	return traced(f, caseID, "case.observe", func(span *obs.Span) (model.Snapshot, error) {
		out, err := f.observeSvc().ObserveCase(obs.Rejoin(ctx, f.callContext(caseID)), caseID, names, records)
		span.Set("agent_factory.evidence.count", len(out.EvidenceIDs))
		return out, err
	})
}
func (f *Factory) MutateSnapshot(snapshotID string, evidenceIDs []string) error {
	return f.observeSvc().MutateSnapshot(snapshotID, evidenceIDs)
}
func (f *Factory) SnapshotFacts(snapshotID string) ([]model.Evidence, error) {
	return f.snapshotFacts(f.baseContext(), snapshotID)
}
func (f *Factory) snapshotFacts(ctx context.Context, snapshotID string) ([]model.Evidence, error) {
	return f.observeSvc().SnapshotFactsCtx(ctx, snapshotID)
}
func (f *Factory) setCondition(c model.Case, cond model.CaseCondition, reason string) (model.Case, error) {
	return f.observeSvc().SetCondition(c, cond, reason)
}
func (f *Factory) Cancel(caseID, reason string) (model.Case, error) {
	return f.observeSvc().Cancel(caseID, reason)
}
func (f *Factory) Reopen(caseID, reason string) (model.Case, error) {
	return traced(f, caseID, "case.reopen", func(span *obs.Span) (model.Case, error) {
		return f.observeSvc().Reopen(caseID, reason)
	})
}
func (f *Factory) ContradictWithEvidence(caseID, reason string) (model.Case, error) {
	return f.observeSvc().ContradictWithEvidence(caseID, reason)
}
func (f *Factory) caseImages(c model.Case) []model.ImageEvidence {
	return f.observeSvc().CaseImages(c)
}
func (f *Factory) AttachCaseImages(caseID string, incoming []model.ImageEvidence) (model.Case, error) {
	return f.observeSvc().AttachCaseImages(caseID, incoming)
}
func (f *Factory) decisionForProposal(proposalID string) (model.Decision, error) {
	return f.observeSvc().DecisionForProposal(proposalID)
}
func (f *Factory) openImages(ctx context.Context, cases []LabeledCase) []LabeledCase {
	return f.observeSvc().OpenImages(ctx, cases)
}
func (f *Factory) intakeBlocksWork(kind, subjectID string) error {
	return f.observeSvc().IntakeBlocksWork(kind, subjectID)
}
func (f *Factory) GetIntake(id string) (model.IntakeRecord, error) {
	return f.observeSvc().GetIntake(id)
}
func (f *Factory) GetSubjectIntake(kind, subjectID string) (*model.IntakeRecord, error) {
	return f.observeSvc().GetSubjectIntake(kind, subjectID)
}
func (f *Factory) ListIntakes(domainID, status string) ([]model.IntakeRecord, error) {
	return f.observeSvc().ListIntakes(domainID, status)
}
func (f *Factory) ConfirmIntake(id string, in IntakeConfirmInput) (model.IntakeRecord, error) {
	return f.observeSvc().ConfirmIntake(id, in)
}
func (f *Factory) startInvestigationIntake(run *model.InvestigationRun, d model.Domain, jobFlag *bool, unattended bool) (bool, error) {
	return f.observeSvc().StartInvestigationIntake(run, d, jobFlag, unattended)
}
func (f *Factory) caseEvidenceMissing(ctx context.Context, c model.Case) (bool, string) {
	return f.observeSvc().CaseEvidenceMissing(ctx, c)
}
func (f *Factory) RunTriage(req TriageRequest) (model.TriageRun, error) {
	return traced(f, "", "triage.run", func(span *obs.Span) (model.TriageRun, error) {
		return f.observeSvc().RunTriage(req)
	})
}
func (f *Factory) GetTriageRun(id string) (model.TriageRun, error) {
	return f.observeSvc().GetTriageRun(id)
}
func (f *Factory) ListTriageRuns(domainID string) ([]model.TriageRun, error) {
	return f.observeSvc().ListTriageRuns(domainID)
}

func withPictures(ctx context.Context) context.Context { return observe.WithPictures(ctx) }
func takeImages(item LabeledCase) (LabeledCase, map[string]bool) {
	return observe.TakeImages(item)
}
func markFailedImages(evidence []InlineEvidence, broken map[string]bool) []InlineEvidence {
	return observe.MarkFailedImages(evidence, broken)
}
func providerImages(list []model.ImageEvidence) []providers.ImagePart {
	return observe.ProviderImages(list)
}

const imageChars = observe.ImageChars
