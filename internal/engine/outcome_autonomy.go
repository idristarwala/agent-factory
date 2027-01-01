package engine

import (
	"fmt"
	"sort"
	"strings"

	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
)

const (
	defaultMinScoredOutcomes     = 5
	defaultPromoteScore          = 0.80
	defaultDemoteScore           = 0.50
	defaultDriftWindow           = 5
	defaultDriftDrop             = 0.15
	defaultCanaryBlastRadius     = 1
	defaultExpandedBlastRadius   = 4
	defaultCanaryCostUSD         = 1.0
	defaultExpandedCostUSD       = 10.0
	defaultRollbackDegrade       = 0.10
	defaultCalibrationMinSamples = 5
	defaultVerificationMinScore  = 0.70
	defaultLoopBudgetUSD         = 1.0
	defaultActionCostUSD         = 0.10
)

func normalizeOutcomeAutonomy(cfg model.OutcomeAutonomyConfig) model.OutcomeAutonomyConfig {
	if cfg.MinScoredOutcomes <= 0 {
		cfg.MinScoredOutcomes = defaultMinScoredOutcomes
	}
	if cfg.PromoteScore <= 0 {
		cfg.PromoteScore = defaultPromoteScore
	}
	if cfg.DemoteScore <= 0 {
		cfg.DemoteScore = defaultDemoteScore
	}
	if cfg.DriftWindow <= 0 {
		cfg.DriftWindow = defaultDriftWindow
	}
	if cfg.DriftDrop <= 0 {
		cfg.DriftDrop = defaultDriftDrop
	}
	if cfg.CanaryBlastRadius <= 0 {
		cfg.CanaryBlastRadius = defaultCanaryBlastRadius
	}
	if cfg.ExpandedBlastRadius <= 0 {
		cfg.ExpandedBlastRadius = defaultExpandedBlastRadius
	}
	if cfg.CanaryCostUSD <= 0 {
		cfg.CanaryCostUSD = defaultCanaryCostUSD
	}
	if cfg.ExpandedCostUSD <= 0 {
		cfg.ExpandedCostUSD = defaultExpandedCostUSD
	}
	if cfg.RollbackDegrade <= 0 {
		cfg.RollbackDegrade = defaultRollbackDegrade
	}
	if cfg.CalibrationMinSamples <= 0 {
		cfg.CalibrationMinSamples = defaultCalibrationMinSamples
	}
	if cfg.VerificationMinScore <= 0 {
		cfg.VerificationMinScore = defaultVerificationMinScore
	}
	if cfg.LoopBudgetUSD <= 0 {
		cfg.LoopBudgetUSD = defaultLoopBudgetUSD
	}
	if cfg.ActionCostUSD <= 0 {
		cfg.ActionCostUSD = defaultActionCostUSD
	}
	return cfg
}

func outcomeAutonomyOn(d model.Domain) bool {
	return d.OutcomeAutonomy.Enabled
}

func trustRecordID(domainID, findingType string) string {
	return domainID + ":" + findingType
}

func (f *Factory) appendOutcomeAudit(entry model.OutcomeAuditEntry) error {
	if entry.ID == "" {
		entry.ID = ids.New("aud")
	}
	if entry.CreatedAt == "" {
		entry.CreatedAt = f.Clock.NowISO()
	}
	_, err := f.Store.AppendOutcomeAudit(entry)
	return err
}

func (f *Factory) loadTrust(domainID, findingType string) model.FindingTypeTrust {
	raw, _ := f.Store.Get("finding_type_trust", trustRecordID(domainID, findingType))
	if raw != nil {
		if rec, err := decode[model.FindingTypeTrust](raw); err == nil && rec.ID != "" {
			return rec
		}
	}
	d, _ := f.getDomain(domainID)
	cfg := normalizeOutcomeAutonomy(d.OutcomeAutonomy)
	return model.FindingTypeTrust{
		ID: trustRecordID(domainID, findingType), DomainID: domainID, FindingType: findingType,
		Level: model.TrustLevelCanary, BlastRadiusCap: cfg.CanaryBlastRadius, CostCapUSD: cfg.CanaryCostUSD,
		UpdatedAt: f.Clock.NowISO(),
	}
}

func capsForLevel(cfg model.OutcomeAutonomyConfig, level string) (int, float64) {
	switch level {
	case model.TrustLevelTrusted:
		return cfg.ExpandedBlastRadius, cfg.ExpandedCostUSD
	case model.TrustLevelLimited:
		blast := cfg.CanaryBlastRadius + (cfg.ExpandedBlastRadius-cfg.CanaryBlastRadius)/2
		if blast < cfg.CanaryBlastRadius {
			blast = cfg.CanaryBlastRadius
		}
		cost := cfg.CanaryCostUSD + (cfg.ExpandedCostUSD-cfg.CanaryCostUSD)/2
		return blast, cost
	default:
		return cfg.CanaryBlastRadius, cfg.CanaryCostUSD
	}
}

func (f *Factory) saveTrust(rec model.FindingTypeTrust) error {
	rec.UpdatedAt = f.Clock.NowISO()
	return f.save("finding_type_trust", rec.ID, rec)
}

func (f *Factory) listTrust(domainID string) ([]model.FindingTypeTrust, error) {
	rows, err := f.findDomain("finding_type_trust", domainID)
	if err != nil {
		return nil, err
	}
	out := make([]model.FindingTypeTrust, 0, len(rows))
	for _, raw := range rows {
		item, err := decode[model.FindingTypeTrust](raw)
		if err != nil || item.ID == "" {
			continue
		}
		out = append(out, item)
	}
	return out, nil
}

func (f *Factory) listOutcomeScores(domainID, findingType string) ([]model.OutcomeScore, error) {
	rows, err := f.findDomain("outcome_score", domainID)
	if err != nil {
		return nil, err
	}
	out := make([]model.OutcomeScore, 0, len(rows))
	for _, raw := range rows {
		item, err := decode[model.OutcomeScore](raw)
		if err != nil || item.ID == "" {
			continue
		}
		if findingType != "" && item.FindingType != findingType {
			continue
		}
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Seq != out[j].Seq {
			return out[i].Seq < out[j].Seq
		}
		if out[i].CreatedAt == out[j].CreatedAt {
			return out[i].ID < out[j].ID
		}
		return out[i].CreatedAt < out[j].CreatedAt
	})
	return out, nil
}

func meanScore(scores []model.OutcomeScore) float64 {
	if len(scores) == 0 {
		return 0
	}
	var sum float64
	for _, item := range scores {
		sum += item.Score
	}
	return sum / float64(len(scores))
}

func recentScores(scores []model.OutcomeScore, window int) []model.OutcomeScore {
	if window <= 0 || len(scores) <= window {
		return scores
	}
	return scores[len(scores)-window:]
}

func (f *Factory) findingTypeForOutcome(d model.Domain, in OutcomeInput, pred model.LivePrediction) string {
	if strings.TrimSpace(in.FindingType) != "" {
		return strings.TrimSpace(in.FindingType)
	}
	if in.FindingID != "" {
		if raw, _ := f.Store.Get("finding", in.FindingID); raw != nil {
			if finding, err := decode[model.FindingSubmission](raw); err == nil {
				if finding.Mechanism != "" {
					return finding.Mechanism
				}
				if finding.Slice != "" {
					return "slice:" + finding.Slice
				}
			}
		}
	}
	if pred.TargetField != "" {
		return "forecast:" + pred.TargetField
	}
	if in.ActionID != "" {
		if action, err := f.getAction(in.ActionID); err == nil && action.Target != "" {
			return "action:" + action.Target
		}
	}
	return "forecast"
}

func classifyFindingResult(actual any) string {
	switch v := actual.(type) {
	case bool:
		if v {
			return model.FindingPersisted
		}
		return model.FindingResolved
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "persisted", "anomaly", "open", "true", "yes":
			return model.FindingPersisted
		case "resolved", "normal", "closed", "false", "no":
			return model.FindingResolved
		}
	}
	if n, ok := learning.ParseScoreNumber(actual); ok {
		if n == 0 {
			return model.FindingResolved
		}
		return model.FindingPersisted
	}
	return ""
}

func (f *Factory) scoreOutcomeRecord(d model.Domain, in OutcomeInput, out model.LiveOutcome, pred model.LivePrediction, matched bool) (model.OutcomeScore, error) {
	cfg := normalizeOutcomeAutonomy(d.OutcomeAutonomy)
	findingType := f.findingTypeForOutcome(d, in, pred)
	existing, _ := f.listOutcomeScores(d.ID, "")
	score := model.OutcomeScore{
		ID: ids.New("osc"), DomainID: d.ID, FindingType: findingType, OutcomeID: out.ID,
		PredictionID: pred.ID, FindingID: in.FindingID, ActionID: in.ActionID, CaseID: out.CaseID,
		ModelName: in.ModelName, VerificationIDs: append([]string{}, in.VerificationIDs...),
		Seq: len(existing) + 1, CreatedAt: f.Clock.NowISO(), Metrics: map[string]any{},
	}
	switch {
	case in.ActionID != "" || in.PreMetric != nil || in.PostMetric != nil:
		score.Kind = model.OutcomeKindAction
		pre, post := in.PreMetric, in.PostMetric
		if post == nil {
			if n, ok := learning.ParseScoreNumber(out.Actual); ok {
				post = &n
			}
		}
		score.PreMetric, score.PostMetric = pre, post
		result, held, value := scoreActionMetrics(pre, post, cfg.RollbackDegrade, in.HigherIsBetter)
		score.ActionResult, score.Held, score.Score = result, held, value
	case in.FindingID != "" || (in.FindingType != "" && !strings.HasPrefix(in.FindingType, "forecast")):
		score.Kind = model.OutcomeKindFinding
		result := classifyFindingResult(out.Actual)
		score.FindingResult = result
		claimed := strings.ToLower(strings.TrimSpace(in.FindingClaim))
		if claimed == "" {
			claimed = model.FindingPersisted
		}
		held := result != "" && ((claimed == model.FindingPersisted && result == model.FindingPersisted) || (claimed == model.FindingResolved && result == model.FindingResolved) || (claimed == model.FindingHeld && result == model.FindingPersisted))
		score.Held = held
		if held {
			score.Score = 1
		} else {
			score.Score = 0
			if result == "" {
				score.FindingResult = model.FindingMissed
			}
		}
		if result == model.FindingPersisted || result == model.FindingResolved {
			score.Metrics["observed"] = result
		}
	default:
		score.Kind = model.OutcomeKindForecast
		if matched && out.Score != nil {
			score.Score = *out.Score
		} else if matched && !out.Censored {
			got, metrics := f.scorePrediction(d, pred, out.Actual, out.TargetField)
			score.Score = got
			score.Metrics = metrics
		}
		score.Held = score.Score >= cfg.VerificationMinScore
	}
	if err := f.save("outcome_score", score.ID, score); err != nil {
		return score, err
	}
	_ = f.appendOutcomeAudit(model.OutcomeAuditEntry{
		DomainID: d.ID, Kind: "score", FindingID: score.FindingID, FindingType: score.FindingType,
		VerificationIDs: score.VerificationIDs, ActionID: score.ActionID, OutcomeID: score.OutcomeID, ScoreID: score.ID,
		Detail: map[string]any{"kind": score.Kind, "score": score.Score, "held": score.Held, "finding_result": score.FindingResult, "action_result": score.ActionResult},
	})
	return score, nil
}

func scoreActionMetrics(pre, post *float64, degrade float64, higherIsBetter bool) (string, bool, float64) {
	if pre == nil || post == nil {
		return model.ActionUnchanged, false, 0
	}
	delta := *post - *pre
	if !higherIsBetter {
		delta = *pre - *post
	}
	scale := absFloat(*pre)
	if scale < 1 {
		scale = 1
	}
	rel := delta / scale
	if rel >= degrade {
		return model.ActionImproved, true, 1
	}
	if rel <= -degrade {
		return model.ActionDegraded, false, 0
	}
	return model.ActionUnchanged, true, 0.6
}

func (f *Factory) closeOutcomeAfterRecord(d model.Domain, in OutcomeInput, out model.LiveOutcome, pred model.LivePrediction, matched bool) {
	if !outcomeAutonomyOn(d) || out.Censored || out.Unmatched && in.FindingID == "" && in.ActionID == "" {
		return
	}
	score, err := f.scoreOutcomeRecord(d, in, out, pred, matched)
	if err != nil {
		return
	}
	_, _ = f.applyTrustFromScores(d, score.FindingType)
	if score.Kind == model.OutcomeKindAction && score.ActionResult == model.ActionDegraded && score.ActionID != "" {
		_ = f.rollbackDegradedAction(d, score, out)
	}
	_ = f.feedOutcomePolicy(d)
	_ = f.pauseHarmfulOutcomeRules(d, score)
}

func (f *Factory) applyTrustFromScores(d model.Domain, findingType string) (model.FindingTypeTrust, error) {
	cfg := normalizeOutcomeAutonomy(d.OutcomeAutonomy)
	scores, err := f.listOutcomeScores(d.ID, findingType)
	if err != nil {
		return model.FindingTypeTrust{}, err
	}
	rec := f.loadTrust(d.ID, findingType)
	from := rec.Level
	rec.ScoredOutcomes = len(scores)
	rec.MeanScore = meanScore(scores)
	recent := recentScores(scores, cfg.DriftWindow)
	rec.RecentMean = meanScore(recent)
	want := model.TrustLevelCanary
	switch {
	case rec.ScoredOutcomes >= cfg.MinScoredOutcomes && rec.RecentMean < cfg.DemoteScore:
		want = model.TrustLevelDemoted
	case rec.ScoredOutcomes >= cfg.DriftWindow && rec.MeanScore-rec.RecentMean >= cfg.DriftDrop:
		want = model.TrustLevelDemoted
	case rec.ScoredOutcomes >= cfg.MinScoredOutcomes*2 && rec.MeanScore >= cfg.PromoteScore && rec.RecentMean >= cfg.PromoteScore:
		want = model.TrustLevelTrusted
	case rec.ScoredOutcomes >= cfg.MinScoredOutcomes && rec.MeanScore >= cfg.PromoteScore && rec.RecentMean >= cfg.PromoteScore:
		want = model.TrustLevelLimited
	default:
		if rec.Level == model.TrustLevelDemoted {
			want = model.TrustLevelDemoted
		} else {
			want = model.TrustLevelCanary
		}
	}
	if want != model.TrustLevelDemoted && rec.Level == model.TrustLevelDemoted && rec.RecentMean >= cfg.PromoteScore && rec.ScoredOutcomes >= cfg.MinScoredOutcomes {
		want = model.TrustLevelCanary
	}
	rec.BlastRadiusCap, rec.CostCapUSD = capsForLevel(cfg, want)
	if rec.LiveActions >= rec.BlastRadiusCap || rec.SpentUSD >= rec.CostCapUSD {
		rec.ExpansionHalted = true
		rec.BlastRadiusCap, rec.CostCapUSD = capsForLevel(cfg, rec.Level)
	}
	promote := trustRank(want) > trustRank(from)
	if promote && !agentsDecide(d) {
		rec.PendingLevel = want
		if err := f.saveTrust(rec); err != nil {
			return rec, err
		}
		_ = f.appendOutcomeAudit(model.OutcomeAuditEntry{
			DomainID: d.ID, Kind: "trust_pending", FindingType: findingType, TrustFrom: from, TrustTo: want,
			Detail: map[string]any{"governance_mode": domainGovernanceMode(d), "mean_score": rec.MeanScore, "scored": rec.ScoredOutcomes},
		})
		return rec, nil
	}
	if promote && agentsDecide(d) {
		if err := f.arbiterAllowsExpansion(d, findingType, from, want); err != nil {
			rec.PendingLevel = want
			_ = f.saveTrust(rec)
			_ = f.appendOutcomeAudit(model.OutcomeAuditEntry{
				DomainID: d.ID, Kind: "trust_blocked", FindingType: findingType, TrustFrom: from, TrustTo: want,
				Detail: map[string]any{"reason": err.Error()},
			})
			return rec, err
		}
	}
	rec.Level = want
	rec.PendingLevel = ""
	if err := f.saveTrust(rec); err != nil {
		return rec, err
	}
	if from != want {
		kind := "trust"
		if trustRank(want) < trustRank(from) || want == model.TrustLevelDemoted {
			kind = "demote"
		} else if promote {
			kind = "promote"
		}
		_ = f.appendOutcomeAudit(model.OutcomeAuditEntry{
			DomainID: d.ID, Kind: kind, FindingType: findingType, TrustFrom: from, TrustTo: want,
			Detail: map[string]any{"mean_score": rec.MeanScore, "recent_mean": rec.RecentMean, "scored": rec.ScoredOutcomes, "blast_radius_cap": rec.BlastRadiusCap, "cost_cap_usd": rec.CostCapUSD},
		})
	}
	return rec, nil
}

func trustRank(level string) int {
	switch level {
	case model.TrustLevelTrusted:
		return 3
	case model.TrustLevelLimited:
		return 2
	case model.TrustLevelCanary:
		return 1
	default:
		return 0
	}
}

func (f *Factory) arbiterAllowsExpansion(d model.Domain, findingType, from, to string) error {
	cfg := normalizeTrustLadder(d.TrustLadder)
	if cfg.DestructivePolicy != model.DestructivePolicyArbitrate {
		return nil
	}
	c := model.Case{ID: "outcome-loop-" + d.ID, DomainID: d.ID}
	return f.arbitrateDestructive(f.callContext(c.ID), c, d, destructiveProposal{
		Subject: "expand autonomy for " + findingType + " from " + from + " to " + to,
		Kind:    "autonomy_expansion",
		Target:  findingType,
		Params:  map[string]any{"finding_type": findingType, "from": from, "to": to},
	})
}

// ConfirmFindingTrust applies a pending promotion in hybrid or human-governed mode.
func (f *Factory) ConfirmFindingTrust(domainID, findingType, actorID string) (model.FindingTypeTrust, error) {
	d, err := f.getDomain(domainID)
	if err != nil {
		return model.FindingTypeTrust{}, err
	}
	if !outcomeAutonomyOn(d) {
		return model.FindingTypeTrust{}, f.refuse("OutcomeAutonomy", "outcome autonomy is not enabled")
	}
	if agentsDecide(d) {
		return model.FindingTypeTrust{}, f.refuse("OutcomeAutonomy", "autonomous domains promote finding types without a person")
	}
	person, err := f.person(actorID)
	if err != nil {
		return model.FindingTypeTrust{}, f.refuse("OutcomeAutonomy", "unknown actor")
	}
	if !hasAuthority(person, d, "policy") && !hasAuthority(person, d, "decide") {
		return model.FindingTypeTrust{}, f.refuse("OutcomeAutonomy", "confirming a trust promotion needs policy or decide authority")
	}
	rec := f.loadTrust(domainID, findingType)
	if rec.PendingLevel == "" {
		return rec, f.refuse("OutcomeAutonomy", "no pending trust change")
	}
	from := rec.Level
	rec.Level = rec.PendingLevel
	rec.PendingLevel = ""
	cfg := normalizeOutcomeAutonomy(d.OutcomeAutonomy)
	rec.BlastRadiusCap, rec.CostCapUSD = capsForLevel(cfg, rec.Level)
	if err := f.saveTrust(rec); err != nil {
		return rec, err
	}
	_ = f.appendOutcomeAudit(model.OutcomeAuditEntry{
		DomainID: domainID, Kind: "promote", FindingType: findingType, TrustFrom: from, TrustTo: rec.Level,
		Detail: map[string]any{"actor_id": actorID, "governance_mode": domainGovernanceMode(d)},
	})
	return rec, nil
}

func (f *Factory) liveActionsForType(domainID, findingType string) (int, float64, error) {
	rows, err := f.findDomain("canary_action", domainID)
	if err != nil {
		return 0, 0, err
	}
	n := 0
	var spent float64
	for _, raw := range rows {
		item, err := decode[map[string]any](raw)
		if err != nil {
			continue
		}
		if fmt.Sprint(item["finding_type"]) != findingType {
			continue
		}
		actionID, _ := item["action_id"].(string)
		action, err := f.getAction(actionID)
		if err != nil {
			continue
		}
		if action.State == model.ActionUndone || action.State == model.ActionDidNotHappen {
			continue
		}
		n++
		if cost, ok := learning.ParseScoreNumber(item["cost_usd"]); ok {
			spent += cost
		}
	}
	return n, spent, nil
}

func (f *Factory) gateOutcomeAutonomyExecute(d model.Domain, action model.Action) error {
	if !outcomeAutonomyOn(d) {
		return nil
	}
	cfg := normalizeOutcomeAutonomy(d.OutcomeAutonomy)
	tgt := f.targetFor(action.Target)
	if tgt == nil || !targetSupportsUndo(tgt) {
		_ = f.appendOutcomeAudit(model.OutcomeAuditEntry{
			DomainID: d.ID, Kind: "refuse_no_rollback", ActionID: action.ID,
			Detail: map[string]any{"target": action.Target},
		})
		return f.refuse("Execute", "outcome autonomy executes only actions with a defined rollback")
	}
	findingType := f.findingTypeForAction(d, action)
	trust := f.loadTrust(d.ID, findingType)
	live, spent, err := f.liveActionsForType(d.ID, findingType)
	if err != nil {
		return err
	}
	cost := cfg.ActionCostUSD
	if trust.Level == "" {
		trust.Level = model.TrustLevelCanary
	}
	blast, capCost := capsForLevel(cfg, trust.Level)
	if live+1 > blast {
		trust.ExpansionHalted = true
		trust.LiveActions = live
		_ = f.saveTrust(trust)
		_ = f.appendOutcomeAudit(model.OutcomeAuditEntry{
			DomainID: d.ID, Kind: "cap", FindingType: findingType, ActionID: action.ID, TrustFrom: trust.Level, TrustTo: trust.Level,
			Detail: map[string]any{"reason": "blast_radius", "live": live, "cap": blast},
		})
		return f.refuse("Execute", "blast-radius cap reached for finding type "+findingType)
	}
	if spent+cost > capCost {
		trust.ExpansionHalted = true
		trust.SpentUSD = spent
		_ = f.saveTrust(trust)
		_ = f.appendOutcomeAudit(model.OutcomeAuditEntry{
			DomainID: d.ID, Kind: "cap", FindingType: findingType, ActionID: action.ID, TrustFrom: trust.Level, TrustTo: trust.Level,
			Detail: map[string]any{"reason": "cost", "spent": spent, "cap": capCost},
		})
		return f.refuse("Execute", "cost cap reached for finding type "+findingType)
	}
	return f.save("canary_action", action.ID, map[string]any{
		"id": action.ID, "domain_id": d.ID, "action_id": action.ID, "finding_type": findingType,
		"trust_level": trust.Level, "cost_usd": cost, "canary": trust.Level == model.TrustLevelCanary || trust.Level == model.TrustLevelDemoted,
		"created_at": f.Clock.NowISO(),
	})
}

func (f *Factory) findingTypeForAction(d model.Domain, action model.Action) string {
	if raw, _ := f.Store.Get("canary_action", action.ID); raw != nil {
		if t, _ := raw["finding_type"].(string); t != "" {
			return t
		}
	}
	if action.CaseID != "" {
		preds, _ := f.ListPredictions(d.ID)
		for _, pred := range preds {
			if pred.CaseID == action.CaseID && pred.TargetField != "" {
				return "forecast:" + pred.TargetField
			}
		}
	}
	if action.Target != "" {
		return "action:" + action.Target
	}
	return "action"
}

func (f *Factory) rollbackDegradedAction(d model.Domain, score model.OutcomeScore, out model.LiveOutcome) error {
	action, err := f.getAction(score.ActionID)
	if err != nil {
		return err
	}
	if action.State != model.ActionConfirmed {
		return nil
	}
	rb := model.OutcomeRollback{
		ID: ids.New("orb"), DomainID: d.ID, ActionID: action.ID, OutcomeID: out.ID, ScoreID: score.ID,
		Reason: "post-action metric degraded beyond the configured threshold", CreatedAt: f.Clock.NowISO(),
	}
	undone, undoErr := f.reverseDelivery(action.ID, model.OutcomeLoopActor, rb.Reason)
	switch {
	case undoErr == nil && undone.State == model.ActionUndone:
		rb.Status = model.RollbackSucceeded
		rb.Proof = "automatic rollback restored the prior state"
	case undone.State == model.ActionUnknown:
		rb.Status = model.RollbackUnknown
		rb.Proof = first(undone.UndoReason, "rollback outcome is unknown")
	default:
		rb.Status = model.RollbackFailed
		if undoErr != nil {
			rb.Proof = undoErr.Error()
		} else {
			rb.Proof = "rollback did not apply"
		}
	}
	if err := f.save("outcome_rollback", rb.ID, rb); err != nil {
		return err
	}
	_ = f.appendOutcomeAudit(model.OutcomeAuditEntry{
		DomainID: d.ID, Kind: "rollback", FindingType: score.FindingType, FindingID: score.FindingID,
		ActionID: action.ID, OutcomeID: out.ID, ScoreID: score.ID, RollbackID: rb.ID,
		Detail: map[string]any{"status": rb.Status, "proof": rb.Proof, "reason": rb.Reason},
	})
	if rb.Status != model.RollbackSucceeded {
		return f.refuse("OutcomeAutonomy", "automatic rollback "+rb.Status+": "+rb.Proof)
	}
	return nil
}

func (f *Factory) loadPolicy(d model.Domain) model.OutcomePolicy {
	raw, _ := f.Store.Get("outcome_policy", d.ID)
	if raw != nil {
		if rec, err := decode[model.OutcomePolicy](raw); err == nil && rec.ID != "" {
			return rec
		}
	}
	cfg := normalizeOutcomeAutonomy(d.OutcomeAutonomy)
	return model.OutcomePolicy{
		ID: d.ID, DomainID: d.ID, CalibrationScale: 1, VerificationMinScore: cfg.VerificationMinScore, UpdatedAt: f.Clock.NowISO(),
	}
}

func (f *Factory) feedOutcomePolicy(d model.Domain) error {
	cfg := normalizeOutcomeAutonomy(d.OutcomeAutonomy)
	scores, err := f.listOutcomeScores(d.ID, "")
	if err != nil {
		return err
	}
	if len(scores) < cfg.CalibrationMinSamples {
		return nil
	}
	current := f.loadPolicy(d)
	candidate := current
	var forecastSum, n float64
	modelMeans := map[string][]float64{}
	for _, item := range scores {
		if item.Kind == model.OutcomeKindForecast {
			forecastSum += item.Score
			n++
		}
		if item.ModelName != "" {
			modelMeans[item.ModelName] = append(modelMeans[item.ModelName], item.Score)
		}
	}
	if n > 0 {
		mean := forecastSum / n
		if mean > 0 {
			candidate.CalibrationScale = 1 / mean
			if candidate.CalibrationScale < 0.5 {
				candidate.CalibrationScale = 0.5
			}
			if candidate.CalibrationScale > 1.5 {
				candidate.CalibrationScale = 1.5
			}
		}
		if mean < current.VerificationMinScore {
			candidate.VerificationMinScore = current.VerificationMinScore + 0.05
			if candidate.VerificationMinScore > 0.95 {
				candidate.VerificationMinScore = 0.95
			}
		} else if mean >= cfg.PromoteScore && current.VerificationMinScore > cfg.VerificationMinScore {
			candidate.VerificationMinScore = current.VerificationMinScore - 0.02
		}
	}
	bestModel, bestMean := current.SelectedModel, -1.0
	for name, vals := range modelMeans {
		m := 0.0
		for _, v := range vals {
			m += v
		}
		m /= float64(len(vals))
		if m > bestMean {
			bestModel, bestMean = name, m
		}
	}
	if bestModel != "" {
		candidate.SelectedModel = bestModel
	}
	if policyQuality(scores, candidate) < policyQuality(scores, current) {
		current.LastDiscardedChange = "candidate calibration, model, or verification threshold worsened recent results"
		current.UpdatedAt = f.Clock.NowISO()
		_ = f.save("outcome_policy", current.ID, current)
		_ = f.appendOutcomeAudit(model.OutcomeAuditEntry{
			DomainID: d.ID, Kind: "policy_discarded",
			Detail: map[string]any{"reason": current.LastDiscardedChange, "candidate_scale": candidate.CalibrationScale, "candidate_model": candidate.SelectedModel, "candidate_verification": candidate.VerificationMinScore},
		})
		return nil
	}
	candidate.LastRetainedChange = "outcomes updated calibration, model selection, and verification"
	candidate.LastDiscardedChange = current.LastDiscardedChange
	candidate.UpdatedAt = f.Clock.NowISO()
	if err := f.save("outcome_policy", candidate.ID, candidate); err != nil {
		return err
	}
	_ = f.appendOutcomeAudit(model.OutcomeAuditEntry{
		DomainID: d.ID, Kind: "policy_retained",
		Detail: map[string]any{"scale": candidate.CalibrationScale, "model": candidate.SelectedModel, "verification_min_score": candidate.VerificationMinScore},
	})
	return nil
}

func policyQuality(scores []model.OutcomeScore, policy model.OutcomePolicy) float64 {
	if len(scores) == 0 {
		return 0
	}
	var sum float64
	for _, item := range scores {
		adjusted := item.Score
		if item.Kind == model.OutcomeKindForecast && policy.CalibrationScale != 0 {
			adjusted = item.Score * policy.CalibrationScale
			if adjusted > 1 {
				adjusted = 1
			}
		}
		if item.ModelName != "" && policy.SelectedModel != "" && item.ModelName != policy.SelectedModel {
			adjusted *= 0.99
		}
		if item.Held && item.Score < policy.VerificationMinScore {
			adjusted *= 0.5
		}
		sum += adjusted
	}
	return sum / float64(len(scores))
}

func (f *Factory) pauseHarmfulOutcomeRules(d model.Domain, score model.OutcomeScore) error {
	if score.Held || score.ActionID == "" {
		return nil
	}
	action, err := f.getAction(score.ActionID)
	if err != nil {
		return err
	}
	for _, lessonID := range action.LessonIDs {
		lesson, err := f.getLesson(lessonID)
		if err != nil || lesson.State != model.LessonActive {
			continue
		}
		if _, err := f.pauseLessonAs(lesson.ID, model.OutcomeLoopActor, "realized outcomes showed this rule made the target metric worse"); err != nil {
			continue
		}
		_ = f.appendOutcomeAudit(model.OutcomeAuditEntry{
			DomainID: d.ID, Kind: "rule_paused", ActionID: action.ID, ScoreID: score.ID,
			Detail: map[string]any{"lesson_id": lesson.ID, "governance_mode": domainGovernanceMode(d)},
		})
	}
	return nil
}

// CloseOutcomeLoop scores unmatched realized work already stored, then updates trust, policy, and rollbacks.
func (f *Factory) CloseOutcomeLoop(domainID string) (model.OutcomeLoopReport, error) {
	d, err := f.getDomain(domainID)
	if err != nil {
		return model.OutcomeLoopReport{}, err
	}
	report := model.OutcomeLoopReport{DomainID: domainID, Policy: f.loadPolicy(d)}
	if !outcomeAutonomyOn(d) {
		return report, f.refuse("OutcomeAutonomy", "outcome autonomy is not enabled")
	}
	outcomes, err := f.ListOutcomes(domainID)
	if err != nil {
		return report, err
	}
	existing, _ := f.listOutcomeScores(domainID, "")
	seen := map[string]bool{}
	for _, item := range existing {
		if item.OutcomeID != "" {
			seen[item.OutcomeID] = true
		}
	}
	for _, out := range outcomes {
		if out.Censored || seen[out.ID] {
			continue
		}
		pred, matched := f.predictionForOutcome(out)
		in := OutcomeInput{DomainID: domainID, CaseID: out.CaseID, PredictionID: out.PredictionID, TargetField: out.TargetField, Actual: out.Actual}
		score, scoreErr := f.scoreOutcomeRecord(d, in, out, pred, matched)
		if scoreErr != nil {
			return report, scoreErr
		}
		report.Scored++
		before := f.loadTrust(domainID, score.FindingType)
		after, _ := f.applyTrustFromScores(d, score.FindingType)
		if trustRank(after.Level) > trustRank(before.Level) {
			report.Promoted++
		}
		if after.Level == model.TrustLevelDemoted && before.Level != model.TrustLevelDemoted {
			report.Demoted++
		}
	}
	_ = f.feedOutcomePolicy(d)
	trust, _ := f.listTrust(domainID)
	report.Trust = trust
	report.Policy = f.loadPolicy(d)
	report.AuditOK = f.Store.VerifyOutcomeAudit(domainID) == nil
	return report, nil
}

// CloseAllOutcomeLoops runs the closed loop for every enabled domain.
func (f *Factory) CloseAllOutcomeLoops() ([]model.OutcomeLoopReport, error) {
	domains, err := f.ListDomains()
	if err != nil {
		return nil, err
	}
	var out []model.OutcomeLoopReport
	for _, d := range domains {
		if !outcomeAutonomyOn(d) {
			continue
		}
		report, loopErr := f.CloseOutcomeLoop(d.ID)
		if loopErr != nil {
			return out, loopErr
		}
		out = append(out, report)
	}
	return out, nil
}

// ListFindingTypeTrust returns per-type trust for a domain.
func (f *Factory) ListFindingTypeTrust(domainID string) ([]model.FindingTypeTrust, error) {
	return f.listTrust(domainID)
}

// OutcomeAutonomyStatus returns trust, policy, and audit health.
func (f *Factory) OutcomeAutonomyStatus(domainID string) (model.OutcomeLoopReport, error) {
	d, err := f.getDomain(domainID)
	if err != nil {
		return model.OutcomeLoopReport{}, err
	}
	trust, err := f.listTrust(domainID)
	if err != nil {
		return model.OutcomeLoopReport{}, err
	}
	return model.OutcomeLoopReport{
		DomainID: domainID, Trust: trust, Policy: f.loadPolicy(d),
		AuditOK: f.Store.VerifyOutcomeAudit(domainID) == nil,
	}, nil
}

// ListOutcomeAudit returns the tamper-evident trail after verifying it.
func (f *Factory) ListOutcomeAudit(domainID string) ([]model.OutcomeAuditEntry, error) {
	if err := f.Store.VerifyOutcomeAudit(domainID); err != nil {
		return nil, f.refuse("OutcomeAutonomy", err.Error())
	}
	return f.Store.ListOutcomeAudit(domainID)
}
