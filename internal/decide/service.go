package decide

import "github.com/idristarwala/agent-factory/internal/model"

// Service runs checks, decisions, review queues, pins, proposal sets, and done criteria.
// Host stays on each Service so a tenant copy uses that tenant's store.
type Service struct {
	Host Host
}

// New returns a decide service bound to host.
func New(host Host) *Service {
	return &Service{Host: host}
}

func (s *Service) BeginHumanReview(c model.Case) model.Case { return s.beginHumanReview(c) }
func (s *Service) AttachAdmitCriteria(c *model.Case, d model.Domain, requested *model.DoneCriteria) error {
	return s.attachAdmitCriteria(c, d, requested)
}
func (s *Service) GateCaseCompletion(c model.Case) (model.Case, bool, error) {
	return s.gateCaseCompletion(c)
}
func (s *Service) ApplyPinHold(prop model.Proposal, c model.Case, d model.Domain) (model.Proposal, error) {
	return s.applyPinHold(prop, c, d)
}
func (s *Service) AttachProposalToOpenSet(c model.Case, prop model.Proposal) error {
	return s.attachProposalToOpenSet(c, prop)
}
func (s *Service) ActivePinsForCase(c model.Case) ([]model.DecisionPin, error) {
	return s.activePinsForCase(c)
}
func (s *Service) PinConflictsFor(c model.Case, d model.Domain, answer any, fields []model.FieldProposal) ([]model.PinConflict, error) {
	return s.pinConflictsFor(c, d, answer, fields)
}
func (s *Service) RefusePinOverwrite(c model.Case, d model.Domain, answer any, fields []model.FieldProposal, automated bool) error {
	return s.refusePinOverwrite(c, d, answer, fields, automated)
}
func (s *Service) FinishInvestigationDone(run model.InvestigationRun) (model.InvestigationRun, error) {
	return s.finishInvestigationDone(run)
}

// DomainHasFields reports whether a domain uses structured answer fields.
func DomainHasFields(d model.Domain) bool { return domainHasFields(d) }

// ParseFieldProposals reads structured fields from a model reply.
func ParseFieldProposals(d model.Domain, parsed map[string]any, defaultCited []string) ([]model.FieldProposal, map[string]any, error) {
	return parseFieldProposals(d, parsed, defaultCited)
}

// ApplyOfflineFieldRules fills structured fields from offline rules.
func (s *Service) ApplyOfflineFieldRules(d model.Domain, facts []model.Evidence, lessons []string, input map[string]any) (map[string]any, []model.FieldProposal, []any) {
	return s.applyOfflineFieldRules(d, facts, lessons, input)
}

// SyncParsedFieldsWithAnswer copies a parsed answer onto structured fields.
func SyncParsedFieldsWithAnswer(d model.Domain, parsed map[string]any, answer any, annotation string) {
	syncParsedFieldsWithAnswer(d, parsed, answer, annotation)
}

// CollectCited gathers cited evidence ids from structured fields.
func CollectCited(fields []model.FieldProposal, fallback []string) []string {
	return collectCited(fields, fallback)
}

// FieldAnswerDocs turns structured fields into proposal documents.
func FieldAnswerDocs(fields []model.FieldProposal) []map[string]any {
	return fieldAnswerDocs(fields)
}

// ProposalVersion is the pin/set version token for a proposal.
func ProposalVersion(prop model.Proposal) string { return proposalVersion(prop) }

// ValidDecisionVerdict reports whether a verdict is accept or reject.
func ValidDecisionVerdict(verdict string) bool { return validDecisionVerdict(verdict) }

func MergeFieldEffect(current, effect any) any { return mergeFieldEffect(current, effect) }
func AnswersEqual(a, b any) bool               { return answersEqual(a, b) }
func AsStructuredMap(v any) (map[string]any, bool) {
	return asStructuredMap(v)
}
func FieldDocMaps(raw any) []map[string]any { return fieldDocMaps(raw) }
func FieldMapFromProposal(prop model.Proposal) map[string]any {
	return fieldMapFromProposal(prop)
}
