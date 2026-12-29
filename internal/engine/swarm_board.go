package engine

import (
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/redact"
)

func normalizeSwarmDiscovery(p model.SwarmPolicy) model.SwarmPolicy {
	if p.DiscoveryRounds <= 0 {
		p.DiscoveryRounds = 3
	}
	if p.FindingContextLimit <= 0 {
		p.FindingContextLimit = 8
	}
	if p.CriticStallRounds <= 0 {
		p.CriticStallRounds = 2
	}
	if p.CriticSimilarity <= 0 {
		p.CriticSimilarity = 0.85
	}
	if p.PartitionLeaseTTLSec <= 0 {
		p.PartitionLeaseTTLSec = 30
	}
	if p.ObjectiveMetric == "" {
		p.ObjectiveMetric = "effect_size"
	}
	if p.BusinessObjective == "" {
		p.BusinessObjective = "holdout_metric"
	}
	return p
}

func criticEnabled(p model.SwarmPolicy) bool {
	if p.CriticEnabled == nil {
		return true
	}
	return *p.CriticEnabled
}

// PostInvestigationFinding writes a redacted, tenant-scoped blackboard entry.
func (f *Factory) PostInvestigationFinding(finding model.InvestigationFinding, dryRun bool) (model.InvestigationFinding, error) {
	if strings.TrimSpace(finding.InvestigationID) == "" {
		return finding, f.refuse("Finding", "investigation_id is required")
	}
	run, err := f.getInvestigation(finding.InvestigationID)
	if err != nil {
		return finding, err
	}
	if finding.DomainID == "" {
		finding.DomainID = run.DomainID
	}
	if finding.DomainID != run.DomainID {
		return finding, f.refuse("Finding", "finding domain does not match the investigation")
	}
	if finding.ID == "" {
		finding.ID = ids.New("fnd")
	}
	if finding.Kind == "" {
		finding.Kind = model.FindingKindFinding
	}
	if finding.ExecutionStatus == "" {
		finding.ExecutionStatus = model.ExecutionOK
	}
	finding.Body = redact.Text(finding.Body)
	finding.Hypothesis = redact.Text(finding.Hypothesis)
	finding.TenantID = f.Store.CurrentTenant()
	finding.CreatedAt = f.Clock.NowISO()
	if dryRun {
		return finding, nil
	}
	if err := f.Store.PutFinding(finding); err != nil {
		return finding, err
	}
	f.event("investigation_finding", map[string]any{
		"id": finding.ID, "investigation_id": finding.InvestigationID, "kind": finding.Kind,
		"execution_status": finding.ExecutionStatus, "author_id": finding.AuthorID,
	})
	return finding, nil
}

// ListInvestigationFindings returns the shared investigation blackboard.
func (f *Factory) ListInvestigationFindings(investigationID string) ([]model.InvestigationFinding, error) {
	if _, err := f.getInvestigation(investigationID); err != nil {
		return nil, err
	}
	return f.Store.ListFindings(investigationID)
}

func (f *Factory) findingContext(investigationID, authorID string, round int, limit int, share bool) string {
	if !share {
		return ""
	}
	rows, err := f.Store.ListFindings(investigationID)
	if err != nil || len(rows) == 0 {
		return ""
	}
	if limit <= 0 {
		limit = 8
	}
	var usable []model.InvestigationFinding
	for _, row := range rows {
		if row.ExecutionStatus == model.ExecutionError {
			continue
		}
		if round <= 1 && row.AuthorID == authorID {
			continue
		}
		if round <= 1 && row.Round == 1 && row.AuthorID != authorID {
			// First round stays independent so specialists keep diverse starts.
			continue
		}
		usable = append(usable, row)
	}
	if round <= 1 {
		return ""
	}
	if len(usable) > limit {
		usable = usable[len(usable)-limit:]
	}
	var lines []string
	for _, row := range usable {
		lines = append(lines, fmt.Sprintf("%s %s [%s] %s slice=%v mechanism=%s",
			row.AuthorRole, row.Kind, row.ExecutionStatus, row.Hypothesis, row.Slice, row.Mechanism))
	}
	return redact.Text(strings.Join(lines, "\n"))
}

// ChallengeInvestigationFinding records supporting or contradicting evidence against a finding.
func (f *Factory) ChallengeInvestigationFinding(investigationID, actorID, targetID, kind, body string) (model.InvestigationFinding, error) {
	if kind != model.FindingKindSupport && kind != model.FindingKindChallenge {
		return model.InvestigationFinding{}, f.refuse("Finding", "kind must be support or challenge")
	}
	return f.PostInvestigationFinding(model.InvestigationFinding{
		InvestigationID: investigationID, AuthorID: actorID, AuthorRole: "reviewer",
		Kind: kind, Body: body, TargetFindingID: targetID, ExecutionStatus: model.ExecutionOK,
	}, false)
}
