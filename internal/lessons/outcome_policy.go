package lessons

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
)

const (
	// minPolicyHoldout is the fewest outcomes that may judge a policy change.
	minPolicyHoldout = 3
	maxVerification  = 0.95
	verificationStep = 0.05
	keptHoldouts     = 50
)

func holdoutNeeded(cfg model.OutcomeAutonomyConfig) int {
	return max(minPolicyHoldout, (cfg.CalibrationMinSamples+1)/2)
}

// FeedOutcomePolicy lets realized forecasts change the calibration, the model and
// the verification floor. Each change is chosen on the older outcomes and has to
// do strictly better on newer ones that judged nothing before. Without enough of
// those, nothing changes.
func (s *Service) FeedOutcomePolicy(d model.Domain) error {
	s.shared().policyMu.Lock()
	defer s.shared().policyMu.Unlock()
	cfg := NormalizeOutcomeAutonomy(d.OutcomeAutonomy)
	scores, err := s.ListOutcomeScores(d.ID, "")
	if err != nil {
		return err
	}
	current := s.LoadPolicy(d)
	train, holdout := splitOutcomeHoldout(forecastScores(scores), current.Holdouts, cfg)
	if len(holdout) == 0 {
		return nil
	}
	next := current
	var kept, dropped []string
	judge := func(name string, better, tested bool) bool {
		switch {
		case better:
			kept = append(kept, name)
		case tested:
			dropped = append(dropped, name+" did no better on newer outcomes")
		default:
			dropped = append(dropped, name+" could not be tested on enough newer outcomes")
		}
		return better
	}
	need := holdoutNeeded(cfg)
	if scale, ok := calibrationScaleFromScores(train); ok && !near(scale, scaleOf(current)) {
		now, n := calibrationError(d, holdout, scaleOf(current))
		then, _ := calibrationError(d, holdout, scale)
		if judge(fmt.Sprintf("calibration scale %.3f", scale), n >= need && lower(then, now), n >= need) {
			next.CalibrationScale = scale
		}
	}
	if name := bestTrainedModel(d, train, scaleOf(next), cfg.CalibrationMinSamples); name != "" && name != knownForecastModel(current.SelectedModel) {
		now, then, tested := compareModels(d, holdout, knownForecastModel(current.SelectedModel), name, scaleOf(next), need)
		if judge("model "+name, tested && lower(then, now), tested) {
			next.SelectedModel = name
		}
	}
	if floor := verificationFloor(train, current.VerificationMinScore, cfg); !near(floor, current.VerificationMinScore) {
		now, n := floorMistakes(train, holdout, current.VerificationMinScore, cfg)
		then, _ := floorMistakes(train, holdout, floor, cfg)
		if judge(fmt.Sprintf("verification floor %.2f", floor), n >= need && then < now, n >= need) {
			next.VerificationMinScore = floor
		}
	}
	if len(kept)+len(dropped) == 0 {
		// Nothing was judged, so the newer outcomes can still judge something later.
		return nil
	}
	window := model.OutcomeHoldout{FromSeq: holdout[0].Seq, ThroughSeq: holdout[len(holdout)-1].Seq, Outcomes: len(holdout), Result: model.PolicyChangeDiscarded, UsedAt: s.Clock().NowISO()}
	if len(kept) > 0 {
		window.Result = model.PolicyChangeRetained
		next.LastRetainedChange = "newer outcomes confirmed " + strings.Join(kept, ", ")
	}
	if len(dropped) > 0 {
		next.LastDiscardedChange = strings.Join(dropped, "; ")
	}
	next.Holdouts = append(append([]model.OutcomeHoldout{}, current.Holdouts...), window)
	next.Holdouts = next.Holdouts[max(0, len(next.Holdouts)-keptHoldouts):]
	next.UpdatedAt = s.Clock().NowISO()
	if err := s.Host.Save("outcome_policy", next.ID, next); err != nil {
		return err
	}
	return s.AppendOutcomeAudit(model.OutcomeAuditEntry{
		DomainID: d.ID, Kind: "policy_" + window.Result,
		Detail: map[string]any{
			"kept": kept, "discarded": dropped, "scale": next.CalibrationScale, "model": next.SelectedModel, "verification_min_score": next.VerificationMinScore,
			"holdout_from_seq": window.FromSeq, "holdout_through_seq": window.ThroughSeq, "holdout_outcomes": window.Outcomes,
		},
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

// splitOutcomeHoldout puts the newest outcomes that judged nothing yet in the
// holdout and every older one in train. It returns no holdout when there are too
// few, because a score on training data says nothing.
func splitOutcomeHoldout(scores []model.OutcomeScore, used []model.OutcomeHoldout, cfg model.OutcomeAutonomyConfig) (train, holdout []model.OutcomeScore) {
	need := holdoutNeeded(cfg)
	if len(scores) < cfg.CalibrationMinSamples {
		return scores, nil
	}
	through := 0
	for _, window := range used {
		through = max(through, window.ThroughSeq)
	}
	first := sort.Search(len(scores), func(i int) bool { return scores[i].Seq > through })
	// Half of the unused outcomes teach once there are enough of them.
	cut := first + (len(scores)-first)/2
	if len(scores)-cut < need {
		cut = len(scores) - need
	}
	if cut < first || cut < 1 {
		return scores, nil
	}
	return scores[:cut], scores[cut:]
}

func scaleOf(policy model.OutcomePolicy) float64 {
	if policy.CalibrationScale == 0 {
		return 1
	}
	return policy.CalibrationScale
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

// lower asks for a real difference, so a tie never counts as an improvement.
func lower(a, b float64) bool { return a < b-1e-9 }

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
	return min(max(sumActual/sumPredicted, 0.5), 1.5), true
}

// forecastError is how far a calibrated forecast was off, from 0 to 1. It
// reports false when the forecast or the actual value is not a known number.
func forecastError(d model.Domain, item model.OutcomeScore, scale float64) (float64, bool) {
	predicted, pok := rawScorePrediction(item)
	actual, aok := learning.ParseScoreNumber(item.Metrics["actual"])
	if !pok || !aok {
		return 0, false
	}
	spec := learning.ResolveScoreSpec(d, "")
	if spec.Mode != learning.ScoreModeNumeric {
		spec.Mode = learning.ScoreModeNumeric
		spec.Metric = learning.MetricSMAPE
	}
	return 1 - learning.ScoreNumeric(predicted*scale, actual, spec).Score, true
}

func calibrationError(d model.Domain, scores []model.OutcomeScore, scale float64) (float64, int) {
	return meanError(d, scores, scale, func(model.OutcomeScore) bool { return true })
}

func meanError(d model.Domain, scores []model.OutcomeScore, scale float64, counts func(model.OutcomeScore) bool) (float64, int) {
	sum, n := 0.0, 0
	for _, item := range scores {
		if !counts(item) {
			continue
		}
		if miss, ok := forecastError(d, item, scale); ok {
			sum += miss
			n++
		}
	}
	if n == 0 {
		return 0, 0
	}
	return sum / float64(n), n
}

func bestTrainedModel(d model.Domain, train []model.OutcomeScore, scale float64, need int) string {
	names := map[string]bool{}
	for _, item := range train {
		if name := knownForecastModel(item.ModelName); name != "" {
			names[name] = true
		}
	}
	best, least := "", math.Inf(1)
	for _, name := range sortedNames(names) {
		if miss, n := modelError(d, train, name, scale); n >= need && miss < least {
			best, least = name, miss
		}
	}
	return best
}

func sortedNames(names map[string]bool) []string {
	out := make([]string, 0, len(names))
	for name := range names {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func modelError(d model.Domain, scores []model.OutcomeScore, name string, scale float64) (float64, int) {
	return meanError(d, scores, scale, func(item model.OutcomeScore) bool { return knownForecastModel(item.ModelName) == name })
}

// compareModels compares each model on its own held-back forecasts. Without a
// selected model, the candidate has to beat everything else that was used.
func compareModels(d model.Domain, holdout []model.OutcomeScore, selected, candidate string, scale float64, need int) (now, then float64, tested bool) {
	then, n := modelError(d, holdout, candidate, scale)
	now, m := meanError(d, holdout, scale, func(item model.OutcomeScore) bool {
		name := knownForecastModel(item.ModelName)
		return name == selected && selected != "" || selected == "" && name != candidate
	})
	return now, then, n >= need && m >= need
}

// floorMistakes counts how often a verification floor would have been wrong. The
// floor holds a finding type to canary caps when its recent mean is below it, so
// it is right when the next outcome is then below the promotion score, and when
// a type above it goes on doing well. Each outcome is judged on earlier ones.
func floorMistakes(before, scores []model.OutcomeScore, floor float64, cfg model.OutcomeAutonomyConfig) (mistakes, judged int) {
	past := map[string][]model.OutcomeScore{}
	for _, item := range before {
		past[item.FindingType] = append(past[item.FindingType], item)
	}
	for _, item := range scores {
		recent := recentScores(past[item.FindingType], cfg.DriftWindow)
		if len(recent) >= min(cfg.MinScoredOutcomes, cfg.DriftWindow) {
			judged++
			if (meanScore(recent) >= floor) != (item.Score >= cfg.PromoteScore) {
				mistakes++
			}
		}
		past[item.FindingType] = append(past[item.FindingType], item)
	}
	return mistakes, judged
}

// verificationFloor is the floor that would have made the fewest mistakes in
// training. The configured floor is the lowest it can be, so outcomes never
// loosen what the owner set, and equals keep the current one.
func verificationFloor(train []model.OutcomeScore, current float64, cfg model.OutcomeAutonomyConfig) float64 {
	best := current
	least, judged := floorMistakes(nil, train, current, cfg)
	if judged == 0 {
		return current
	}
	for floor := cfg.VerificationMinScore; floor <= maxVerification+1e-9; floor += verificationStep {
		if mistakes, _ := floorMistakes(nil, train, floor, cfg); mistakes < least {
			best, least = floor, mistakes
		}
	}
	return math.Round(best*1e6) / 1e6
}
