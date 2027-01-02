package lessons

import (
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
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
	defaultCostWindowHours       = 24
	defaultMeasureAfterHours     = 1
	defaultMetricField           = "metric"
)

func NormalizeOutcomeAutonomy(cfg model.OutcomeAutonomyConfig) model.OutcomeAutonomyConfig {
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
	if cfg.CostWindowHours <= 0 {
		cfg.CostWindowHours = defaultCostWindowHours
	}
	if cfg.MeasureAfterHours <= 0 {
		cfg.MeasureAfterHours = defaultMeasureAfterHours
	}
	if strings.TrimSpace(cfg.MetricField) == "" {
		cfg.MetricField = defaultMetricField
	}
	return cfg
}

func OutcomeAutonomyOn(d model.Domain) bool {
	return d.OutcomeAutonomy.Enabled
}

func trustRecordID(domainID, findingType string) string {
	return domainID + ":" + findingType
}

func (s *Service) AppendOutcomeAudit(entry model.OutcomeAuditEntry) error {
	if entry.ID == "" {
		entry.ID = ids.New("aud")
	}
	if entry.CreatedAt == "" {
		entry.CreatedAt = s.Clock().NowISO()
	}
	_, err := s.Store().AppendOutcomeAudit(entry)
	return err
}

func (s *Service) LoadTrust(domainID, findingType string) model.FindingTypeTrust {
	raw, _ := s.Store().Get("finding_type_trust", trustRecordID(domainID, findingType))
	if raw != nil {
		if rec, err := decode[model.FindingTypeTrust](raw); err == nil && rec.ID != "" {
			return rec
		}
	}
	d, _ := s.Host.GetDomain(domainID)
	cfg := NormalizeOutcomeAutonomy(d.OutcomeAutonomy)
	return model.FindingTypeTrust{
		ID: trustRecordID(domainID, findingType), DomainID: domainID, FindingType: findingType,
		Level: model.TrustLevelCanary, BlastRadiusCap: cfg.CanaryBlastRadius, CostCapUSD: cfg.CanaryCostUSD,
		UpdatedAt: s.Clock().NowISO(),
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

func (s *Service) SaveTrust(rec model.FindingTypeTrust) error {
	rec.UpdatedAt = s.Clock().NowISO()
	return s.Host.Save("finding_type_trust", rec.ID, rec)
}

func (s *Service) ListTrust(domainID string) ([]model.FindingTypeTrust, error) {
	rows, err := s.Host.FindDomain("finding_type_trust", domainID)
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

func scoredOutcome(item model.OutcomeScore) bool {
	if item.Kind == model.OutcomeKindAction && item.ActionResult == "" {
		return false
	}
	if item.Metrics != nil {
		if _, ok := item.Metrics["unscored"]; ok {
			return false
		}
	}
	return item.ID != ""
}

func (s *Service) ListOutcomeScores(domainID, findingType string) ([]model.OutcomeScore, error) {
	return s.ListOutcomeScoresFiltered(domainID, findingType, true)
}

func (s *Service) ListAllOutcomeScores(domainID string) ([]model.OutcomeScore, error) {
	return s.ListOutcomeScoresFiltered(domainID, "", false)
}

func (s *Service) ListOutcomeScoresFiltered(domainID, findingType string, scoredOnly bool) ([]model.OutcomeScore, error) {
	rows, err := s.Host.FindDomain("outcome_score", domainID)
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
		if scoredOnly && !scoredOutcome(item) {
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

func (s *Service) FindingTypeForOutcome(d model.Domain, in OutcomeInput, pred model.LivePrediction) string {
	if in.ActionID != "" {
		if action, err := s.Host.GetAction(in.ActionID); err == nil && action.DomainID == d.ID {
			if action.FindingType != "" {
				return action.FindingType
			}
			return s.FindingTypeForAction(d, action)
		}
	}
	if strings.TrimSpace(in.FindingType) != "" {
		return strings.TrimSpace(in.FindingType)
	}
	if in.FindingID != "" {
		if raw, _ := s.Store().Get("finding", in.FindingID); raw != nil {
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
		if action, err := s.Host.GetAction(in.ActionID); err == nil && action.Target != "" {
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

func (s *Service) ScoreOutcomeRecord(d model.Domain, in OutcomeInput, out model.LiveOutcome, pred model.LivePrediction, matched bool) (model.OutcomeScore, error) {
	cfg := NormalizeOutcomeAutonomy(d.OutcomeAutonomy)
	policy := s.LoadPolicy(d)
	findingType := s.FindingTypeForOutcome(d, in, pred)
	existing, _ := s.ListOutcomeScores(d.ID, "")
	score := model.OutcomeScore{
		ID: ids.New("osc"), DomainID: d.ID, FindingType: findingType, OutcomeID: out.ID,
		PredictionID: pred.ID, FindingID: in.FindingID, ActionID: in.ActionID, CaseID: out.CaseID,
		ModelName: knownForecastModel(first(pred.ModelName, first(predModelName(pred), in.ModelName))), VerificationIDs: append([]string{}, in.VerificationIDs...),
		Seq: len(existing) + 1, CreatedAt: s.Clock().NowISO(), Metrics: map[string]any{},
	}
	if out.PreviousID != "" {
		if prev, ok := scoreForOutcome(existing, out.PreviousID); ok {
			score.ID = prev.ID
			score.Seq = prev.Seq
		}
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
		direction := in.HigherIsBetter
		if direction == nil {
			direction = d.OutcomeAutonomy.HigherIsBetter
		}
		if pre == nil || post == nil || direction == nil {
			return model.OutcomeScore{}, nil
		}
		result, held, value := scoreActionMetrics(pre, post, cfg.RollbackDegrade, *direction)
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
		if score.Score < policy.VerificationMinScore {
			score.Held = false
		}
	default:
		if !matched {
			return model.OutcomeScore{}, s.Host.Refuse("OutcomeAutonomy", "unmatched outcome is not scored")
		}
		score.Kind = model.OutcomeKindForecast
		if out.Score != nil {
			score.Score = *out.Score
		} else if !out.Censored {
			got, metrics := s.ScorePrediction(d, pred, out.Actual, out.TargetField)
			score.Score = got
			score.Metrics = metrics
		}
		if predicted, ok := learning.ParseScoreNumber(s.PredictionValue(out)); ok {
			score.Metrics["predicted"] = predicted
		}
		if raw, ok := learning.ParseScoreNumber(s.RawPredictionValue(out, pred)); ok {
			score.Metrics["raw_predicted"] = raw
		}
		if actual, ok := learning.ParseScoreNumber(out.Actual); ok {
			score.Metrics["actual"] = actual
		}
		score.Held = score.Score >= policy.VerificationMinScore
	}
	if err := s.Host.Save("outcome_score", score.ID, score); err != nil {
		return score, err
	}
	if err := s.AppendOutcomeAudit(model.OutcomeAuditEntry{
		DomainID: d.ID, Kind: "score", FindingID: score.FindingID, FindingType: score.FindingType,
		VerificationIDs: score.VerificationIDs, ActionID: score.ActionID, OutcomeID: score.OutcomeID, ScoreID: score.ID,
		Detail: map[string]any{"kind": score.Kind, "score": score.Score, "held": score.Held, "finding_result": score.FindingResult, "action_result": score.ActionResult},
	}); err != nil {
		return score, err
	}
	return score, nil
}

func scoreForOutcome(scores []model.OutcomeScore, outcomeID string) (model.OutcomeScore, bool) {
	for _, item := range scores {
		if item.OutcomeID == outcomeID {
			return item, true
		}
	}
	return model.OutcomeScore{}, false
}

func predModelName(pred model.LivePrediction) string {
	if pred.Metrics != nil {
		if name, ok := pred.Metrics["model"].(string); ok {
			return name
		}
	}
	return ""
}

func scoreActionMetrics(pre, post *float64, degrade float64, higherIsBetter bool) (string, bool, float64) {
	if pre == nil || post == nil {
		return "", false, 0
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

func (s *Service) CloseOutcomeAfterRecord(d model.Domain, in OutcomeInput, out model.LiveOutcome, pred model.LivePrediction, matched bool) {
	if !OutcomeAutonomyOn(d) || out.Censored || out.Unmatched && in.FindingID == "" && in.ActionID == "" {
		return
	}
	score, err := s.ScoreOutcomeRecord(d, in, out, pred, matched)
	if err != nil {
		return
	}
	if score.ID == "" || (score.Kind == model.OutcomeKindAction && score.ActionResult == "") {
		return
	}
	_, _ = s.ApplyTrustFromScores(d, score.FindingType)
	if score.Kind == model.OutcomeKindAction && score.ActionResult == model.ActionDegraded && score.ActionID != "" {
		_ = s.RollbackDegradedAction(d, score, out)
	}
	_ = s.FeedOutcomePolicy(d)
	_ = s.PauseHarmfulOutcomeRules(d, score)
}

func (s *Service) ApplyTrustFromScores(d model.Domain, findingType string) (model.FindingTypeTrust, error) {
	cfg := NormalizeOutcomeAutonomy(d.OutcomeAutonomy)
	scores, err := s.ListOutcomeScores(d.ID, findingType)
	if err != nil {
		return model.FindingTypeTrust{}, err
	}
	rec := s.LoadTrust(d.ID, findingType)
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
	// The caps of the new level apply only once the promotion has gone through.
	rec.BlastRadiusCap, rec.CostCapUSD = capsForLevel(cfg, from)
	if err := s.RefreshExpansionHalt(d, &rec); err != nil {
		return rec, err
	}
	promote := trustRank(want) > trustRank(from)
	if promote && rec.ExpansionHalted {
		rec.PendingLevel = want
		if err := s.SaveTrust(rec); err != nil {
			return rec, err
		}
		return rec, s.AppendOutcomeAudit(model.OutcomeAuditEntry{
			DomainID: d.ID, Kind: "trust_blocked", FindingType: findingType, TrustFrom: from, TrustTo: want,
			Detail: map[string]any{"reason": "expansion is halted while the current caps are used up", "live": rec.LiveActions, "spent": rec.SpentUSD},
		})
	}
	if promote && !agentsDecide(d) {
		rec.PendingLevel = want
		if err := s.SaveTrust(rec); err != nil {
			return rec, err
		}
		_ = s.AppendOutcomeAudit(model.OutcomeAuditEntry{
			DomainID: d.ID, Kind: "trust_pending", FindingType: findingType, TrustFrom: from, TrustTo: want,
			Detail: map[string]any{"governance_mode": domainGovernanceMode(d), "mean_score": rec.MeanScore, "scored": rec.ScoredOutcomes},
		})
		return rec, nil
	}
	if promote && agentsDecide(d) {
		if err := s.ArbiterAllowsExpansion(d, findingType, from, want); err != nil {
			rec.PendingLevel = want
			_ = s.SaveTrust(rec)
			_ = s.AppendOutcomeAudit(model.OutcomeAuditEntry{
				DomainID: d.ID, Kind: "trust_blocked", FindingType: findingType, TrustFrom: from, TrustTo: want,
				Detail: map[string]any{"reason": err.Error()},
			})
			return rec, err
		}
	}
	rec.Level = want
	rec.PendingLevel = ""
	rec.BlastRadiusCap, rec.CostCapUSD = capsForLevel(cfg, want)
	if err := s.SaveTrust(rec); err != nil {
		return rec, err
	}
	if from != want {
		kind := "trust"
		if trustRank(want) < trustRank(from) || want == model.TrustLevelDemoted {
			kind = "demote"
		} else if promote {
			kind = "promote"
		}
		_ = s.AppendOutcomeAudit(model.OutcomeAuditEntry{
			DomainID: d.ID, Kind: kind, FindingType: findingType, TrustFrom: from, TrustTo: want,
			Detail: map[string]any{"mean_score": rec.MeanScore, "recent_mean": rec.RecentMean, "scored": rec.ScoredOutcomes, "blast_radius_cap": rec.BlastRadiusCap, "cost_cap_usd": rec.CostCapUSD},
		})
	}
	return rec, nil
}

// RefreshExpansionHalt says whether the finding type has used up the caps of its
// current level. It is measured again each time, because a scored action gives
// its slot back and spending leaves the window.
func (s *Service) RefreshExpansionHalt(d model.Domain, rec *model.FindingTypeTrust) error {
	live, spent, err := s.LiveActionsForType(d.ID, rec.FindingType, "")
	if err != nil {
		return err
	}
	blast, cost := capsForLevel(NormalizeOutcomeAutonomy(d.OutcomeAutonomy), rec.Level)
	rec.LiveActions, rec.SpentUSD = live, spent
	rec.ExpansionHalted = live >= blast || spent >= cost
	return nil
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

func (s *Service) ArbiterAllowsExpansion(d model.Domain, findingType, from, to string) error {
	cfg := normalizeTrustLadder(d.TrustLadder)
	if cfg.DestructivePolicy != model.DestructivePolicyArbitrate {
		return nil
	}
	c := model.Case{ID: "outcome-loop-" + d.ID, DomainID: d.ID}
	return s.Host.ArbitrateDestructive(s.Host.CallContext(c.ID), c, d, destructiveProposal{
		Subject: "expand autonomy for " + findingType + " from " + from + " to " + to,
		Kind:    "autonomy_expansion",
		Target:  findingType,
		Params:  map[string]any{"finding_type": findingType, "from": from, "to": to},
	})
}

// ConfirmFindingTrust applies a pending promotion in hybrid or human-governed mode.
func (s *Service) ConfirmFindingTrust(domainID, findingType, actorID string) (model.FindingTypeTrust, error) {
	d, err := s.Host.GetDomain(domainID)
	if err != nil {
		return model.FindingTypeTrust{}, err
	}
	if !OutcomeAutonomyOn(d) {
		return model.FindingTypeTrust{}, s.Host.Refuse("OutcomeAutonomy", "outcome autonomy is not enabled")
	}
	if agentsDecide(d) {
		return model.FindingTypeTrust{}, s.Host.Refuse("OutcomeAutonomy", "autonomous domains promote finding types without a person")
	}
	person, err := s.Host.Person(actorID)
	if err != nil {
		return model.FindingTypeTrust{}, s.Host.Refuse("OutcomeAutonomy", "unknown actor")
	}
	if !hasAuthority(person, d, "policy") && !hasAuthority(person, d, "decide") {
		return model.FindingTypeTrust{}, s.Host.Refuse("OutcomeAutonomy", "confirming a trust promotion needs policy or decide authority")
	}
	rec := s.LoadTrust(domainID, findingType)
	if rec.PendingLevel == "" {
		return rec, s.Host.Refuse("OutcomeAutonomy", "no pending trust change")
	}
	if err := s.RefreshExpansionHalt(d, &rec); err != nil {
		return rec, err
	}
	if rec.ExpansionHalted {
		return rec, s.Host.Refuse("OutcomeAutonomy", "the current caps are used up; confirm the promotion once its live actions have a result")
	}
	from := rec.Level
	rec.Level = rec.PendingLevel
	rec.PendingLevel = ""
	cfg := NormalizeOutcomeAutonomy(d.OutcomeAutonomy)
	rec.BlastRadiusCap, rec.CostCapUSD = capsForLevel(cfg, rec.Level)
	if err := s.SaveTrust(rec); err != nil {
		return rec, err
	}
	_ = s.AppendOutcomeAudit(model.OutcomeAuditEntry{
		DomainID: domainID, Kind: "promote", FindingType: findingType, TrustFrom: from, TrustTo: rec.Level,
		Detail: map[string]any{"actor_id": actorID, "governance_mode": domainGovernanceMode(d)},
	})
	return rec, nil
}

func (s *Service) ScoredActionIDs(domainID string) map[string]bool {
	out := map[string]bool{}
	scores, _ := s.ListOutcomeScores(domainID, "")
	for _, item := range scores {
		if item.ActionID != "" && item.ActionResult != "" {
			out[item.ActionID] = true
		}
	}
	return out
}

func (s *Service) LiveActionsForType(domainID, findingType, excludeActionID string) (int, float64, error) {
	return s.LiveActionsForTypeTx(nil, domainID, findingType, excludeActionID)
}

func (s *Service) LiveActionsForTypeTx(tx *sql.Tx, domainID, findingType, excludeActionID string) (int, float64, error) {
	var rows []map[string]any
	var err error
	if tx != nil {
		rows, err = s.Store().FindTx(tx, "canary_action", "domain_id", domainID)
	} else {
		rows, err = s.Host.FindDomain("canary_action", domainID)
	}
	if err != nil {
		return 0, 0, err
	}
	d, _ := s.Host.GetDomain(domainID)
	cfg := NormalizeOutcomeAutonomy(d.OutcomeAutonomy)
	scored := s.ScoredActionIDs(domainID)
	cutoff := s.Clock().Now().Add(-time.Duration(cfg.CostWindowHours) * time.Hour)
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
		if actionID == "" || actionID == excludeActionID {
			continue
		}
		action, err := s.Host.GetAction(actionID)
		if err != nil {
			continue
		}
		if action.State == model.ActionUndone || action.State == model.ActionDidNotHappen {
			continue
		}
		if action.HigherIsBetter == nil && d.OutcomeAutonomy.HigherIsBetter == nil {
			continue
		}
		if !scored[actionID] {
			n++
		}
		created := fmt.Sprint(item["created_at"])
		if ts, parseErr := time.Parse(clock.RFC3339FixedNano, created); parseErr == nil && ts.Before(cutoff) {
			continue
		}
		if cost, ok := learning.ParseScoreNumber(item["cost_usd"]); ok {
			spent += cost
		}
	}
	return n, spent, nil
}

func (s *Service) GateOutcomeAutonomyExecute(d model.Domain, action model.Action) error {
	if !OutcomeAutonomyOn(d) {
		return nil
	}
	cfg := NormalizeOutcomeAutonomy(d.OutcomeAutonomy)
	tgt := s.Host.TargetFor(action.Target)
	if tgt == nil || !targetSupportsUndo(tgt) {
		if err := s.AppendOutcomeAudit(model.OutcomeAuditEntry{
			DomainID: d.ID, Kind: "refuse_no_rollback", ActionID: action.ID,
			Detail: map[string]any{"target": action.Target},
		}); err != nil {
			return err
		}
		return s.Host.Refuse("Execute", "outcome autonomy executes only actions with a defined rollback")
	}
	findingType := s.FindingTypeForAction(d, action)
	trust := s.LoadTrust(d.ID, findingType)
	live, spent, err := s.LiveActionsForType(d.ID, findingType, action.ID)
	if err != nil {
		return err
	}
	cost := cfg.ActionCostUSD
	if trust.Level == "" {
		trust.Level = model.TrustLevelCanary
	}
	blast, capCost := capsForLevel(cfg, trust.Level)
	if s.FindingTypeBelowVerificationFloor(d, findingType) {
		blast, capCost = capsForLevel(cfg, model.TrustLevelCanary)
	}
	if live+1 > blast {
		trust.ExpansionHalted = true
		trust.LiveActions = live
		_ = s.SaveTrust(trust)
		_ = s.AppendOutcomeAudit(model.OutcomeAuditEntry{
			DomainID: d.ID, Kind: "cap", FindingType: findingType, ActionID: action.ID, TrustFrom: trust.Level, TrustTo: trust.Level,
			Detail: map[string]any{"reason": "blast_radius", "live": live, "cap": blast},
		})
		return s.Host.Refuse("Execute", "blast-radius cap reached for finding type "+findingType)
	}
	if spent+cost > capCost {
		trust.ExpansionHalted = true
		trust.SpentUSD = spent
		_ = s.SaveTrust(trust)
		_ = s.AppendOutcomeAudit(model.OutcomeAuditEntry{
			DomainID: d.ID, Kind: "cap", FindingType: findingType, ActionID: action.ID, TrustFrom: trust.Level, TrustTo: trust.Level,
			Detail: map[string]any{"reason": "cost", "spent": spent, "cap": capCost},
		})
		return s.Host.Refuse("Execute", "cost cap reached for finding type "+findingType)
	}
	loopSpent, err := s.LoopSpendInWindow(d.ID, action.ID)
	if err != nil {
		return err
	}
	if loopSpent+cost > cfg.LoopBudgetUSD {
		return s.Host.Refuse("Execute", "outcome loop budget reached")
	}
	if err := s.RequireMeasurableAction(d, action); err != nil {
		return err
	}
	return nil
}

func (s *Service) ReserveOutcomeAutonomySlotTx(tx *sql.Tx, d model.Domain, action model.Action) error {
	if !OutcomeAutonomyOn(d) {
		return nil
	}
	cfg := NormalizeOutcomeAutonomy(d.OutcomeAutonomy)
	findingType := s.FindingTypeForAction(d, action)
	lockID := d.ID + ":" + findingType
	if err := s.Store().PutTx(tx, "outcome_canary_lock", lockID, map[string]any{
		"id": lockID, "domain_id": d.ID, "finding_type": findingType, "updated_at": s.Clock().NowISO(),
	}); err != nil {
		return err
	}
	if _, err := s.Store().GetTxForUpdate(tx, "outcome_canary_lock", lockID); err != nil {
		return err
	}
	trust := s.LoadTrust(d.ID, findingType)
	live, spent, err := s.LiveActionsForTypeTx(tx, d.ID, findingType, action.ID)
	if err != nil {
		return err
	}
	cost := cfg.ActionCostUSD
	if trust.Level == "" {
		trust.Level = model.TrustLevelCanary
	}
	blast, capCost := capsForLevel(cfg, trust.Level)
	if s.FindingTypeBelowVerificationFloor(d, findingType) {
		blast, capCost = capsForLevel(cfg, model.TrustLevelCanary)
	}
	if live+1 > blast {
		return s.Host.Refuse("Execute", "blast-radius cap reached for finding type "+findingType)
	}
	if spent+cost > capCost {
		return s.Host.Refuse("Execute", "cost cap reached for finding type "+findingType)
	}
	loopSpent, err := s.LoopSpendInWindowTx(tx, d.ID, action.ID)
	if err != nil {
		return err
	}
	if loopSpent+cost > cfg.LoopBudgetUSD {
		return s.Host.Refuse("Execute", "outcome loop budget reached")
	}
	return s.Store().PutTx(tx, "canary_action", action.ID, map[string]any{
		"id": action.ID, "domain_id": d.ID, "action_id": action.ID, "finding_type": findingType,
		"trust_level": trust.Level, "cost_usd": cost, "canary": trust.Level == model.TrustLevelCanary || trust.Level == model.TrustLevelDemoted,
		"created_at": s.Clock().NowISO(),
	})
}

func (s *Service) FindingTypeForAction(d model.Domain, action model.Action) string {
	if strings.TrimSpace(action.FindingType) != "" {
		return strings.TrimSpace(action.FindingType)
	}
	if raw, _ := s.Store().Get("canary_action", action.ID); raw != nil {
		if t, _ := raw["finding_type"].(string); t != "" {
			return t
		}
	}
	if action.FindingID != "" {
		if raw, _ := s.Store().Get("finding", action.FindingID); raw != nil {
			if finding, err := decode[model.FindingSubmission](raw); err == nil && finding.DomainID == d.ID {
				if finding.Mechanism != "" {
					return finding.Mechanism
				}
				if finding.Slice != "" {
					return "slice:" + finding.Slice
				}
			}
		}
	}
	for _, lessonID := range action.LessonIDs {
		lesson, err := s.Host.GetLesson(lessonID)
		if err != nil || lesson.SourceFindingID == "" {
			continue
		}
		if raw, _ := s.Store().Get("finding", lesson.SourceFindingID); raw != nil {
			if finding, err := decode[model.FindingSubmission](raw); err == nil && finding.DomainID == d.ID && finding.Mechanism != "" {
				return finding.Mechanism
			}
		}
	}
	if action.CaseID != "" {
		preds, _ := s.ListPredictions(d.ID)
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

func (s *Service) AttachFindingToAction(d model.Domain, action *model.Action) {
	if action == nil {
		return
	}
	if action.FindingID == "" {
		if id, _ := action.Content["finding_id"].(string); id != "" {
			action.FindingID = id
		}
	}
	if action.FindingID == "" {
		for _, lessonID := range action.LessonIDs {
			lesson, err := s.Host.GetLesson(lessonID)
			if err == nil && lesson.SourceFindingID != "" {
				action.FindingID = lesson.SourceFindingID
				break
			}
		}
	}
	action.FindingType = s.FindingTypeForAction(d, *action)
	cfg := NormalizeOutcomeAutonomy(d.OutcomeAutonomy)
	action.MetricField = cfg.MetricField
	if action.HigherIsBetter == nil {
		action.HigherIsBetter = cfg.HigherIsBetter
	}
}

func (s *Service) RollbackDegradedAction(d model.Domain, score model.OutcomeScore, out model.LiveOutcome) error {
	action, err := s.Host.GetAction(score.ActionID)
	if err != nil {
		return err
	}
	if action.DomainID != d.ID {
		return s.Host.Refuse("OutcomeAutonomy", "cannot reverse an action from another domain")
	}
	if action.State != model.ActionConfirmed {
		return nil
	}
	rb := model.OutcomeRollback{
		ID: ids.New("orb"), DomainID: d.ID, ActionID: action.ID, OutcomeID: out.ID, ScoreID: score.ID,
		Reason: "post-action metric degraded beyond the configured threshold", CreatedAt: s.Clock().NowISO(),
	}
	undone, undoErr := s.Host.ReverseDelivery(action.ID, model.OutcomeLoopActor, rb.Reason)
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
	if err := s.Host.Save("outcome_rollback", rb.ID, rb); err != nil {
		return err
	}
	_ = s.AppendOutcomeAudit(model.OutcomeAuditEntry{
		DomainID: d.ID, Kind: "rollback", FindingType: score.FindingType, FindingID: score.FindingID,
		ActionID: action.ID, OutcomeID: out.ID, ScoreID: score.ID, RollbackID: rb.ID,
		Detail: map[string]any{"status": rb.Status, "proof": rb.Proof, "reason": rb.Reason},
	})
	if rb.Status != model.RollbackSucceeded {
		return s.Host.Refuse("OutcomeAutonomy", "automatic rollback "+rb.Status+": "+rb.Proof)
	}
	return nil
}

func (s *Service) LoadPolicy(d model.Domain) model.OutcomePolicy {
	raw, _ := s.Store().Get("outcome_policy", d.ID)
	if raw != nil {
		if rec, err := decode[model.OutcomePolicy](raw); err == nil && rec.ID != "" {
			return rec
		}
	}
	cfg := NormalizeOutcomeAutonomy(d.OutcomeAutonomy)
	return model.OutcomePolicy{
		ID: d.ID, DomainID: d.ID, CalibrationScale: 1, VerificationMinScore: cfg.VerificationMinScore, UpdatedAt: s.Clock().NowISO(),
	}
}

func (s *Service) FeedOutcomePolicy(d model.Domain) error {
	cfg := NormalizeOutcomeAutonomy(d.OutcomeAutonomy)
	scores, err := s.ListOutcomeScores(d.ID, "")
	if err != nil {
		return err
	}
	if len(scores) < cfg.CalibrationMinSamples {
		return nil
	}
	current := s.LoadPolicy(d)
	candidate := current
	forecasts := forecastScores(scores)
	train, holdout := splitOutcomeHoldout(forecasts)
	if scale, ok := calibrationScaleFromScores(train); ok {
		candidate.CalibrationScale = scale
	}
	var forecastSum, n float64
	modelMeans := map[string][]float64{}
	for _, item := range forecasts {
		forecastSum += item.Score
		n++
		if item.ModelName != "" {
			modelMeans[item.ModelName] = append(modelMeans[item.ModelName], item.Score)
		}
	}
	if n > 0 {
		mean := forecastSum / n
		if mean < current.VerificationMinScore {
			candidate.VerificationMinScore = current.VerificationMinScore + 0.05
			if candidate.VerificationMinScore > 0.95 {
				candidate.VerificationMinScore = 0.95
			}
		} else if mean >= cfg.PromoteScore && current.VerificationMinScore > cfg.VerificationMinScore {
			candidate.VerificationMinScore = current.VerificationMinScore - 0.02
		}
	}
	bestModel, bestMean := "", -1.0
	if knownForecastModel(current.SelectedModel) != "" {
		bestModel = current.SelectedModel
	}
	for name, vals := range modelMeans {
		if knownForecastModel(name) == "" || len(vals) < cfg.CalibrationMinSamples {
			continue
		}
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
	eval := holdout
	if len(eval) == 0 {
		eval = forecasts
	}
	if policyHoldoutScore(d, eval, candidate) < policyHoldoutScore(d, eval, current) {
		current.LastDiscardedChange = "candidate calibration, model, or verification threshold worsened holdout error"
		current.UpdatedAt = s.Clock().NowISO()
		if err := s.Host.Save("outcome_policy", current.ID, current); err != nil {
			return err
		}
		return s.AppendOutcomeAudit(model.OutcomeAuditEntry{
			DomainID: d.ID, Kind: "policy_discarded",
			Detail: map[string]any{"reason": current.LastDiscardedChange, "candidate_scale": candidate.CalibrationScale, "candidate_model": candidate.SelectedModel, "candidate_verification": candidate.VerificationMinScore},
		})
	}
	candidate.LastRetainedChange = "outcomes updated calibration, model selection, and verification"
	candidate.LastDiscardedChange = current.LastDiscardedChange
	candidate.LoopSpentUSD = current.LoopSpentUSD
	candidate.UpdatedAt = s.Clock().NowISO()
	if err := s.Host.Save("outcome_policy", candidate.ID, candidate); err != nil {
		return err
	}
	return s.AppendOutcomeAudit(model.OutcomeAuditEntry{
		DomainID: d.ID, Kind: "policy_retained",
		Detail: map[string]any{"scale": candidate.CalibrationScale, "model": candidate.SelectedModel, "verification_min_score": candidate.VerificationMinScore},
	})
}

func forecastScores(scores []model.OutcomeScore) []model.OutcomeScore {
	out := make([]model.OutcomeScore, 0, len(scores))
	for _, item := range scores {
		if item.Kind == model.OutcomeKindForecast {
			out = append(out, item)
		}
	}
	return out
}

func splitOutcomeHoldout(scores []model.OutcomeScore) (train, holdout []model.OutcomeScore) {
	if len(scores) < 4 {
		return scores, scores
	}
	cut := len(scores) / 2
	return scores[:cut], scores[cut:]
}

func calibrationScaleFromScores(scores []model.OutcomeScore) (float64, bool) {
	var sumActual, sumPredicted float64
	n := 0
	for _, item := range scores {
		predicted, pok := rawScorePrediction(item)
		actual, aok := learning.ParseScoreNumber(item.Metrics["actual"])
		if !pok || !aok || predicted == 0 {
			continue
		}
		sumActual += actual
		sumPredicted += predicted
		n++
	}
	if n == 0 || sumPredicted == 0 {
		return 1, false
	}
	scale := sumActual / sumPredicted
	if scale < 0.5 {
		scale = 0.5
	}
	if scale > 1.5 {
		scale = 1.5
	}
	return scale, true
}

func policyHoldoutScore(d model.Domain, scores []model.OutcomeScore, policy model.OutcomePolicy) float64 {
	if len(scores) == 0 {
		return 0
	}
	spec := learning.ResolveScoreSpec(d, "")
	if spec.Mode != learning.ScoreModeNumeric {
		spec.Mode = learning.ScoreModeNumeric
		spec.Metric = learning.MetricSMAPE
	}
	var sum float64
	n := 0
	for _, item := range scores {
		predicted, pok := rawScorePrediction(item)
		actual, aok := learning.ParseScoreNumber(item.Metrics["actual"])
		if !pok || !aok {
			sum += item.Score
			n++
			continue
		}
		scaled := predicted * policy.CalibrationScale
		if policy.CalibrationScale == 0 {
			scaled = predicted
		}
		got := learning.ScoreNumeric(scaled, actual, spec)
		adjusted := got.Score
		if item.ModelName != "" && policy.SelectedModel != "" && item.ModelName != policy.SelectedModel {
			adjusted *= 0.99
		}
		sum += adjusted
		n++
	}
	if n == 0 {
		return 0
	}
	return sum / float64(n)
}

func (s *Service) PauseHarmfulOutcomeRules(d model.Domain, score model.OutcomeScore) error {
	if score.ActionResult != model.ActionDegraded || score.ActionID == "" {
		return nil
	}
	action, err := s.Host.GetAction(score.ActionID)
	if err != nil {
		return err
	}
	for _, lessonID := range action.LessonIDs {
		lesson, err := s.Host.GetLesson(lessonID)
		if err != nil || lesson.State != model.LessonActive {
			continue
		}
		if _, err := s.pauseLessonLocked(lesson.ID, model.OutcomeLoopActor, "realized outcomes showed this rule made the target metric worse"); err != nil {
			continue
		}
		_ = s.AppendOutcomeAudit(model.OutcomeAuditEntry{
			DomainID: d.ID, Kind: "rule_paused", ActionID: action.ID, ScoreID: score.ID,
			Detail: map[string]any{"lesson_id": lesson.ID, "governance_mode": domainGovernanceMode(d)},
		})
	}
	return nil
}

// CloseOutcomeLoop scores unmatched realized work already stored, then updates trust, policy, and rollbacks.
func (s *Service) CloseOutcomeLoop(domainID string) (model.OutcomeLoopReport, error) {
	d, err := s.Host.GetDomain(domainID)
	if err != nil {
		return model.OutcomeLoopReport{}, err
	}
	report := model.OutcomeLoopReport{DomainID: domainID, Policy: s.LoadPolicy(d)}
	if !OutcomeAutonomyOn(d) {
		return report, s.Host.Refuse("OutcomeAutonomy", "outcome autonomy is not enabled")
	}
	if _, err := s.CollectActionOutcomes(d); err != nil {
		return report, err
	}
	outcomes, err := s.ListOutcomes(domainID)
	if err != nil {
		return report, err
	}
	existing, _ := s.ListAllOutcomeScores(domainID)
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
		if out.Unmatched && out.FindingID == "" && out.ActionID == "" {
			continue
		}
		pred, matched := s.PredictionForOutcome(out)
		in := outcomeInputFromLive(out)
		score, scoreErr := s.ScoreOutcomeRecord(d, in, out, pred, matched)
		if scoreErr != nil {
			return report, scoreErr
		}
		if score.ID == "" || (score.Kind == model.OutcomeKindAction && score.ActionResult == "") {
			continue
		}
		report.Scored++
		before := s.LoadTrust(domainID, score.FindingType)
		after, _ := s.ApplyTrustFromScores(d, score.FindingType)
		if trustRank(after.Level) > trustRank(before.Level) {
			report.Promoted++
		}
		if after.Level == model.TrustLevelDemoted && before.Level != model.TrustLevelDemoted {
			report.Demoted++
		}
		if score.Kind == model.OutcomeKindAction && score.ActionResult == model.ActionDegraded && score.ActionID != "" {
			if err := s.RollbackDegradedAction(d, score, out); err != nil {
				report.RollbackFail++
			} else {
				report.RolledBack++
			}
		}
		_ = s.PauseHarmfulOutcomeRules(d, score)
	}
	_ = s.FeedOutcomePolicy(d)
	trust, _ := s.ListTrust(domainID)
	report.Trust = trust
	report.Policy = s.LoadPolicy(d)
	report.AuditOK = s.Store().VerifyOutcomeAudit(domainID) == nil
	return report, nil
}

// CloseAllOutcomeLoops runs the closed loop for every enabled domain.
func (s *Service) CloseAllOutcomeLoops() ([]model.OutcomeLoopReport, error) {
	domains, err := s.Host.ListDomains()
	if err != nil {
		return nil, err
	}
	var out []model.OutcomeLoopReport
	for _, d := range domains {
		if !OutcomeAutonomyOn(d) {
			continue
		}
		report, loopErr := s.CloseOutcomeLoop(d.ID)
		if loopErr != nil {
			return out, loopErr
		}
		out = append(out, report)
	}
	return out, nil
}

// ListFindingTypeTrust returns per-type trust for a domain.
func (s *Service) ListFindingTypeTrust(domainID string) ([]model.FindingTypeTrust, error) {
	return s.ListTrust(domainID)
}

// OutcomeAutonomyStatus returns trust, policy, and audit health.
func (s *Service) OutcomeAutonomyStatus(domainID string) (model.OutcomeLoopReport, error) {
	d, err := s.Host.GetDomain(domainID)
	if err != nil {
		return model.OutcomeLoopReport{}, err
	}
	trust, err := s.ListTrust(domainID)
	if err != nil {
		return model.OutcomeLoopReport{}, err
	}
	return model.OutcomeLoopReport{
		DomainID: domainID, Trust: trust, Policy: s.LoadPolicy(d),
		AuditOK: s.Store().VerifyOutcomeAudit(domainID) == nil,
	}, nil
}

// ListOutcomeAudit returns the tamper-evident trail after verifying it.
func (s *Service) ListOutcomeAudit(domainID string) ([]model.OutcomeAuditEntry, error) {
	if err := s.Store().VerifyOutcomeAudit(domainID); err != nil {
		return nil, s.Host.Refuse("OutcomeAutonomy", err.Error())
	}
	return s.Store().ListOutcomeAudit(domainID)
}

func outcomeInputFromLive(out model.LiveOutcome) OutcomeInput {
	return OutcomeInput{
		DomainID: out.DomainID, CaseID: out.CaseID, PredictionID: out.PredictionID, TargetField: out.TargetField,
		Actual: out.Actual, FindingID: out.FindingID, FindingType: out.FindingType, FindingClaim: out.FindingClaim,
		ActionID: out.ActionID, PreMetric: out.PreMetric, PostMetric: out.PostMetric, HigherIsBetter: out.HigherIsBetter,
		ModelName: out.ModelName, VerificationIDs: append([]string{}, out.VerificationIDs...),
	}
}

func (s *Service) CollectActionOutcomes(d model.Domain) (int, error) {
	if !OutcomeAutonomyOn(d) {
		return 0, nil
	}
	cfg := NormalizeOutcomeAutonomy(d.OutcomeAutonomy)
	rows, err := s.Host.FindDomain("action", d.ID)
	if err != nil {
		return 0, err
	}
	scored := s.ScoredActionIDs(d.ID)
	n := 0
	for _, raw := range rows {
		action, err := decode[model.Action](raw)
		if err != nil || action.ID == "" || action.State != model.ActionConfirmed {
			continue
		}
		if scored[action.ID] {
			continue
		}
		if action.PreMetric == nil {
			continue
		}
		if !s.ActionReadyToMeasure(cfg, action) {
			continue
		}
		tgt := s.Host.TargetFor(action.Target)
		if tgt == nil {
			continue
		}
		state, readErr := tgt.ReadState()
		if readErr != nil {
			continue
		}
		field := first(action.MetricField, cfg.MetricField)
		post, ok := metricFromState(state, field)
		if !ok {
			continue
		}
		direction := action.HigherIsBetter
		if direction == nil {
			direction = cfg.HigherIsBetter
		}
		_, recErr := s.RecordOutcome("", OutcomeInput{
			DomainID: d.ID, CaseID: action.CaseID, ActionID: action.ID, Actual: post,
			PreMetric: action.PreMetric, PostMetric: &post, HigherIsBetter: direction,
			FindingID: action.FindingID, FindingType: action.FindingType,
			IdempotencyKey: "action-outcome:" + action.ID,
		})
		if recErr != nil {
			return n, recErr
		}
		n++
	}
	return n, nil
}

func metricFromState(state map[string]any, field string) (float64, bool) {
	if state == nil {
		return 0, false
	}
	if field != "" {
		if n, ok := learning.ParseScoreNumber(state[field]); ok {
			return n, true
		}
	}
	if n, ok := learning.ParseScoreNumber(state["metric"]); ok {
		return n, true
	}
	return 0, false
}

func (s *Service) RecordActionBaseline(d model.Domain, action *model.Action) {
	if action == nil || !OutcomeAutonomyOn(d) {
		return
	}
	cfg := NormalizeOutcomeAutonomy(d.OutcomeAutonomy)
	s.AttachFindingToAction(d, action)
	tgt := s.Host.TargetFor(action.Target)
	if tgt == nil {
		return
	}
	state, err := tgt.ReadState()
	if err != nil {
		return
	}
	if n, ok := metricFromState(state, first(action.MetricField, cfg.MetricField)); ok {
		action.PreMetric = &n
	}
}

func (s *Service) ApplyOutcomeCalibration(d model.Domain, answer any) any {
	if !OutcomeAutonomyOn(d) {
		return answer
	}
	policy := s.LoadPolicy(d)
	if policy.CalibrationScale == 0 || policy.CalibrationScale == 1 {
		return answer
	}
	field := scoredForecastField(d)
	if field == "" {
		return answer
	}
	scale := policy.CalibrationScale
	adj := learning.NumericAdjustment{Field: field, Multiply: &scale}
	for _, spec := range d.AnswerFields {
		if spec.Name != field {
			continue
		}
		adj.Min = spec.Min
		adj.Max = spec.Max
	}
	next, _ := learning.ApplyNumericAdjustments(answer, []learning.NumericAdjustment{adj})
	if spec, ok := answerField(d, field); ok && strings.EqualFold(spec.Type, "integer") {
		next = roundAnswerField(next, field)
	}
	return next
}

func scoredForecastField(d model.Domain) string {
	for _, field := range d.AnswerFields {
		if strings.EqualFold(field.Type, "number") {
			return field.Name
		}
	}
	for _, field := range d.AnswerFields {
		if strings.EqualFold(field.Type, "integer") {
			return field.Name
		}
	}
	return ""
}

func answerField(d model.Domain, name string) (model.AnswerField, bool) {
	for _, field := range d.AnswerFields {
		if field.Name == name {
			return field, true
		}
	}
	return model.AnswerField{}, false
}

func roundAnswerField(answer any, field string) any {
	m, ok := answer.(map[string]any)
	if !ok {
		return answer
	}
	n, ok := learning.ParseScoreNumber(m[field])
	if !ok {
		return answer
	}
	copied := map[string]any{}
	for k, v := range m {
		copied[k] = v
	}
	copied[field] = float64(int(n + 0.5))
	if n < 0 {
		copied[field] = float64(int(n - 0.5))
	}
	return copied
}

func (s *Service) ApplyOutcomeForecastPolicy(d model.Domain, args map[string]any) map[string]any {
	if args == nil {
		args = map[string]any{}
	}
	if !OutcomeAutonomyOn(d) {
		return args
	}
	policy := s.LoadPolicy(d)
	modelName := strings.TrimSpace(fmt.Sprint(args["model"]))
	selected := knownForecastModel(policy.SelectedModel)
	if selected != "" && (modelName == "" || modelName == "<nil>" || modelName == "auto") {
		args["model"] = selected
	}
	return args
}

func rawScorePrediction(item model.OutcomeScore) (float64, bool) {
	if item.Metrics == nil {
		return 0, false
	}
	if n, ok := learning.ParseScoreNumber(item.Metrics["raw_predicted"]); ok {
		return n, true
	}
	return learning.ParseScoreNumber(item.Metrics["predicted"])
}

func knownForecastModel(name string) string {
	name = strings.TrimSpace(strings.ToLower(name))
	name = strings.TrimPrefix(name, "go-fallback-")
	switch name {
	case "naive", "seasonal_naive", "theta", "arima", "holt_winters", "mstl", "croston", "sba", "tsb":
		return name
	default:
		return ""
	}
}

func (s *Service) RememberForecastModel(caseID string, result any) {
	row, ok := result.(map[string]any)
	if !ok || caseID == "" {
		return
	}
	name := knownForecastModel(fmt.Sprint(row["selected"]))
	if name == "" {
		name = knownForecastModel(fmt.Sprint(row["model"]))
	}
	if name == "" {
		return
	}
	_ = s.Host.Save("forecast_model", caseID, map[string]any{"id": caseID, "case_id": caseID, "model": name})
}

func (s *Service) ForecastModelForCase(caseID string) string {
	raw, _ := s.Store().Get("forecast_model", caseID)
	if raw == nil {
		return ""
	}
	return knownForecastModel(fmt.Sprint(raw["model"]))
}

func (s *Service) LoopSpendInWindow(domainID, excludeActionID string) (float64, error) {
	return s.LoopSpendInWindowTx(nil, domainID, excludeActionID)
}

func (s *Service) LoopSpendInWindowTx(tx *sql.Tx, domainID, excludeActionID string) (float64, error) {
	var rows []map[string]any
	var err error
	if tx != nil {
		rows, err = s.Store().FindTx(tx, "canary_action", "domain_id", domainID)
	} else {
		rows, err = s.Host.FindDomain("canary_action", domainID)
	}
	if err != nil {
		return 0, err
	}
	d, _ := s.Host.GetDomain(domainID)
	cfg := NormalizeOutcomeAutonomy(d.OutcomeAutonomy)
	cutoff := s.Clock().Now().Add(-time.Duration(cfg.CostWindowHours) * time.Hour)
	var spent float64
	for _, raw := range rows {
		item, err := decode[map[string]any](raw)
		if err != nil {
			continue
		}
		actionID, _ := item["action_id"].(string)
		if actionID == "" || actionID == excludeActionID {
			continue
		}
		created := fmt.Sprint(item["created_at"])
		if ts, parseErr := time.Parse(clock.RFC3339FixedNano, created); parseErr == nil && ts.Before(cutoff) {
			continue
		}
		if cost, ok := learning.ParseScoreNumber(item["cost_usd"]); ok {
			spent += cost
		}
	}
	return spent, nil
}

func (s *Service) RequireMeasurableAction(d model.Domain, action model.Action) error {
	cfg := NormalizeOutcomeAutonomy(d.OutcomeAutonomy)
	direction := action.HigherIsBetter
	if direction == nil {
		direction = cfg.HigherIsBetter
	}
	if direction == nil {
		return s.Host.Refuse("Execute", "outcome autonomy needs higher_is_better before an action can run")
	}
	if action.PreMetric == nil {
		return s.Host.Refuse("Execute", "outcome autonomy needs a readable "+cfg.MetricField+" metric before an action can run")
	}
	return nil
}

func (s *Service) FindingTypeBelowVerificationFloor(d model.Domain, findingType string) bool {
	if !OutcomeAutonomyOn(d) || findingType == "" {
		return false
	}
	cfg := NormalizeOutcomeAutonomy(d.OutcomeAutonomy)
	policy := s.LoadPolicy(d)
	scores, _ := s.ListOutcomeScores(d.ID, findingType)
	recent := recentScores(scores, cfg.DriftWindow)
	return len(recent) >= cfg.MinScoredOutcomes && meanScore(recent) < policy.VerificationMinScore
}

func (s *Service) ActionReadyToMeasure(cfg model.OutcomeAutonomyConfig, action model.Action) bool {
	stamp := first(action.SentAt, action.CreatedAt)
	ts, err := time.Parse(clock.RFC3339FixedNano, stamp)
	if err != nil {
		return true
	}
	return !s.Clock().Now().Before(ts.Add(time.Duration(cfg.MeasureAfterHours) * time.Hour))
}
