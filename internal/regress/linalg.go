package regress

import (
	"math"

	"github.com/idristarwala/agent-factory/internal/learning"
)

func weighted(a, b, w []float64) float64 {
	sum := 0.0
	for i := range a {
		sum += w[i] * a[i] * b[i]
	}
	return sum
}

func square(n int) [][]float64 {
	out := make([][]float64, n)
	for i := range out {
		out[i] = make([]float64, n)
	}
	return out
}

func pick(m [][]float64, at []int) [][]float64 {
	out := square(len(at))
	for i, a := range at {
		for j, b := range at {
			out[i][j] = m[a][b]
		}
	}
	return out
}

func quadratic(m [][]float64, v []float64) float64 {
	sum := 0.0
	for i := range v {
		for j := range v {
			sum += v[i] * m[i][j] * v[j]
		}
	}
	return sum
}

func multiply(a, b [][]float64) [][]float64 {
	out := square(len(a))
	for i := range a {
		for k := range b {
			for j := range b {
				out[i][j] += a[i][k] * b[k][j]
			}
		}
	}
	return out
}

// invert inverts a symmetric positive definite matrix by Cholesky, after scaling
// it to a unit diagonal. It is not ok when the matrix is singular.
func invert(m [][]float64) ([][]float64, bool) {
	n := len(m)
	scale := make([]float64, n)
	for i := range m {
		if m[i][i] <= 0 || math.IsNaN(m[i][i]) || math.IsInf(m[i][i], 0) {
			return nil, false
		}
		scale[i] = 1 / math.Sqrt(m[i][i])
	}
	low := square(n)
	for i := range n {
		for j := 0; j <= i; j++ {
			sum := m[i][j] * scale[i] * scale[j]
			for k := range j {
				sum -= low[i][k] * low[j][k]
			}
			if i != j {
				low[i][j] = sum / low[j][j]
				continue
			}
			if sum <= 1e-13 {
				return nil, false
			}
			low[i][i] = math.Sqrt(sum)
		}
	}
	// Invert the triangle, then multiply it with its transpose.
	inv := square(n)
	for j := range n {
		inv[j][j] = 1 / low[j][j]
		for i := j + 1; i < n; i++ {
			sum := 0.0
			for k := j; k < i; k++ {
				sum -= low[i][k] * inv[k][j]
			}
			inv[i][j] = sum / low[i][i]
		}
	}
	out := square(n)
	for i := range n {
		for j := range n {
			for k := max(i, j); k < n; k++ {
				out[i][j] += inv[k][i] * inv[k][j]
			}
			out[i][j] *= scale[i] * scale[j]
		}
	}
	return out, true
}

// TTwoSided is the two-sided p-value of a Student t statistic.
func TTwoSided(t, df float64) float64 {
	if math.IsNaN(t) || df <= 0 {
		return 1
	}
	if math.IsInf(t, 0) {
		return 0
	}
	return learning.StudentTTwoSided(t, df)
}

// TQuantile is the value a Student t variable stays below with probability p,
// for p of at least one half.
func TQuantile(p, df float64) float64 {
	if p <= 0.5 || df <= 0 {
		return 0
	}
	lo, hi := 0.0, 2.0
	tail := 2 * (1 - p)
	for TTwoSided(hi, df) > tail && hi < 1e12 {
		hi *= 2
	}
	for range 80 {
		mid := (lo + hi) / 2
		if TTwoSided(mid, df) > tail {
			lo = mid
		} else {
			hi = mid
		}
	}
	return (lo + hi) / 2
}

// NormalQuantile is the standard normal quantile.
func NormalQuantile(p float64) float64 { return math.Sqrt2 * math.Erfinv(2*p-1) }

// NormalCDF is the standard normal distribution function.
func NormalCDF(x float64) float64 { return 0.5 * math.Erfc(-x/math.Sqrt2) }
