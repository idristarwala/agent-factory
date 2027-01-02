// Package timeseries provides deterministic anomaly, change-point, and
// range-based evaluation primitives shared by pattern tools and forecasting.
package timeseries

import (
	"math"
	"sort"
)

const madScale = 1.4826

// Median returns the median of values. Empty input returns 0.
func Median(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	cp := append([]float64{}, values...)
	sort.Float64s(cp)
	mid := len(cp) / 2
	if len(cp)%2 == 0 {
		return (cp[mid-1] + cp[mid]) / 2
	}
	return cp[mid]
}

// MAD returns the median absolute deviation around the median.
func MAD(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	med := Median(values)
	dev := make([]float64, len(values))
	for i, v := range values {
		dev[i] = math.Abs(v - med)
	}
	return Median(dev)
}

// Mean returns the arithmetic mean. Empty input returns 0.
func Mean(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sum := 0.0
	for _, v := range values {
		sum += v
	}
	return sum / float64(len(values))
}

// Variance returns the population variance. Fewer than 2 values returns 0.
func Variance(values []float64) float64 {
	if len(values) < 2 {
		return 0
	}
	m := Mean(values)
	ss := 0.0
	for _, v := range values {
		d := v - m
		ss += d * d
	}
	return ss / float64(len(values))
}

// RobustZ scores |x-median| / (1.4826 * MAD). A zero MAD uses a tiny floor.
func RobustZ(value, med, mad float64) float64 {
	scale := madScale * mad
	if scale == 0 {
		scale = 1e-12
	}
	return math.Abs(value-med) / scale
}

// upperRobustZ scores only values above the median. Anything within tol of the
// median scores 0, and tol is the smallest spread used as the scale.
func upperRobustZ(value, med, mad, tol float64) float64 {
	if value-med <= tol {
		return 0
	}
	return (value - med) / math.Max(madScale*mad, math.Max(tol, 1e-12))
}

// RollingResidualMAD scores each residual against a centered rolling window.
func RollingResidualMAD(residual []float64, window int) []float64 {
	n := len(residual)
	out := make([]float64, n)
	if n == 0 {
		return out
	}
	if window < 5 {
		window = 5
	}
	if window > n {
		window = n
	}
	half := window / 2
	for i := 0; i < n; i++ {
		start := i - half
		end := i + half
		if start < 0 {
			start = 0
		}
		if end >= n {
			end = n - 1
		}
		slice := residual[start : end+1]
		med := Median(slice)
		mad := MAD(slice)
		out[i] = RobustZ(residual[i], med, mad)
	}
	return out
}

func round6(v float64) float64 {
	return math.Round(v*1e6) / 1e6
}

func clampPeriod(period, n int) int {
	if period < 2 {
		period = 2
	}
	if n > 0 && period > n/2 && n >= 4 {
		period = n / 2
	}
	if period < 2 {
		period = 2
	}
	return period
}
