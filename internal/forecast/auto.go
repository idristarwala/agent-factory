package forecast

import (
	"fmt"
	"math"
	"strings"
)

// autoCandidates are the go-fallback models that auto may choose.
// naive repeats the last observation, the same-as-today baseline.
var autoCandidates = []string{"naive", "seasonal_naive", "theta", "arima", "holt_winters", "mstl"}

// AutoChoice is the model auto picked from the series' own history.
type AutoChoice struct {
	Model  string             `json:"model"`
	Reason string             `json:"reason"`
	Scores map[string]float64 `json:"scores,omitempty"`
	Folds  int                `json:"folds"`
	Metric string             `json:"metric"`
}

func isAutoModel(model string) bool {
	model = strings.TrimSpace(model)
	return model == "" || model == "<nil>" || model == "auto"
}

func naiveForecast(history []float64, horizon int) []float64 {
	return SeasonalNaive(history, horizon, 1)
}

func forecastCandidate(model string, history []float64, horizon, period int, periods []int) []float64 {
	if model == "naive" {
		return naiveForecast(history, horizon)
	}
	return forecastModel(model, history, horizon, period, periods)
}

// ChooseAutoModel backtests the go-fallback models on recent history and
// returns the one with the lowest recency-weighted MAE. Short series that
// cannot support two training folds fall back to repeating the last value.
// nonNegative must match the forecasts the caller will return: score clipped
// points only when the returned forecast is clipped.
func ChooseAutoModel(history, inventory []float64, horizon, period int, nonNegative bool) AutoChoice {
	if horizon < 1 {
		horizon = 1
	}
	// period <= 0 means the caller omitted it. Detect from each training fold
	// only, so held-out observations cannot choose the seasonal period.
	choice := AutoChoice{Metric: "mae", Scores: map[string]float64{}}
	minTrain := max(6, horizon+2)
	origins := autoOrigins(history, horizon, minTrain)
	var stock []float64
	if len(inventory) == len(history) {
		stock = inventory
	}
	var scored []int
	for _, end := range origins {
		_, actual := inventoryFold(history, inventory, end, horizon)
		kept, _, _ := observedHoldout(actual, actual, history, stock, end)
		if len(kept) > 0 {
			scored = append(scored, end)
		}
	}
	choice.Folds = len(scored)
	if len(scored) == 0 {
		choice.Model = "naive"
		choice.Reason = fmt.Sprintf("series of %d points is too short for a reliable backtest at horizon %d; repeating the last value", len(history), horizon)
		return choice
	}

	best := ""
	bestScore := math.Inf(1)
	weightSum := 0.0
	weighted := map[string]float64{}
	for i, end := range scored {
		weight := float64(len(scored) - i) // most recent scored origin first
		weightSum += weight
		train, actual := inventoryFold(history, inventory, end, horizon)
		foldPeriod := period
		if foldPeriod <= 0 {
			foldPeriod = DetectPeriod(train)
		}
		periods := DetectPeriods(train)
		for _, model := range autoCandidates {
			pred := forecastCandidate(model, train, horizon, foldPeriod, periods)
			if nonNegative {
				pred = clipNonNeg(pred)
			}
			scoredActual, scoredPred, _ := observedHoldout(actual, pred, history, stock, end)
			weighted[model] += weight * mae(scoredActual, scoredPred)
		}
	}
	for _, model := range autoCandidates {
		score := weighted[model] / weightSum
		choice.Scores[model] = round6(score)
		if score < bestScore-1e-12 {
			bestScore = score
			best = model
		}
	}
	if len(scored) < 2 {
		choice.Model = "naive"
		choice.Reason = fmt.Sprintf("series of %d points is too short for a reliable backtest at horizon %d; repeating the last value", len(history), horizon)
		return choice
	}
	if best == "" {
		best = "naive"
		bestScore = 0
	}
	choice.Model = best
	hw := choice.Scores["holt_winters"]
	choice.Reason = fmt.Sprintf("lowest recency-weighted rolling-origin MAE %.4f across %d folds; holt_winters scored %.4f", bestScore, choice.Folds, hw)
	return choice
}

func autoOrigins(history []float64, horizon, minTrain int) []int {
	var origins []int
	for o := 0; o < 3; o++ {
		end := len(history) - horizon - o*horizon
		if end < minTrain || end+horizon > len(history) {
			break
		}
		origins = append(origins, end)
	}
	return origins
}

func mae(actual, pred []float64) float64 {
	n := min(len(actual), len(pred))
	if n == 0 {
		return math.Inf(1)
	}
	s := 0.0
	for i := 0; i < n; i++ {
		s += math.Abs(actual[i] - pred[i])
	}
	return s / float64(n)
}

// inventoryFold imputes one training window from that window's own sales and
// stock, and returns the observed holdout. Later inventory never rewrites an
// earlier fold, and the score is against the sales that were actually seen.
func inventoryFold(observed, inventory []float64, end, horizon int) (train, actual []float64) {
	train = observed[:end]
	if len(inventory) == len(observed) {
		filled, _, _ := ImputeStockouts(observed[:end], inventory[:end])
		train = filled
	}
	if horizon < 0 {
		horizon = 0
	}
	if end+horizon > len(observed) {
		actual = observed[end:]
	} else {
		actual = observed[end : end+horizon]
	}
	return train, actual
}

func resolveForecastModel(requested string, history, inventory []float64, horizon, period int, nonNegative bool) (string, *AutoChoice) {
	if !isAutoModel(requested) {
		return requested, nil
	}
	choice := ChooseAutoModel(history, inventory, horizon, period, nonNegative)
	return choice.Model, &choice
}
