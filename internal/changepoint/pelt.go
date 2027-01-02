// Package changepoint implements PELT and BOCPD detectors that forecasting
// regime tools and later anomaly work can share. Detectors never read labels.
package changepoint

import "math"

// Options controls PELT. Penalty <= 0 uses a BIC-style default.
type Options struct {
	MinSize int
	Penalty float64
	Cost    string // "l2" (mean) or "var" (mean and variance)
}

// Result is one offline segmentation.
type Result struct {
	ChangePoints []int     `json:"change_points"`
	Cost         float64   `json:"cost"`
	Penalty      float64   `json:"penalty"`
	N            int       `json:"n"`
	Means        []float64 `json:"segment_means,omitempty"`
}

// PELT returns change-point indexes (segment starts after 0) using pruned
// exact linear time search on an additive cost.
func PELT(values []float64, opt Options) Result {
	n := len(values)
	minSize := opt.MinSize
	if minSize < 2 {
		minSize = 2
	}
	penalty := opt.Penalty
	if penalty <= 0 {
		penalty = defaultPenalty(values)
		if opt.Cost == "var" {
			penalty = variancePenalty(values)
		}
	}
	if n < minSize*2 {
		return Result{N: n, Penalty: penalty, Means: []float64{mean(values)}}
	}

	costFn := segmentCost(values, opt.Cost)
	f := make([]float64, n+1)
	prev := make([]int, n+1)
	for i := range f {
		f[i] = math.Inf(1)
		prev[i] = 0
	}
	f[0] = -penalty
	candidates := []int{0}

	for t := minSize; t <= n; t++ {
		best := math.Inf(1)
		bestS := 0
		next := candidates[:0]
		for _, s := range candidates {
			if t-s < minSize {
				next = append(next, s)
				continue
			}
			cost := f[s] + costFn(s, t)
			if cost+penalty < best {
				best = cost + penalty
				bestS = s
			}
			// PELT prune: keep s if it can still be optimal.
			if cost <= best {
				next = append(next, s)
			}
		}
		f[t] = best
		prev[t] = bestS
		candidates = append(next, t)
	}

	var cps []int
	for t := n; t > 0; {
		s := prev[t]
		if s > 0 {
			cps = append(cps, s)
		}
		if s == t {
			break
		}
		t = s
	}
	for i, j := 0, len(cps)-1; i < j; i, j = i+1, j-1 {
		cps[i], cps[j] = cps[j], cps[i]
	}
	return Result{
		ChangePoints: cps,
		Cost:         f[n],
		Penalty:      penalty,
		N:            n,
		Means:        segmentMeans(values, cps),
	}
}

func defaultPenalty(values []float64) float64 {
	n := float64(len(values))
	if n < 2 {
		return 1
	}
	// BIC-like penalty in the units of the squared-error cost, so the same
	// shift is found whatever the series is measured in.
	return 3 * math.Log(n) * math.Max(variance(values), varianceFloor(values))
}

// varianceFloor is the variance below which a series counts as constant. It is
// relative to the size of the values, where rounding error lives.
func varianceFloor(values []float64) float64 {
	largest := 0.0
	for _, v := range values {
		largest = math.Max(largest, math.Abs(v))
	}
	return math.Max(1e-18*largest*largest, 1e-300)
}

// segmentCost returns the cost of values[start:end] in constant time. PELT
// asks for many segments, so adding each one up again makes long series take
// seconds. Values are centered first to keep the running sums accurate.
func segmentCost(values []float64, kind string) func(start, end int) float64 {
	center := mean(values)
	floor := varianceFloor(values)
	sum := make([]float64, len(values)+1)
	squares := make([]float64, len(values)+1)
	for i, v := range values {
		d := v - center
		sum[i+1] = sum[i] + d
		squares[i+1] = squares[i] + d*d
	}
	return func(start, end int) float64 {
		n := float64(end - start)
		if n < 2 {
			return 0
		}
		total := sum[end] - sum[start]
		sse := math.Max(squares[end]-squares[start]-total*total/n, 0)
		if kind != "var" {
			return sse
		}
		return n * math.Log(math.Max(sse/(n-1), floor))
	}
}

func mean(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	s := 0.0
	for _, v := range values {
		s += v
	}
	return s / float64(len(values))
}

func variance(values []float64) float64 {
	if len(values) < 2 {
		return 0
	}
	m := mean(values)
	s := 0.0
	for _, v := range values {
		d := v - m
		s += d * d
	}
	return s / float64(len(values)-1)
}

func segmentMeans(values []float64, cps []int) []float64 {
	bounds := append([]int{0}, cps...)
	bounds = append(bounds, len(values))
	out := make([]float64, 0, len(bounds)-1)
	for i := 0; i < len(bounds)-1; i++ {
		out = append(out, mean(values[bounds[i]:bounds[i+1]]))
	}
	return out
}
