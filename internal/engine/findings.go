package engine

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/redact"
)

const (
	maxFindingEvidence = 50
	maxFindingText     = 4000
	maxFindingPayload  = 64 << 10
)

// FindingInput is the external submission payload.
type FindingInput struct {
	DomainID         string                  `json:"domain_id"`
	Statement        string                  `json:"statement"`
	Slice            string                  `json:"slice"`
	Mechanism        string                  `json:"mechanism"`
	TimeRange        map[string]any          `json:"time_range"`
	SuggestedEffect  map[string]any          `json:"suggested_effect"`
	DatasetRef       string                  `json:"dataset_ref"`
	Supporting       []model.FindingEvidence `json:"supporting"`
	Contradicting    []model.FindingEvidence `json:"contradicting"`
	Statistics       model.FindingStatistics `json:"statistics"`
	DiscoveryRunID   string                  `json:"discovery_run_id"`
	DiscoveryCaseIDs []string                `json:"discovery_case_ids"`
	Baseline         map[string][]float64    `json:"baseline"`
	Candidate        map[string][]float64    `json:"candidate"`
	Activate         bool                    `json:"activate"`
	Verified         bool                    `json:"verified"`
	IdempotencyKey   string                  `json:"idempotency_key"`
	TenantID         string                  `json:"tenant_id"`
}

// SubmitFinding stores an untrusted candidate and runs the standard statistical checks.
func (f *Factory) SubmitFinding(actorID string, in FindingInput) (model.FindingSubmission, error) {
	if strings.TrimSpace(in.DomainID) == "" {
		return model.FindingSubmission{}, f.refuse("Finding", "domain_id is required")
	}
	if strings.TrimSpace(in.Statement) == "" {
		return model.FindingSubmission{}, f.refuse("Finding", "statement is required")
	}
	if in.Activate || in.Verified || in.Statistics.Verified {
		return model.FindingSubmission{}, f.refuse("Finding", "submitted findings cannot self-activate or mark their own statistics as verified")
	}
	if _, err := f.getDomain(in.DomainID); err != nil {
		return model.FindingSubmission{}, err
	}
	if len(in.Supporting) == 0 && strings.TrimSpace(in.DatasetRef) == "" {
		return model.FindingSubmission{}, f.refuse("Finding", "evidence is required: provide a dataset reference or supporting records")
	}
	if len(in.Supporting)+len(in.Contradicting) > maxFindingEvidence {
		return model.FindingSubmission{}, f.refuse("Finding", "evidence exceeds the payload limit")
	}
	if len(in.Statement) > maxFindingText || len(in.Mechanism) > maxFindingText {
		return model.FindingSubmission{}, f.refuse("Finding", "finding text exceeds the payload limit")
	}
	raw, _ := json.Marshal(in)
	if len(raw) > maxFindingPayload {
		return model.FindingSubmission{}, f.refuse("Finding", "finding payload exceeds the size limit")
	}
	if err := f.checkFindingEvidenceTenant(in); err != nil {
		return model.FindingSubmission{}, err
	}

	tenant := f.Store.CurrentTenant()
	idem := strings.TrimSpace(in.IdempotencyKey)
	if idem != "" {
		key := findingIdempotencyKey(tenant, in.DomainID, idem)
		if existing, err := f.Store.Lookup(key); err != nil {
			return model.FindingSubmission{}, err
		} else if existing != nil {
			id, _ := existing["id"].(string)
			if id != "" {
				return f.GetFinding(id)
			}
		}
	}

	now := f.Clock.NowISO()
	finding := model.FindingSubmission{
		ID: ids.New("fnd"), DomainID: in.DomainID, TenantID: tenant,
		Statement: learning.ScrubPersonal(redact.Text(strings.TrimSpace(in.Statement))),
		Slice:     redact.Text(strings.TrimSpace(in.Slice)),
		Mechanism: learning.ScrubPersonal(redact.Text(strings.TrimSpace(in.Mechanism))),
		TimeRange: redactMap(in.TimeRange), SuggestedEffect: redactMap(in.SuggestedEffect),
		DatasetRef: redact.Text(strings.TrimSpace(in.DatasetRef)),
		Supporting: redactEvidence(in.Supporting), Contradicting: redactEvidence(in.Contradicting),
		ClaimedStatistics: in.Statistics, Status: model.FindingValidating,
		ValidationStatus: "pending", UntrustedSource: true, External: true,
		Provenance: "external", SubmittedBy: actorID, IdempotencyKey: idem,
		DiscoveryRunID: in.DiscoveryRunID, CreatedAt: now, UpdatedAt: now,
	}
	finding.ClaimedStatistics.Verified = false
	finding.ClaimedStatistics.ClaimedByUser = true
	if err := f.save("finding", finding.ID, finding); err != nil {
		return finding, err
	}
	f.event("finding_submitted", map[string]any{"id": finding.ID, "domain_id": finding.DomainID, "actor_id": actorID, "untrusted": true})
	_ = f.appendPatternAudit(finding.ID, finding.ID, "submit", actorID, "external finding submitted", "")

	validated, err := f.ValidatePattern(in.DomainID, finding.Statement, finding.Slice, in.DiscoveryRunID, in.DiscoveryCaseIDs, in.Baseline, in.Candidate)
	if err != nil {
		finding.Status = model.FindingFailed
		finding.ValidationStatus = "failed"
		finding.UpdatedAt = f.Clock.NowISO()
		_ = f.save("finding", finding.ID, finding)
		return finding, err
	}
	finding.PatternID = validated.ID
	finding.VerifiedStatistics = map[string]any{
		"raw_p": validated.RawP, "adjusted_p": validated.AdjustedP, "correction": validated.Correction,
		"hypothesis_count": validated.HypothesisCount, "holdout": validated.Holdout, "match": validated.Match,
		"harm": validated.Harm, "verdict": validated.Verdict, "reason": validated.Reason, "verified": true,
	}
	finding.ValidationStatus = validated.Verdict
	finding.Confidence = 1 - validated.AdjustedP
	if finding.Confidence < 0 {
		finding.Confidence = 0
	}
	switch validated.Verdict {
	case "supports":
		gate, gateErr := f.RunReplicationGate(in.DomainID, "finding", finding.ID, 1, true)
		finding.VerifiedStatistics["replication"] = gate
		if gateErr != nil || !gate.Passed {
			finding.Status = model.FindingFailed
			finding.ValidationStatus = "failed"
			finding.VerifiedStatistics["reason"] = replicationRefuseReason(gate)
		} else {
			finding.Status = model.FindingValidated
		}
	case "failed":
		finding.Status = model.FindingFailed
	default:
		finding.Status = model.FindingSubmitted
	}
	finding.UpdatedAt = f.Clock.NowISO()
	if err := f.save("finding", finding.ID, finding); err != nil {
		return finding, err
	}
	if idem != "" {
		_, _ = f.Store.Remember(findingIdempotencyKey(tenant, in.DomainID, idem), map[string]any{"id": finding.ID})
	}
	f.event("finding_validated", map[string]any{"id": finding.ID, "pattern_id": finding.PatternID, "verdict": validated.Verdict})
	return finding, nil
}

func (f *Factory) GetFinding(id string) (model.FindingSubmission, error) {
	raw, err := f.Store.Get("finding", id)
	if err != nil {
		return model.FindingSubmission{}, err
	}
	if raw == nil {
		return model.FindingSubmission{}, f.refuse("Finding", "unknown finding")
	}
	return decode[model.FindingSubmission](raw)
}

func (f *Factory) ListFindings(domainID, status string) ([]model.FindingSubmission, error) {
	rows, err := f.Store.All("finding")
	if err != nil {
		return nil, err
	}
	out := make([]model.FindingSubmission, 0, len(rows))
	for _, raw := range rows {
		item, err := decode[model.FindingSubmission](raw)
		if err != nil {
			continue
		}
		if domainID != "" && item.DomainID != domainID {
			continue
		}
		if status != "" && item.Status != status {
			continue
		}
		out = append(out, item)
	}
	return out, nil
}

func (f *Factory) checkFindingEvidenceTenant(in FindingInput) error {
	refs := append([]model.FindingEvidence{}, in.Supporting...)
	refs = append(refs, in.Contradicting...)
	for _, item := range refs {
		id := strings.TrimSpace(first(item.CaseID, item.Ref))
		if id == "" {
			continue
		}
		if raw, _ := f.Store.Get("case", id); raw != nil {
			continue
		}
		if raw, _ := f.Store.Get("dataset_snapshot", id); raw != nil {
			continue
		}
		if raw, _ := f.Store.Get("investigation_run", id); raw != nil {
			continue
		}
		if looksInternalRecordID(id) {
			return f.refuse("Finding", "cross-tenant or unknown evidence reference "+id)
		}
	}
	if ref := strings.TrimSpace(in.DatasetRef); ref != "" {
		if raw, _ := f.Store.Get("dataset_snapshot", ref); raw != nil {
			return nil
		}
		if raw, _ := f.Store.Get("investigation_run", ref); raw != nil {
			return nil
		}
		if raw, _ := f.Store.Get("case", ref); raw != nil {
			return nil
		}
		// Dataset references that are opaque external names are allowed when
		// supporting evidence is also present; a bare unknown id is refused
		// only when it looks like an internal record id.
		if looksInternalRecordID(ref) {
			return f.refuse("Finding", "cross-tenant or unknown evidence reference "+ref)
		}
	}
	return nil
}

func looksInternalRecordID(id string) bool {
	for _, prefix := range []string{"case_", "dsnap_", "inv_", "drv_", "pat_", "fnd_", "les_", "snap_"} {
		if strings.HasPrefix(id, prefix) {
			return true
		}
	}
	return false
}

func findingIdempotencyKey(tenant, domainID, key string) string {
	return fmt.Sprintf("finding:%s:%s:%s", tenant, domainID, key)
}

func redactEvidence(in []model.FindingEvidence) []model.FindingEvidence {
	out := make([]model.FindingEvidence, 0, len(in))
	for _, item := range in {
		item.Note = learning.ScrubPersonal(redact.Text(item.Note))
		item.Ref = redact.Text(item.Ref)
		item.Payload = redactMap(item.Payload)
		out = append(out, item)
	}
	return out
}

func redactMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	safe, _ := redact.Value(in).(map[string]any)
	if safe == nil {
		return map[string]any{}
	}
	return safe
}
