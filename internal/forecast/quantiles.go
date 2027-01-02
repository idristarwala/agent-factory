package forecast

import (
	"fmt"
	"math"
	"sort"
)

// What a set of quantiles was measured on.
const (
	quantilesBacktest = "backtest_errors"
	quantilesInSample = "fitted_errors"
	quantilesNormal   = "normal_approximation"
	minSpreadErrors   = 20
)

// stepError is actual minus forecast, a number of steps after the origin.
type stepError struct {
	step int
	size float64
}

// errorSpread turns past forecast errors into quantiles. High and low errors
// are kept apart, so a range can reach further up than down, as demand does.
type errorSpread struct {
	growth []float64 // typical error at each step
	pool   []float64 // errors divided by the typical error of their step, sorted
}

func newErrorSpread(errors []stepError, horizon int) errorSpread {
	sum, count := make([]float64, horizon), make([]float64, horizon)
	for _, e := range errors {
		sum[e.step] += e.size * e.size
		count[e.step]++
	}
	out := errorSpread{growth: make([]float64, horizon)}
	known := -1
	for h := range out.growth {
		if count[h] >= 5 || h == 0 && count[h] > 0 {
			out.growth[h] = math.Sqrt(sum[h] / count[h])
			known = h
		}
		if h == 0 {
			continue
		}
		if known != h && known >= 0 {
			// Nothing was measured this far ahead, so let the error grow.
			out.growth[h] = out.growth[known] * math.Sqrt(float64(h+1)/float64(known+1))
		}
		// A step further ahead is not easier to forecast.
		out.growth[h] = math.Max(out.growth[h], out.growth[h-1])
	}
	for _, e := range errors {
		if g := out.growth[e.step]; g > 0 {
			out.pool = append(out.pool, e.size/g)
		}
	}
	sort.Float64s(out.pool)
	return out
}

// at returns the error that a share q of past errors did not exceed, with the
// small-sample step of conformal prediction that moves it outward.
func (s errorSpread) at(q float64) float64 {
	n := len(s.pool)
	if n == 0 {
		return 0
	}
	rank := int(math.Ceil(float64(n+1)*q - 1e-9))
	if q < 0.5 {
		rank = int(math.Floor(float64(n+1)*q + 1e-9))
	}
	return s.pool[min(n, max(1, rank))-1]
}

func (s errorSpread) quantiles(point, levels []float64, size float64, nonNegative bool) map[string][]float64 {
	out := map[string][]float64{}
	for _, q := range levels {
		row := make([]float64, len(point))
		for h, p := range point {
			row[h] = p + size*s.growth[h]*s.at(q)
			if nonNegative {
				row[h] = math.Max(0, row[h])
			}
		}
		out[fmt.Sprintf("%.2f", q)] = row
	}
	return out
}

// backtestQuantiles forecasts from many past origins, each with only the data
// before it, and uses the errors. fit forecasts the steps after end. skip marks
// periods whose demand was not observed. A short series falls back to a normal
// approximation.
func backtestQuantiles(observed []float64, skip []bool, history, point, levels []float64, period int, nonNegative bool, fit func(end, horizon int) []float64) (map[string][]float64, string) {
	horizon, n := len(point), len(observed)
	first := max(max(8, 2*period), n-40-min(horizon, 40))
	var errors []stepError
	for end := first; end < n; end++ {
		for h, predicted := range fit(end, min(horizon, n-end)) {
			if nonNegative {
				predicted = math.Max(0, predicted)
			}
			if skip == nil || !skip[end+h] {
				errors = append(errors, stepError{step: h, size: observed[end+h] - predicted})
			}
		}
	}
	if len(errors) < minSpreadErrors {
		out := residualQuantiles(history, point, levels)
		for _, row := range out {
			if nonNegative {
				copy(row, clipNonNeg(row))
			}
		}
		return out, quantilesNormal
	}
	return newErrorSpread(errors, horizon).quantiles(point, levels, 1, nonNegative), quantilesBacktest
}

// stockedOut marks the periods whose sales say nothing about demand.
func stockedOut(observed, inventory []float64) []bool {
	if len(inventory) != len(observed) {
		return nil
	}
	_, _, flags := ImputeStockouts(observed, inventory)
	return flags
}
