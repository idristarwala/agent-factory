package engine

import (
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/checks"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
)

// BacktestCheck evaluates a candidate check against historical decided cases.
func (f *Factory) BacktestCheck(domainID string, raw map[string]any) (model.CheckBacktest, error) {
	if strings.TrimSpace(domainID) == "" {
		return model.CheckBacktest{}, f.refuse("Diagnose", "domain_id is required")
	}
	if _, err := f.getDomain(domainID); err != nil {
		return model.CheckBacktest{}, err
	}
	spec, err := checks.Parse(raw)
	if err != nil {
		return model.CheckBacktest{}, f.refuse("Diagnose", "check is invalid: "+err.Error())
	}
	return f.scoreCheckBacktest(domainID, "", spec)
}

// BacktestCheckDraft scores a steward check draft against historical decisions.
func (f *Factory) BacktestCheckDraft(draftID string) (model.CheckBacktest, error) {
	raw, err := f.Store.Get("check_draft", draftID)
	if err != nil {
		return model.CheckBacktest{}, err
	}
	if raw == nil {
		return model.CheckBacktest{}, f.refuse("Diagnose", "unknown check draft")
	}
	draft, err := decode[model.CheckDraft](raw)
	if err != nil {
		return model.CheckBacktest{}, err
	}
	spec, err := checks.Parse(draft.Check)
	if err != nil {
		return model.CheckBacktest{}, f.refuse("Diagnose", "check draft is invalid: "+err.Error())
	}
	report, err := f.scoreCheckBacktest(draft.DomainID, draft.ID, spec)
	if err != nil {
		return model.CheckBacktest{}, err
	}
	draft.Backtest = &report
	if err := f.save("check_draft", draft.ID, draft); err != nil {
		return model.CheckBacktest{}, err
	}
	_ = f.save("check_backtest", report.ID, report)
	f.event("check_backtest", map[string]any{
		"id": report.ID, "check_draft_id": draft.ID, "domain_id": draft.DomainID,
		"false_positive_rate": report.FalsePositiveRate, "precision": report.Precision, "recall": report.Recall,
	})
	return report, nil
}

func (f *Factory) scoreCheckBacktest(domainID, draftID string, spec checks.Spec) (model.CheckBacktest, error) {
	cases, err := f.Store.All("case")
	if err != nil {
		return model.CheckBacktest{}, err
	}
	report := model.CheckBacktest{
		ID: ids.New("cbt"), DomainID: domainID, CheckDraftID: draftID, CheckID: spec.ID, CreatedAt: f.Clock.NowISO(),
		HistoricalCutoffEnforced: false,
		HistoricalCutoffNote:     "check backtests score stored snapshots and decisions; they do not enforce a point-in-time as-of cutoff. Use POST /api/backtests for historical replay.",
	}
	for _, raw := range cases {
		c, err := decode[model.Case](raw)
		if err != nil || c.DomainID != domainID || c.DecisionID == "" || c.ProposalID == "" {
			continue
		}
		decRaw, _ := f.Store.Get("decision", c.DecisionID)
		if decRaw == nil {
			continue
		}
		dec, err := decode[model.Decision](decRaw)
		if err != nil || dec.Reopened {
			continue
		}
		prop, err := f.getProposal(c.ProposalID)
		if err != nil {
			continue
		}
		facts, _ := f.SnapshotFacts(first(prop.SnapshotID, c.SnapshotID))
		result := checks.Evaluate(spec, checkContext(prop, c, facts))
		accepted := historicalAccepted(dec)
		rejected := historicalRejected(dec)
		if !accepted && !rejected {
			continue
		}
		report.Cases++
		if accepted {
			report.Accepted++
		}
		if rejected {
			report.Rejected++
		}
		blocked := result.Finding == "failed"
		flip := model.CheckBacktestFlip{
			CaseID: c.ID, ProposalID: prop.ID, Decision: historicalDecisionLabel(dec),
			Finding: result.Finding, Action: result.Action, Detail: result.Detail,
		}
		switch {
		case result.Finding == "could_not_tell":
			report.CouldNotTell++
		case accepted && blocked:
			report.FalsePositives++
			report.FalsePositiveFlips = append(report.FalsePositiveFlips, flip)
		case accepted && !blocked:
			report.TrueNegatives++
		case rejected && blocked:
			report.TruePositives++
		case rejected && !blocked:
			report.FalseNegatives++
			report.FalseNegativeFlips = append(report.FalseNegativeFlips, flip)
		}
	}
	if report.TruePositives+report.FalsePositives > 0 {
		report.Precision = float64(report.TruePositives) / float64(report.TruePositives+report.FalsePositives)
	}
	if report.TruePositives+report.FalseNegatives > 0 {
		report.Recall = float64(report.TruePositives) / float64(report.TruePositives+report.FalseNegatives)
	}
	if report.Accepted > 0 {
		report.FalsePositiveRate = float64(report.FalsePositives) / float64(report.Accepted)
	}
	if report.Rejected > 0 {
		report.FalseNegativeRate = float64(report.FalseNegatives) / float64(report.Rejected)
	}
	return report, nil
}

func historicalAccepted(dec model.Decision) bool {
	if strings.EqualFold(dec.Verdict, "reject") {
		return false
	}
	return strings.EqualFold(dec.Verdict, "accept") && !fieldCorrectionHarm(dec)
}

func historicalRejected(dec model.Decision) bool {
	return strings.EqualFold(dec.Verdict, "reject") || fieldCorrectionHarm(dec)
}

func historicalDecisionLabel(dec model.Decision) string {
	if historicalRejected(dec) && !strings.EqualFold(dec.Verdict, "reject") {
		return "corrected"
	}
	if dec.Verdict == "" {
		return "unknown"
	}
	return strings.ToLower(dec.Verdict)
}

func (f *Factory) ListCheckBacktests(domainID string) ([]model.CheckBacktest, error) {
	all, err := f.Store.All("check_backtest")
	if err != nil {
		return nil, err
	}
	out := make([]model.CheckBacktest, 0, len(all))
	for _, raw := range all {
		row, err := decode[model.CheckBacktest](raw)
		if err != nil {
			continue
		}
		if domainID != "" && row.DomainID != domainID {
			continue
		}
		out = append(out, row)
	}
	return out, nil
}

func checkBacktestSummary(report model.CheckBacktest) string {
	return fmt.Sprintf("cases=%d fp_rate=%.3f precision=%.3f recall=%.3f", report.Cases, report.FalsePositiveRate, report.Precision, report.Recall)
}
