package engine

import (
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/discovery"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
)

func memoryScope(req InvestigationRequest) string {
	if req.CleanMemory {
		return "clean:" + strings.TrimSpace(req.MemoryScope)
	}
	return strings.TrimSpace(req.MemoryScope)
}

func (f *Factory) loadDiscoveryMemory(domainID string, req InvestigationRequest) []discovery.MemoryEntry {
	if f == nil || f.Store == nil || req.CleanMemory {
		return nil
	}
	rows, err := f.Store.ListDiscoveryMemory(domainID, "", memoryScope(req))
	if err != nil {
		return nil
	}
	out := make([]discovery.MemoryEntry, 0, len(rows))
	for _, row := range rows {
		out = append(out, discovery.MemoryEntry{
			ID: row.ID, DomainID: row.DomainID, TenantID: row.TenantID, Kind: row.Kind,
			Fingerprint: row.Fingerprint, Statement: row.Statement, Slice: row.Slice,
			Mechanism: row.Mechanism, Measure: row.Measure, InvestigationID: row.InvestigationID,
			EvidenceHash: row.EvidenceHash, Verified: row.Verified, Source: row.Source, Scope: row.Scope, CreatedAt: row.CreatedAt,
		})
	}
	return out
}

func (f *Factory) bindDiscoveryBudget(d model.Domain, req InvestigationRequest) *discovery.Budget {
	return f.bindDiscoveryBudgetSpent(d, req, 0, 0)
}

func (f *Factory) bindDiscoveryBudgetSpent(d model.Domain, req InvestigationRequest, spentCost float64, spentTokens int) *discovery.Budget {
	if req.Budget != nil {
		req.Budget.SeedSpent(spentCost, spentTokens)
		return req.Budget
	}
	// An explicit max_cost_usd is the hard run cap. When the caller leaves it
	// unset, the domain spending limit still applies through ReserveBudget, and
	// the older partition guard keeps its own default.
	limit := req.MaxCostUSD
	if limit <= 0 {
		limit = 0
	}
	tokens := req.MaxTokens
	if limit <= 0 && tokens <= 0 {
		// The long discovery loop only runs under a limit that is enforced.
		tokens = discovery.DefaultRunTokens
	}
	budget := discovery.NewBudget(limit, tokens, d.UnitCosts)
	budget.SeedSpent(spentCost, spentTokens)
	budget.BindDomainHold(
		func(amount float64) (string, error) {
			if _, err := f.getDomain(d.ID); err != nil {
				// Prove It and other callers can run discovery before a domain
				// row exists. The run cap still applies.
				return "", nil
			}
			return f.ReserveBudget(d.ID, amount)
		},
		func(id string, reserved, actual float64, uncertain bool) {
			if id == "" {
				return
			}
			if !uncertain && actual <= 0 {
				_ = f.Store.ReleaseBudget(id)
				return
			}
			cost := actual
			_ = reserved
			_ = f.Store.SettleBudget(id, &cost)
		},
	)
	return budget
}

func (f *Factory) persistDiscoveryOutcome(d model.Domain, req InvestigationRequest, plan DiscoveryQueryPlan, found []detectedPattern) {
	if f == nil || f.Store == nil {
		return
	}
	now := f.Clock.NowISO()
	for _, trace := range plan.Traces {
		row := model.DiscoveryHypothesisTrace{
			ID: trace.ID, DomainID: d.ID, InvestigationID: first(trace.InvestigationID, req.InvestigationID),
			TenantID: f.Store.CurrentTenant(), Hypothesis: trace.Hypothesis, Mechanism: trace.Mechanism,
			Turn: trace.Turn, Partition: trace.Partition, CostUSD: trace.CostUSD, Tokens: trace.Tokens,
			LatencyMS: trace.LatencyMS, Queries: trace.Queries, Verdict: trace.Verdict, CreatedAt: now,
		}
		if row.ID == "" {
			row.ID = ids.New("dtr")
		}
		row.Measure = trace.Measure
		row.Slice = trace.Slice
		_ = f.Store.PutDiscoveryTrace(row)
	}
	// Discovery-row support is not confirmation. Validated memory is written
	// only after holdout and false-discovery checks.
	if req.CleanMemory {
		return
	}
	scope := memoryScope(req)
	for _, trace := range plan.Traces {
		if trace.Verdict == "supported" {
			continue
		}
		f.rememberDiscovery(d.ID, req, scope, discovery.MemoryFailed, discovery.MemorySourceLLM, trace.Mechanism, first(trace.Measure, plan.Measure), trace.Slice, trace.Hypothesis, false, now)
	}
	_ = found
}

// rememberConfirmedDiscovery writes validated memory only for patterns that
// passed holdout and false-discovery checks. Real rejections are stored as
// failed. Inconclusive checks stay out of failed memory. Trace verdicts are
// updated to match. A later confirmation removes an earlier failed entry for
// the same mechanism, measure, and slice.
func (f *Factory) rememberConfirmedDiscovery(d model.Domain, req InvestigationRequest, verdicts []map[string]any) {
	if f == nil || f.Store == nil || req.CleanMemory {
		return
	}
	now := f.Clock.NowISO()
	scope := memoryScope(req)
	outcome := map[string]string{}
	for _, row := range verdicts {
		mechanism := memoryText(row["mechanism"])
		measure := memoryText(row["measure"])
		slice, _ := row["slice"].(map[string]any)
		status := memoryText(row["validation_status"])
		confirmed, _ := row["confirmed"].(bool)
		key := memoryMatchKey(mechanism, measure, slice)
		statement := mechanism + " " + fmt.Sprint(slice)
		switch {
		case confirmed || status == "confirmed":
			kind := discovery.ClassifyMemoryKind("supported", mechanism, req.Question)
			f.forgetDiscoveryKind(d.ID, scope, discovery.MemoryFailed, mechanism, measure, slice)
			f.rememberDiscovery(d.ID, req, scope, kind, discovery.MemorySourceCode, mechanism, measure, slice, statement, true, now)
			outcome[key] = "confirmed"
		case status == "failed" || status == "holdout_rejected":
			f.forgetDiscoveryKind(d.ID, scope, discovery.MemoryValidated, mechanism, measure, slice)
			f.forgetDiscoveryKind(d.ID, scope, discovery.MemoryQuirk, mechanism, measure, slice)
			f.rememberDiscovery(d.ID, req, scope, discovery.MemoryFailed, discovery.MemorySourceCode, mechanism, measure, slice, statement, true, now)
			outcome[key] = "failed"
		default:
			outcome[key] = "inconclusive"
		}
	}
	if req.InvestigationID == "" {
		return
	}
	traces, err := f.Store.ListDiscoveryTraces(req.InvestigationID)
	if err != nil {
		return
	}
	for _, trace := range traces {
		key := memoryMatchKey(trace.Mechanism, trace.Measure, trace.Slice)
		switch outcome[key] {
		case "confirmed":
			trace.Verdict = "confirmed"
		case "failed":
			if trace.Verdict == "supported" || trace.Verdict == "confirmed" || trace.Verdict == "inconclusive" {
				trace.Verdict = "holdout_rejected"
			}
		case "inconclusive":
			if trace.Verdict == "supported" {
				trace.Verdict = "inconclusive"
			}
		}
		_ = f.Store.PutDiscoveryTrace(trace)
	}
}

func memoryText(v any) string {
	text := strings.TrimSpace(fmt.Sprint(v))
	if text == "<nil>" {
		return ""
	}
	return text
}

func memoryMatchKey(mechanism, measure string, slice map[string]any) string {
	return mechanism + "|" + measure + "|" + fmt.Sprint(slice)
}

func (f *Factory) forgetDiscoveryKind(domainID, scope, kind, mechanism, measure string, slice map[string]any) {
	if f == nil || f.Store == nil {
		return
	}
	_ = f.Store.DeleteDiscoveryMemory(domainID, scope, kind, discovery.MemoryFingerprint(kind, mechanism, measure, slice))
}

func (f *Factory) rememberDiscovery(domainID string, req InvestigationRequest, scope, kind, source, mechanism, measure string, slice map[string]any, statement string, verified bool, now string) {
	entry := discovery.MemoryEntry{
		Kind: kind, Source: source, Mechanism: mechanism, Measure: measure, Slice: slice, Statement: statement, Verified: verified,
	}
	if err := discovery.RefuseUnverifiedMemory(entry); err != nil {
		return
	}
	row := model.DiscoveryMemoryEntry{
		ID: ids.New("dmem"), DomainID: domainID, TenantID: f.Store.CurrentTenant(), Kind: kind,
		Fingerprint: discovery.MemoryFingerprint(kind, mechanism, measure, slice),
		Statement:   statement, Slice: slice, Mechanism: mechanism, Measure: measure,
		InvestigationID: req.InvestigationID, EvidenceHash: discovery.EvidenceHash(statement, slice, mechanism, measure),
		Verified: verified, Source: source, Scope: scope, CreatedAt: now,
	}
	_ = f.Store.PutDiscoveryMemory(row)
}

// ListDiscoveryMemory returns cross-run discovery memory for a domain.
func (f *Factory) ListDiscoveryMemory(domainID, kind, scope string) ([]model.DiscoveryMemoryEntry, error) {
	if _, err := f.getDomain(domainID); err != nil {
		return nil, err
	}
	return f.Store.ListDiscoveryMemory(domainID, kind, scope)
}

// WriteDiscoveryMemory stores a memory row. Agents cannot mark an unverified
// hypothesis as validated or as a known quirk.
func (f *Factory) WriteDiscoveryMemory(entry model.DiscoveryMemoryEntry) (model.DiscoveryMemoryEntry, error) {
	if strings.TrimSpace(entry.DomainID) == "" {
		return entry, f.refuse("DiscoveryMemory", "domain_id is required")
	}
	if _, err := f.getDomain(entry.DomainID); err != nil {
		return entry, err
	}
	if entry.Source == "" {
		if entry.Verified {
			entry.Source = discovery.MemorySourceCode
		} else {
			entry.Source = discovery.MemorySourceLLM
		}
	}
	check := discovery.MemoryEntry{Kind: entry.Kind, Verified: entry.Verified, Source: entry.Source}
	if err := discovery.RefuseUnverifiedMemory(check); err != nil {
		return entry, f.refuse("DiscoveryMemory", err.Error())
	}
	if entry.Kind == discovery.MemoryValidated && !entry.Verified {
		return entry, f.refuse("DiscoveryMemory", "validated discovery memory requires verification")
	}
	if entry.ID == "" {
		entry.ID = ids.New("dmem")
	}
	if entry.Fingerprint == "" {
		entry.Fingerprint = discovery.MemoryFingerprint(entry.Kind, entry.Mechanism, entry.Measure, entry.Slice)
	}
	if entry.EvidenceHash == "" {
		entry.EvidenceHash = discovery.EvidenceHash(entry.Statement, entry.Slice, entry.Mechanism, entry.Measure)
	}
	entry.TenantID = f.Store.CurrentTenant()
	entry.CreatedAt = f.Clock.NowISO()
	if err := f.Store.PutDiscoveryMemory(entry); err != nil {
		return entry, err
	}
	return entry, nil
}

// ListDiscoveryTraces returns per-hypothesis traces for one investigation.
func (f *Factory) ListDiscoveryTraces(investigationID string) ([]model.DiscoveryHypothesisTrace, error) {
	if _, err := f.getInvestigation(investigationID); err != nil {
		return nil, err
	}
	return f.Store.ListDiscoveryTraces(investigationID)
}
