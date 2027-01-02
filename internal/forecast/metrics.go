package forecast

import "math"

// MASE is mean absolute scaled error versus in-sample seasonal naive.
func MASE(actual, forecast, history []float64, period int) float64 {
	if period < 1 {
		period = 1
	}
	if len(actual) == 0 {
		return 0
	}
	scale := 0.0
	n := 0
	for i := period; i < len(history); i++ {
		scale += math.Abs(history[i] - history[i-period])
		n++
	}
	if n == 0 || scale == 0 {
		scale = 1
		n = 1
	} else {
		scale /= float64(n)
	}
	err := 0.0
	m := min(len(actual), len(forecast))
	for i := 0; i < m; i++ {
		err += math.Abs(actual[i] - forecast[i])
	}
	if m == 0 {
		return 0
	}
	return (err / float64(m)) / scale
}

// WAPE is weighted absolute percentage error.
func WAPE(actual, forecast []float64) float64 {
	num, den := 0.0, 0.0
	m := min(len(actual), len(forecast))
	for i := 0; i < m; i++ {
		num += math.Abs(actual[i] - forecast[i])
		den += math.Abs(actual[i])
	}
	if den == 0 {
		if num == 0 {
			return 0
		}
		return num
	}
	return num / den
}

// Pinball is the quantile loss at level q.
func Pinball(actual, pred []float64, q float64) float64 {
	m := min(len(actual), len(pred))
	if m == 0 {
		return 0
	}
	s := 0.0
	for i := 0; i < m; i++ {
		d := actual[i] - pred[i]
		if d >= 0 {
			s += q * d
		} else {
			s += (q - 1) * d
		}
	}
	return s / float64(m)
}

// WQL averages pinball loss across quantiles and scales by sum |y|.
func WQL(actual []float64, quantiles map[float64][]float64) float64 {
	if len(actual) == 0 || len(quantiles) == 0 {
		return 0
	}
	den := 0.0
	for _, y := range actual {
		den += math.Abs(y)
	}
	if den == 0 {
		den = 1
	}
	s := 0.0
	k := 0
	for q, pred := range quantiles {
		s += Pinball(actual, pred, q) * float64(len(actual))
		k++
	}
	if k == 0 {
		return 0
	}
	return (2 * s / float64(k)) / den
}

// CRPSFromQuantiles approximates CRPS as twice the average pinball loss, so a
// point forecast scores its absolute error.
func CRPSFromQuantiles(actual []float64, quantiles map[float64][]float64) float64 {
	if len(quantiles) == 0 {
		return 0
	}
	s := 0.0
	for q, pred := range quantiles {
		s += Pinball(actual, pred, q)
	}
	return 2 * s / float64(len(quantiles))
}

// Winkler is the interval score at coverage 1-alpha.
func Winkler(actual, lo, hi []float64, alpha float64) float64 {
	m := min(len(actual), min(len(lo), len(hi)))
	if m == 0 {
		return 0
	}
	s := 0.0
	for i := 0; i < m; i++ {
		width := hi[i] - lo[i]
		score := width
		if actual[i] < lo[i] {
			score += (2 / alpha) * (lo[i] - actual[i])
		} else if actual[i] > hi[i] {
			score += (2 / alpha) * (actual[i] - hi[i])
		}
		s += score
	}
	return s / float64(m)
}

// Coverage is the fraction of actuals inside [lo, hi].
func Coverage(actual, lo, hi []float64) float64 {
	m := min(len(actual), min(len(lo), len(hi)))
	if m == 0 {
		return 0
	}
	hit := 0
	for i := 0; i < m; i++ {
		if actual[i] >= lo[i] && actual[i] <= hi[i] {
			hit++
		}
	}
	return float64(hit) / float64(m)
}

// WRMSSE is a simplified hierarchical WRMSSE using per-series RMSSE and weights.
func WRMSSE(levels []WRMSSELevel) float64 {
	if len(levels) == 0 {
		return 0
	}
	wsum, s := 0.0, 0.0
	for _, lv := range levels {
		rmsse := RMSSE(lv.Actual, lv.Forecast, lv.History, lv.Period)
		w := lv.Weight
		if w <= 0 {
			w = 1
		}
		s += w * rmsse
		wsum += w
	}
	if wsum == 0 {
		return 0
	}
	return s / wsum
}

// WRMSSELevel is one hierarchy node contribution.
type WRMSSELevel struct {
	History  []float64
	Actual   []float64
	Forecast []float64
	Period   int
	Weight   float64
}

// RMSSE is root mean squared scaled error.
func RMSSE(actual, forecast, history []float64, period int) float64 {
	if period < 1 {
		period = 1
	}
	scale := 0.0
	n := 0
	for i := period; i < len(history); i++ {
		d := history[i] - history[i-period]
		scale += d * d
		n++
	}
	if n == 0 || scale == 0 {
		scale = 1
	} else {
		scale /= float64(n)
	}
	m := min(len(actual), len(forecast))
	if m == 0 {
		return 0
	}
	sse := 0.0
	for i := 0; i < m; i++ {
		d := actual[i] - forecast[i]
		sse += d * d
	}
	return math.Sqrt((sse / float64(m)) / scale)
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
