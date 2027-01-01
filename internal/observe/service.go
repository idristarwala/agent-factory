package observe

import (
	"context"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

// Service runs admit, observe, intake, triage, and case images.
// Host stays on each Service so a tenant copy uses that tenant's store.
type Service struct {
	Host Host
}

// New returns an observe service bound to host.
func New(host Host) *Service {
	return &Service{Host: host}
}

func (s *Service) SetCondition(c model.Case, cond model.CaseCondition, reason string) (model.Case, error) {
	return s.setCondition(c, cond, reason)
}
func (s *Service) CaseImages(c model.Case) []model.ImageEvidence { return s.caseImages(c) }
func (s *Service) DecisionForProposal(proposalID string) (model.Decision, error) {
	return s.decisionForProposal(proposalID)
}
func (s *Service) OpenImages(ctx context.Context, cases []LabeledCase) []LabeledCase {
	return s.openImages(ctx, cases)
}
func (s *Service) IntakeBlocksWork(kind, subjectID string) error {
	return s.intakeBlocksWork(kind, subjectID)
}
func (s *Service) StartInvestigationIntake(run *model.InvestigationRun, d model.Domain, jobFlag *bool, unattended bool) (bool, error) {
	return s.startInvestigationIntake(run, d, jobFlag, unattended)
}
func (s *Service) CaseEvidenceMissing(ctx context.Context, c model.Case) (bool, string) {
	return s.caseEvidenceMissing(ctx, c)
}

// NormalizeTriageCascade validates a declared triage cascade.
func NormalizeTriageCascade(in *model.TriageCascade) (*model.TriageCascade, error) {
	return normalizeTriageCascade(in)
}

// WithPictures shares opened image bytes across one labeled-eval pass.
func WithPictures(ctx context.Context) context.Context { return withPictures(ctx) }

// TakeImages pulls image evidence off a labeled case.
func TakeImages(item LabeledCase) (LabeledCase, map[string]bool) { return takeImages(item) }

// MarkFailedImages records images that could not be opened.
func MarkFailedImages(evidence []InlineEvidence, broken map[string]bool) []InlineEvidence {
	return markFailedImages(evidence, broken)
}

// ProviderImages converts stored case images into provider parts.
func ProviderImages(list []model.ImageEvidence) []providers.ImagePart {
	return providerImages(list)
}
