package learning

import (
	"math"
	"math/rand"
	"sort"
)

const (
	// DefaultEffectD is the minimum absolute Cohen's d required to promote a
	// continuous discovery finding. Medium planted effects use |d| >= 0.5.
	DefaultEffectD = 0.2
	// DefaultCliff is the matching Cliff's delta floor for ordinal samples.
	DefaultCliff = 0.147
	// DefaultPermutations is the deterministic permutation-test resample count.
	DefaultPermutations = 999
	// MaxPermutations caps the resample count a caller can ask for.
	MaxPermutations  = 4999
	eCalibratorKappa = 0.5
	maxEValue        = 1e12
)

// CohenD is the two-sample Cohen's d with pooled sample standard deviation.
func CohenD(a, b []float64) float64 {
	if len(a) < 2 || len(b) < 2 {
		return 0
	}
	m1, v1 := meanVar(a)
	m2, v2 := meanVar(b)
	n1 := float64(len(a))
	n2 := float64(len(b))
	pooled := ((n1-1)*v1 + (n2-1)*v2) / (n1 + n2 - 2)
	if pooled <= 0 {
		if m1 == m2 {
			return 0
		}
		if m1 > m2 {
			return math.Inf(1)
		}
		return math.Inf(-1)
	}
	return (m1 - m2) / math.Sqrt(pooled)
}

// CliffsDelta is the ordinal effect size (#(a>b) - #(a<b)) / (n_a n_b).
func CliffsDelta(a, b []float64) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	gt, lt := 0, 0
	for _, x := range a {
		for _, y := range b {
			switch {
			case x > y:
				gt++
			case x < y:
				lt++
			}
		}
	}
	return float64(gt-lt) / float64(len(a)*len(b))
}

// PermutationMeanDiff is a two-sided permutation test of the difference in
// means. The resample count is capped and the RNG is seeded from the input so
// Starlark and Go callers get a deterministic p-value.
func PermutationMeanDiff(a, b []float64, nPerm int, seed int64) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 1
	}
	if nPerm <= 0 {
		nPerm = DefaultPermutations
	}
	if nPerm > MaxPermutations {
		nPerm = MaxPermutations
	}
	obs := math.Abs(meanFloats(a) - meanFloats(b))
	pool := make([]float64, 0, len(a)+len(b))
	pool = append(pool, a...)
	pool = append(pool, b...)
	if seed == 0 {
		seed = permutationSeed(pool)
	}
	rng := rand.New(rand.NewSource(seed))
	n1 := len(a)
	extreme := 0
	work := append([]float64{}, pool...)
	for i := 0; i < nPerm; i++ {
		rng.Shuffle(len(work), func(i, j int) { work[i], work[j] = work[j], work[i] })
		diff := math.Abs(meanFloats(work[:n1]) - meanFloats(work[n1:]))
		if diff+1e-15 >= obs {
			extreme++
		}
	}
	return ClampPValue(float64(extreme+1) / float64(nPerm+1))
}

func permutationSeed(xs []float64) int64 {
	h := int64(len(xs) + 1)
	for i, x := range xs {
		h = h*131 + int64(math.Float64bits(x)>>32) + int64(i+1)
	}
	if h == 0 {
		return 1
	}
	if h < 0 {
		return -h
	}
	return h
}

// PToE converts a p-value into an e-value with the Vovk-Wang calibrator
// e = κ p^{κ-1} and κ = 1/2. The calibrator is valid for super-uniform p-values.
func PToE(p float64) float64 {
	p = ClampPValue(p)
	if p <= 0 {
		return maxEValue
	}
	e := eCalibratorKappa * math.Pow(p, eCalibratorKappa-1)
	if math.IsNaN(e) || math.IsInf(e, 0) || e > maxEValue {
		return maxEValue
	}
	if e < 0 {
		return 0
	}
	return e
}

// EBH returns the e-BH rejection mask at level alpha (Wang and Ramdas).
// Hypotheses with the largest e-values are rejected together.
func EBH(evalues []float64, alpha float64) []bool {
	n := len(evalues)
	out := make([]bool, n)
	if n == 0 {
		return out
	}
	if alpha <= 0 {
		alpha = DefaultAlpha
	}
	type item struct {
		i int
		e float64
	}
	items := make([]item, n)
	for i, e := range evalues {
		if math.IsNaN(e) || e < 0 {
			e = 0
		}
		items[i] = item{i: i, e: e}
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].e == items[j].e {
			return items[i].i < items[j].i
		}
		return items[i].e > items[j].e
	})
	k := 0
	for rank := n; rank >= 1; rank-- {
		threshold := float64(n) / (alpha * float64(rank))
		if items[rank-1].e+1e-15 >= threshold {
			k = rank
			break
		}
	}
	for i := 0; i < k; i++ {
		out[items[i].i] = true
	}
	return out
}

// EBHFromP converts p-values with PToE and applies e-BH.
func EBHFromP(raw []float64, alpha float64) []bool {
	evalues := make([]float64, len(raw))
	for i, p := range raw {
		evalues[i] = PToE(p)
	}
	return EBH(evalues, alpha)
}

// SequentialEValue multiplies independent e-values. The product remains an
// e-value, so a running product is anytime-valid under optional continuation.
func SequentialEValue(evalues []float64) float64 {
	if len(evalues) == 0 {
		return 1
	}
	prod := 1.0
	for _, e := range evalues {
		if math.IsNaN(e) || e < 0 {
			e = 0
		}
		if e > maxEValue {
			e = maxEValue
		}
		prod *= e
		if prod > maxEValue {
			return maxEValue
		}
	}
	return prod
}

// PassesEffectSize reports whether a continuous contrast meets the minimum
// practical effect. Tiny effects on large tables stay unconfirmed.
func PassesEffectSize(a, b []float64, minD, minCliff float64) bool {
	if minD <= 0 {
		minD = DefaultEffectD
	}
	if minCliff <= 0 {
		minCliff = DefaultCliff
	}
	d := math.Abs(CohenD(a, b))
	cliff := math.Abs(CliffsDelta(a, b))
	if math.IsInf(d, 0) {
		return true
	}
	return d+1e-12 >= minD || cliff+1e-12 >= minCliff
}
