package publicbench

import (
	"fmt"
	"math"
	"sort"
)

// Point is one timestamped value.
type Point struct {
	SeriesID  string  `json:"series_id"`
	Timestamp string  `json:"timestamp"`
	Value     float64 `json:"value"`
	Score     float64 `json:"score,omitempty"`
	Label     int     `json:"label,omitempty"`
}

func finite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

// AUROC is the Mann-Whitney rank statistic.
func AUROC(scores []float64, labels []int) (float64, error) {
	if len(scores) != len(labels) || len(scores) == 0 {
		return 0, fmt.Errorf("scores and labels must be aligned and non-empty")
	}
	var pos, neg []float64
	for i, s := range scores {
		if !finite(s) {
			return 0, fmt.Errorf("NaN score")
		}
		if labels[i] == 1 {
			pos = append(pos, s)
		} else {
			neg = append(neg, s)
		}
	}
	if len(pos) == 0 || len(neg) == 0 {
		return 0.5, nil
	}
	wins := 0.0
	for _, p := range pos {
		for _, n := range neg {
			if p > n {
				wins++
			} else if p == n {
				wins += 0.5
			}
		}
	}
	return wins / float64(len(pos)*len(neg)), nil
}

// AUPRC is average precision. Rows with the same score are counted together,
// because nothing ranks one above another.
func AUPRC(scores []float64, labels []int) (float64, error) {
	if len(scores) != len(labels) || len(scores) == 0 {
		return 0, fmt.Errorf("scores and labels must be aligned and non-empty")
	}
	type pair struct {
		s float64
		y int
	}
	rows := make([]pair, len(scores))
	pos := 0
	for i := range scores {
		if !finite(scores[i]) {
			return 0, fmt.Errorf("NaN score")
		}
		rows[i] = pair{scores[i], labels[i]}
		if labels[i] == 1 {
			pos++
		}
	}
	if pos == 0 {
		return 0, nil
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].s > rows[j].s })
	hit, auc := 0, 0.0
	for i := 0; i < len(rows); {
		end, tied := i, 0
		for ; end < len(rows) && rows[end].s == rows[i].s; end++ {
			if rows[end].y == 1 {
				tied++
			}
		}
		hit += tied
		auc += float64(tied) * float64(hit) / float64(end)
		i = end
	}
	return auc / float64(pos), nil
}

func expandLabels(labels []int, window int) []int {
	out := append([]int(nil), labels...)
	if window <= 0 {
		return out
	}
	for i, y := range labels {
		if y != 1 {
			continue
		}
		for d := 1; d <= window; d++ {
			if i-d >= 0 {
				out[i-d] = 1
			}
			if i+d < len(out) {
				out[i+d] = 1
			}
		}
	}
	return out
}

// VUSROC averages AUROC over label-expansion windows, matching the TSB-AD range metric.
func VUSROC(scores []float64, labels []int, maxWindow int) (float64, error) {
	if maxWindow < 0 {
		maxWindow = 0
	}
	sum := 0.0
	for w := 0; w <= maxWindow; w++ {
		auc, err := AUROC(scores, expandLabels(labels, w))
		if err != nil {
			return 0, err
		}
		sum += auc
	}
	return sum / float64(maxWindow+1), nil
}

// VUSPR averages AUPRC over label-expansion windows.
func VUSPR(scores []float64, labels []int, maxWindow int) (float64, error) {
	if maxWindow < 0 {
		maxWindow = 0
	}
	sum := 0.0
	for w := 0; w <= maxWindow; w++ {
		auc, err := AUPRC(scores, expandLabels(labels, w))
		if err != nil {
			return 0, err
		}
		sum += auc
	}
	return sum / float64(maxWindow+1), nil
}

// SeriesForecast is one hierarchical M5-style series.
type SeriesForecast struct {
	ID        string               `json:"id"`
	Level     string               `json:"level"`
	Train     []float64            `json:"train"`
	Actual    []float64            `json:"actual"`
	Point     []float64            `json:"point"`
	Quantiles map[string][]float64 `json:"quantiles,omitempty"`
	Weight    float64              `json:"weight"`
}

func rmsse(train, actual, point []float64) (float64, error) {
	if len(actual) == 0 || len(actual) != len(point) {
		return 0, fmt.Errorf("forecast horizon mismatch")
	}
	if len(train) < 2 {
		return 0, fmt.Errorf("need at least two training points")
	}
	num := 0.0
	for i := range actual {
		if !finite(actual[i]) || !finite(point[i]) {
			return 0, fmt.Errorf("NaN forecast")
		}
		d := actual[i] - point[i]
		num += d * d
	}
	num /= float64(len(actual))
	den := 0.0
	for i := 1; i < len(train); i++ {
		d := train[i] - train[i-1]
		den += d * d
	}
	den /= float64(len(train) - 1)
	if den == 0 {
		if num == 0 {
			return 0, nil
		}
		return math.Inf(1), nil
	}
	return math.Sqrt(num / den), nil
}

// WRMSSE is the M5 weighted RMSSE.
func WRMSSE(series []SeriesForecast) (float64, error) {
	if len(series) == 0 {
		return 0, fmt.Errorf("no series")
	}
	sumW, acc := 0.0, 0.0
	for _, s := range series {
		v, err := rmsse(s.Train, s.Actual, s.Point)
		if err != nil {
			return 0, err
		}
		w := s.Weight
		if w <= 0 {
			w = 1
		}
		sumW += w
		acc += w * v
	}
	return acc / sumW, nil
}

func pinball(actual, pred, q float64) float64 {
	if actual >= pred {
		return q * (actual - pred)
	}
	return (1 - q) * (pred - actual)
}

// WSPL is the M5 weighted scaled pinball loss across the standard quantiles.
func WSPL(series []SeriesForecast) (float64, error) {
	qs := []float64{0.005, 0.025, 0.165, 0.25, 0.5, 0.75, 0.835, 0.975, 0.995}
	if len(series) == 0 {
		return 0, fmt.Errorf("no series")
	}
	sumW, acc := 0.0, 0.0
	for _, s := range series {
		if len(s.Quantiles) == 0 {
			return 0, fmt.Errorf("series %s missing quantile forecasts", s.ID)
		}
		scale := 0.0
		for i := 1; i < len(s.Train); i++ {
			scale += math.Abs(s.Train[i] - s.Train[i-1])
		}
		if len(s.Train) > 1 {
			scale /= float64(len(s.Train) - 1)
		}
		if scale == 0 {
			scale = 1
		}
		loss := 0.0
		n := 0
		for _, q := range qs {
			key := fmt.Sprintf("%.3f", q)
			preds := s.Quantiles[key]
			if len(preds) != len(s.Actual) {
				// also accept unpadded keys such as 0.5
				preds = s.Quantiles[fmt.Sprintf("%g", q)]
			}
			if len(preds) != len(s.Actual) {
				return 0, fmt.Errorf("series %s missing quantile %s", s.ID, key)
			}
			for i := range s.Actual {
				if !finite(s.Actual[i]) || !finite(preds[i]) {
					return 0, fmt.Errorf("NaN quantile forecast")
				}
				loss += pinball(s.Actual[i], preds[i], q)
				n++
			}
		}
		w := s.Weight
		if w <= 0 {
			w = 1
		}
		sumW += w
		acc += w * (loss / float64(n) / scale)
	}
	return acc / sumW, nil
}

// PassHatK is the tau-bench pass^k: a task counts only when every one of k trials succeeds.
func PassHatK(taskTrials [][]bool) float64 {
	if len(taskTrials) == 0 {
		return 0
	}
	pass := 0
	for _, trials := range taskTrials {
		if len(trials) == 0 {
			continue
		}
		ok := true
		for _, t := range trials {
			if !t {
				ok = false
				break
			}
		}
		if ok {
			pass++
		}
	}
	return float64(pass) / float64(len(taskTrials))
}
