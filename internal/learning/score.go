package learning

import (
	"fmt"
	"math"
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
)

const (
	ScoreModeExact   = "exact"
	ScoreModeNumeric = "numeric"

	MetricMAE     = "mae"
	MetricMAPE    = "mape"
	MetricRMSE    = "rmse"
	MetricWAPE    = "wape"
	MetricSMAPE   = "smape"
	MetricMASE    = "mase"
	MetricPinball = "pinball"
)

// NumericScore is a bounded [0,1] score plus the raw error metrics.
type NumericScore struct {
	Score     float64            `json:"score"`
	Metric    string             `json:"metric"`
	Error     float64            `json:"error"`
	AbsError  float64            `json:"abs_error"`
	Forecast  float64            `json:"forecast"`
	Actual    float64            `json:"actual"`
	WithinTol bool               `json:"within_tolerance"`
	Skipped   bool               `json:"skipped,omitempty"`
	Reason    string             `json:"reason,omitempty"`
	Metrics   map[string]float64 `json:"metrics,omitempty"`
}

// ScoreSpec is the resolved scoring configuration for a domain or field.
type ScoreSpec struct {
	Mode          string
	Metric        string
	AbsTolerance  float64
	RelTolerance  float64
	Scale         float64
	Quantile      float64
	CensorPolicy  string
	MissingPolicy string
}

func finite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func clamp01(v float64) float64 {
	if !finite(v) {
		return 0
	}
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// ResolveScoreSpec returns the scoring configuration for a domain field.
// Empty mode keeps exact matching so existing domains stay unchanged.
func ResolveScoreSpec(d model.Domain, field string) ScoreSpec {
	spec := ScoreSpec{Mode: ScoreModeExact, Metric: MetricSMAPE, Scale: 1, Quantile: 0.5, CensorPolicy: "exclude", MissingPolicy: "zero"}
	applyScoreConfig(&spec, d.Scoring)
	if field != "" {
		for _, item := range d.AnswerFields {
			if item.Name == field {
				applyScoreConfig(&spec, item.Scoring)
				if spec.Mode == ScoreModeExact && strings.EqualFold(item.Type, "number") && d.Scoring != nil && strings.EqualFold(d.Scoring.Mode, ScoreModeNumeric) {
					spec.Mode = ScoreModeNumeric
				}
				break
			}
		}
	} else if spec.Mode == "" {
		spec.Mode = ScoreModeExact
	}
	if spec.Mode == "" {
		spec.Mode = ScoreModeExact
	}
	if spec.Metric == "" {
		spec.Metric = MetricSMAPE
	}
	if spec.Scale <= 0 || !finite(spec.Scale) {
		spec.Scale = 1
	}
	if spec.Quantile <= 0 || spec.Quantile >= 1 || !finite(spec.Quantile) {
		spec.Quantile = 0.5
	}
	return spec
}

func applyScoreConfig(spec *ScoreSpec, cfg *model.ScoringConfig) {
	if cfg == nil {
		return
	}
	if mode := strings.ToLower(strings.TrimSpace(cfg.Mode)); mode != "" {
		spec.Mode = mode
	}
	if metric := strings.ToLower(strings.TrimSpace(cfg.Metric)); metric != "" {
		spec.Metric = metric
	}
	if cfg.AbsTolerance != nil && finite(*cfg.AbsTolerance) {
		spec.AbsTolerance = math.Abs(*cfg.AbsTolerance)
	}
	if cfg.RelTolerance != nil && finite(*cfg.RelTolerance) {
		spec.RelTolerance = math.Abs(*cfg.RelTolerance)
	}
	if cfg.Scale != nil && finite(*cfg.Scale) && *cfg.Scale > 0 {
		spec.Scale = *cfg.Scale
	}
	if cfg.Quantile != nil {
		spec.Quantile = *cfg.Quantile
	}
	if cfg.CensorPolicy != "" {
		spec.CensorPolicy = strings.ToLower(strings.TrimSpace(cfg.CensorPolicy))
	}
	if cfg.MissingPolicy != "" {
		spec.MissingPolicy = strings.ToLower(strings.TrimSpace(cfg.MissingPolicy))
	}
}

// NumericScoringEnabled reports whether any domain or field uses numeric scoring.
func NumericScoringEnabled(d model.Domain) bool {
	if d.Scoring != nil && strings.EqualFold(d.Scoring.Mode, ScoreModeNumeric) {
		return true
	}
	for _, field := range d.AnswerFields {
		if field.Scoring != nil && strings.EqualFold(field.Scoring.Mode, ScoreModeNumeric) {
			return true
		}
	}
	return false
}

// ScoreNumeric compares a forecast with an actual value using the configured metric.
func ScoreNumeric(forecast, actual any, spec ScoreSpec) NumericScore {
	out := NumericScore{Metric: spec.Metric, Metrics: map[string]float64{}}
	f, fok := numericAnswer(forecast)
	a, aok := numericAnswer(actual)
	if !fok || !aok || !finite(f) || !finite(a) {
		if spec.MissingPolicy == "skip" {
			out.Skipped = true
			out.Reason = "missing or non-numeric value"
			return out
		}
		out.Score = 0
		out.Reason = "missing or non-numeric value"
		return out
	}
	out.Forecast = f
	out.Actual = a
	abs := math.Abs(f - a)
	out.AbsError = abs
	out.Metrics["mae"] = abs
	out.Metrics["rmse"] = abs
	out.Metrics["mape"] = mape(f, a)
	out.Metrics["smape"] = smape(f, a)
	out.Metrics["wape"] = mape(f, a)
	out.Metrics["pinball"] = pinball(f, a, spec.Quantile)

	if withinTolerance(f, a, spec) {
		out.WithinTol = true
		out.Score = 1
		out.Error = metricError(spec, f, a, abs)
		return out
	}
	err := metricError(spec, f, a, abs)
	out.Error = err
	out.Score = boundedScore(err, spec, a)
	return out
}

func withinTolerance(forecast, actual float64, spec ScoreSpec) bool {
	abs := math.Abs(forecast - actual)
	if spec.AbsTolerance > 0 && abs <= spec.AbsTolerance {
		return true
	}
	if spec.RelTolerance > 0 {
		denom := math.Abs(actual)
		if denom == 0 {
			return abs == 0
		}
		if abs/denom <= spec.RelTolerance {
			return true
		}
	}
	return abs == 0
}

func metricError(spec ScoreSpec, forecast, actual, abs float64) float64 {
	switch spec.Metric {
	case MetricMAE, MetricRMSE:
		return abs
	case MetricMAPE, MetricWAPE:
		return mape(forecast, actual)
	case MetricMASE:
		scale := spec.Scale
		if scale <= 0 {
			scale = 1
		}
		return abs / scale
	case MetricPinball:
		return pinball(forecast, actual, spec.Quantile)
	default:
		return smape(forecast, actual)
	}
}

func boundedScore(err float64, spec ScoreSpec, actual float64) float64 {
	if !finite(err) {
		return 0
	}
	switch spec.Metric {
	case MetricMAE, MetricRMSE, MetricPinball:
		scale := spec.Scale
		if scale <= 0 {
			scale = math.Max(math.Abs(actual), 1)
		}
		return clamp01(1 / (1 + err/scale))
	default:
		// Relative metrics, MASE included, are already on a roughly [0, +inf) scale.
		return clamp01(1 / (1 + err))
	}
}

func mape(forecast, actual float64) float64 {
	denom := math.Abs(actual)
	if denom == 0 {
		if forecast == 0 {
			return 0
		}
		// Zero actuals cannot use a percentage of actual; fall back to a unit scale.
		return math.Abs(forecast - actual)
	}
	return math.Abs(forecast-actual) / denom
}

func smape(forecast, actual float64) float64 {
	denom := math.Abs(forecast) + math.Abs(actual)
	if denom == 0 {
		return 0
	}
	return 2 * math.Abs(forecast-actual) / denom
}

func pinball(forecast, actual, quantile float64) float64 {
	diff := actual - forecast
	if diff >= 0 {
		return quantile * diff
	}
	return (quantile - 1) * diff
}

// AggregateNumeric computes corpus metrics from paired forecasts and actuals.
func AggregateNumeric(forecasts, actuals []float64, spec ScoreSpec) map[string]float64 {
	n := len(forecasts)
	if n == 0 || n != len(actuals) {
		return map[string]float64{}
	}
	var absSum, sqSum, apeSum, sapeSum, pinSum, actualAbs float64
	used := 0
	for i := 0; i < n; i++ {
		f, a := forecasts[i], actuals[i]
		if !finite(f) || !finite(a) {
			continue
		}
		abs := math.Abs(f - a)
		absSum += abs
		sqSum += abs * abs
		apeSum += mape(f, a)
		sapeSum += smape(f, a)
		pinSum += pinball(f, a, spec.Quantile)
		actualAbs += math.Abs(a)
		used++
	}
	if used == 0 {
		return map[string]float64{}
	}
	mae := absSum / float64(used)
	rmse := math.Sqrt(sqSum / float64(used))
	wape := 0.0
	if actualAbs > 0 {
		wape = absSum / actualAbs
	} else if absSum > 0 {
		wape = absSum
	}
	scale := spec.Scale
	if scale <= 0 {
		scale = 1
	}
	return map[string]float64{
		"mae":     mae,
		"rmse":    rmse,
		"mape":    apeSum / float64(used),
		"smape":   sapeSum / float64(used),
		"wape":    wape,
		"mase":    mae / scale,
		"pinball": pinSum / float64(used),
		"n":       float64(used),
	}
}

// ScoreAnswerConfigured scores one answer, using numeric closeness when enabled.
func ScoreAnswerConfigured(d model.Domain, field string, kind model.AnswerKind, answer, correct any, cannot, person float64, correctIsPerson bool) float64 {
	if kind == model.AnswerCannotAnswer || correctIsPerson {
		return ScoreAnswer(kind, answer, correct, cannot, person, correctIsPerson)
	}
	spec := ResolveScoreSpec(d, field)
	if spec.Mode != ScoreModeNumeric {
		return ScoreAnswer(kind, answer, correct, cannot, person, correctIsPerson)
	}
	got := ScoreNumeric(answer, correct, spec)
	if got.Skipped {
		return 0
	}
	return got.Score
}

// MixOrExact scores a structured or scalar answer with the domain configuration.
func MixOrExact(d model.Domain, answer, truth any) float64 {
	if NumericScoringEnabled(d) && len(d.AnswerFields) > 0 {
		got, _ := answer.(map[string]any)
		want, _ := truth.(map[string]any)
		score, _ := MixFieldScores(d, got, want)
		return score
	}
	if len(d.AnswerFields) > 0 {
		got, _ := answer.(map[string]any)
		want, _ := truth.(map[string]any)
		matched := 0
		for _, field := range d.AnswerFields {
			if FieldValuesEqual(field, got[field.Name], want[field.Name]) {
				matched++
			}
		}
		return float64(matched) / float64(len(d.AnswerFields))
	}
	if NumericScoringEnabled(d) {
		return ScoreAnswerConfigured(d, "", model.AnswerGiven, answer, truth, d.CannotAnswerScore, d.PersonMustDecideScore, false)
	}
	return ScoreAnswer(model.AnswerGiven, answer, truth, d.CannotAnswerScore, d.PersonMustDecideScore, false)
}

// MixFieldScores averages per-field scores, using numeric scoring on configured fields.
func MixFieldScores(d model.Domain, got, want map[string]any) (float64, map[string]any) {
	if len(d.AnswerFields) == 0 {
		return 0, nil
	}
	var total float64
	details := map[string]any{}
	for _, field := range d.AnswerFields {
		spec := ResolveScoreSpec(d, field.Name)
		var score float64
		if spec.Mode == ScoreModeNumeric {
			ns := ScoreNumeric(got[field.Name], want[field.Name], spec)
			score = ns.Score
			details[field.Name] = ns
		} else if FieldValuesEqual(field, got[field.Name], want[field.Name]) {
			score = 1
		}
		total += score
	}
	return total / float64(len(d.AnswerFields)), details
}

// FieldValuesEqual compares one answer field, ignoring order when the domain
// marks the field as an unordered list.
func FieldValuesEqual(field model.AnswerField, got, want any) bool {
	if field.Unordered {
		return UnorderedEqual(got, want)
	}
	return AnswersEqual(got, want) || scalarNumericEqual(got, want)
}

// FieldByName returns the declared answer field, if any.
func FieldByName(d model.Domain, name string) (model.AnswerField, bool) {
	for _, field := range d.AnswerFields {
		if field.Name == name {
			return field, true
		}
	}
	return model.AnswerField{}, false
}

// UnorderedEqual treats two list values as equal when they contain the same
// items, regardless of order. Non-lists fall back to exact comparison.
func UnorderedEqual(a, b any) bool {
	left, lok := asList(a)
	right, rok := asList(b)
	if !lok || !rok {
		return AnswersEqual(a, b) || scalarNumericEqual(a, b)
	}
	if len(left) != len(right) {
		return false
	}
	used := make([]bool, len(right))
	for _, item := range left {
		found := false
		for i, other := range right {
			if used[i] {
				continue
			}
			if AnswersEqual(item, other) || scalarNumericEqual(item, other) {
				used[i] = true
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func asList(v any) ([]any, bool) {
	switch t := v.(type) {
	case []any:
		return t, true
	case []string:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = item
		}
		return out, true
	default:
		return nil, false
	}
}

// FieldHarmFromReplay counts, for each answer field, how many held-out cases
// got worse or better after the candidate lesson.
func FieldHarmFromReplay(d model.Domain, replay map[string]any) map[string]any {
	out := map[string]any{}
	if len(d.AnswerFields) == 0 || len(replay) == 0 {
		return out
	}
	type counts struct {
		Broken    int `json:"broken"`
		Fixed     int `json:"fixed"`
		Unchanged int `json:"unchanged"`
	}
	stats := map[string]*counts{}
	for _, field := range d.AnswerFields {
		stats[field.Name] = &counts{}
	}
	for _, raw := range replay {
		row, _ := raw.(map[string]any)
		if row == nil {
			continue
		}
		truth := row["ground_truth"]
		baseAnswers, _ := row["baseline_answers"].([]any)
		candAnswers, _ := row["candidate_answers"].([]any)
		if len(baseAnswers) == 0 || len(candAnswers) == 0 {
			continue
		}
		want, _ := truth.(map[string]any)
		base, _ := baseAnswers[len(baseAnswers)-1].(map[string]any)
		cand, _ := candAnswers[len(candAnswers)-1].(map[string]any)
		if want == nil {
			continue
		}
		for _, field := range d.AnswerFields {
			before := FieldValuesEqual(field, base[field.Name], want[field.Name])
			after := FieldValuesEqual(field, cand[field.Name], want[field.Name])
			switch {
			case before && !after:
				stats[field.Name].Broken++
			case !before && after:
				stats[field.Name].Fixed++
			default:
				stats[field.Name].Unchanged++
			}
		}
	}
	for name, item := range stats {
		out[name] = map[string]any{"broken": item.Broken, "fixed": item.Fixed, "unchanged": item.Unchanged}
	}
	return out
}

func scalarNumericEqual(a, b any) bool {
	af, aok := numericAnswer(a)
	bf, bok := numericAnswer(b)
	return aok && bok && af == bf
}

// ParseScoreNumber extracts a finite float from common encodings.
func ParseScoreNumber(v any) (float64, bool) {
	n, ok := numericAnswer(v)
	if !ok {
		if s, isString := v.(string); isString {
			var parsed float64
			_, err := fmt.Sscan(strings.TrimSpace(s), &parsed)
			if err != nil {
				return 0, false
			}
			n, ok = parsed, true
		}
	}
	if !ok || !finite(n) {
		return 0, false
	}
	return n, true
}
