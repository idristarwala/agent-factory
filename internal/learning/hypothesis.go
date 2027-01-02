package learning

import (
	"math"
	"sort"
)

// RateDifferencePValue is a two-sided slice-versus-rest rate test.
// Fisher's exact test is used for modest tables; a two-proportion z-test is
// used when the table is large. Lesson assessment keeps BinomialTail.
func RateDifferencePValue(sliceHits, sliceN, restHits, restN int) float64 {
	if sliceN <= 0 || restN <= 0 {
		return 1
	}
	if sliceHits < 0 {
		sliceHits = 0
	}
	if restHits < 0 {
		restHits = 0
	}
	if sliceHits > sliceN {
		sliceHits = sliceN
	}
	if restHits > restN {
		restHits = restN
	}
	if sliceN+restN <= 2000 {
		return FisherExactTwoSided(sliceHits, sliceN-sliceHits, restHits, restN-restHits)
	}
	return TwoProportionPValue(sliceHits, sliceN, restHits, restN)
}

// FisherExactTwoSided is the two-sided Fisher exact p-value for a 2x2 table.
func FisherExactTwoSided(a, b, c, d int) float64 {
	if a < 0 || b < 0 || c < 0 || d < 0 {
		return 1
	}
	n1 := a + b
	n2 := c + d
	hits := a + c
	n := n1 + n2
	if n1 == 0 || n2 == 0 || n == 0 {
		return 1
	}
	obs := logHypergeometric(a, n1, n2, hits)
	lo := hits - n2
	if lo < 0 {
		lo = 0
	}
	hi := hits
	if hi > n1 {
		hi = n1
	}
	// Walk away from the observed table by the ratio of neighbouring terms, so
	// each term costs one step however large the counts are.
	const tie = 1e-9
	sum := 1.0
	rel := 0.0
	for k := a; k < hi; k++ {
		rel += math.Log(float64(n1-k)) + math.Log(float64(hits-k)) - math.Log(float64(k+1)) - math.Log(float64(n2-hits+k+1))
		if rel <= tie {
			sum += math.Exp(rel)
		}
	}
	rel = 0
	for k := a; k > lo; k-- {
		rel += math.Log(float64(k)) + math.Log(float64(n2-hits+k)) - math.Log(float64(n1-k+1)) - math.Log(float64(hits-k+1))
		if rel <= tie {
			sum += math.Exp(rel)
		}
	}
	return ClampPValue(math.Exp(obs) * sum)
}

func logHypergeometric(a, n1, n2, hits int) float64 {
	return logChoose(n1, a) + logChoose(n2, hits-a) - logChoose(n1+n2, hits)
}

// TwoProportionPValue is the two-sided pooled two-proportion z-test.
func TwoProportionPValue(hits1, n1, hits2, n2 int) float64 {
	if n1 <= 0 || n2 <= 0 {
		return 1
	}
	p1 := float64(hits1) / float64(n1)
	p2 := float64(hits2) / float64(n2)
	pooled := float64(hits1+hits2) / float64(n1+n2)
	se := math.Sqrt(pooled * (1 - pooled) * (1/float64(n1) + 1/float64(n2)))
	if se == 0 {
		if p1 == p2 {
			return 1
		}
		return 0
	}
	z := math.Abs(p1-p2) / se
	return ClampPValue(math.Erfc(z / math.Sqrt2))
}

// ContinuousTwoSamplePValue compares two independent samples.
// Welch's t-test is the default; Mann-Whitney U is the fallback for small or
// skewed samples. Both directions are tested.
func ContinuousTwoSamplePValue(sample, rest []float64) float64 {
	if len(sample) < 2 || len(rest) < 2 {
		return 1
	}
	if useMannWhitney(sample, rest) {
		return MannWhitneyU(sample, rest)
	}
	return WelchTTest(sample, rest)
}

func useMannWhitney(sample, rest []float64) bool {
	if len(sample) < 8 || len(rest) < 8 {
		return true
	}
	return math.Abs(skewness(sample)) > 1 || math.Abs(skewness(rest)) > 1
}

func skewness(xs []float64) float64 {
	n := float64(len(xs))
	if n < 3 {
		return 0
	}
	m := meanFloats(xs)
	var m2, m3 float64
	for _, x := range xs {
		d := x - m
		m2 += d * d
		m3 += d * d * d
	}
	m2 /= n
	m3 /= n
	if m2 == 0 {
		return 0
	}
	return m3 / math.Pow(m2, 1.5)
}

// WelchTTest is the two-sided Welch two-sample t-test.
func WelchTTest(a, b []float64) float64 {
	return WelchTTestEffective(a, b, float64(len(a)), float64(len(b)))
}

// WelchTTestEffective is WelchTTest for readings that are not independent. Each
// sample counts as the number of unrelated readings it is worth, which is never
// more than its length. Fewer than two on a side prove nothing.
func WelchTTestEffective(a, b []float64, worthA, worthB float64) float64 {
	n1 := math.Min(worthA, float64(len(a)))
	n2 := math.Min(worthB, float64(len(b)))
	if len(a) < 2 || len(b) < 2 || n1 < 2 || n2 < 2 {
		return 1
	}
	m1, v1 := meanVar(a)
	m2, v2 := meanVar(b)
	// Related readings also understate how much they vary.
	v1 *= (1 - 1/float64(len(a))) / (1 - 1/n1)
	v2 *= (1 - 1/float64(len(b))) / (1 - 1/n2)
	se2 := v1/n1 + v2/n2
	if se2 == 0 {
		if m1 == m2 {
			return 1
		}
		return 0
	}
	t := (m1 - m2) / math.Sqrt(se2)
	dfDen := (v1/n1)*(v1/n1)/(n1-1) + (v2/n2)*(v2/n2)/(n2-1)
	return studentTTwoSided(t, math.Max(se2*se2/dfDen, 1))
}

func meanVar(xs []float64) (float64, float64) {
	m := meanFloats(xs)
	if len(xs) < 2 {
		return m, 0
	}
	ss := 0.0
	for _, x := range xs {
		d := x - m
		ss += d * d
	}
	return m, ss / float64(len(xs)-1)
}

func meanFloats(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	sum := 0.0
	for _, x := range xs {
		sum += x
	}
	return sum / float64(len(xs))
}

// StudentTTwoSided is the two-sided tail of Student's t for callers that build
// their own statistic.
func StudentTTwoSided(t, df float64) float64 {
	return studentTTwoSided(t, df)
}

func studentTTwoSided(t, df float64) float64 {
	if math.IsNaN(t) || math.IsInf(t, 0) || df <= 0 {
		return 1
	}
	x := df / (df + t*t)
	return ClampPValue(regIncBeta(df/2, 0.5, x))
}

// MannWhitneyU is the two-sided Mann-Whitney U test with tie correction.
func MannWhitneyU(a, b []float64) float64 {
	n1, n2 := len(a), len(b)
	if n1 == 0 || n2 == 0 {
		return 1
	}
	type ranked struct {
		v float64
		g int
	}
	all := make([]ranked, 0, n1+n2)
	for _, v := range a {
		all = append(all, ranked{v: v, g: 1})
	}
	for _, v := range b {
		all = append(all, ranked{v: v, g: 2})
	}
	sort.Slice(all, func(i, j int) bool { return all[i].v < all[j].v })
	ranks := make([]float64, len(all))
	tieTerm := 0.0
	for i := 0; i < len(all); {
		j := i + 1
		for j < len(all) && all[j].v == all[i].v {
			j++
		}
		avg := float64(i+j+1) / 2
		for k := i; k < j; k++ {
			ranks[k] = avg
		}
		t := float64(j - i)
		if t > 1 {
			tieTerm += t*t*t - t
		}
		i = j
	}
	r1 := 0.0
	for i, row := range all {
		if row.g == 1 {
			r1 += ranks[i]
		}
	}
	u1 := r1 - float64(n1*(n1+1))/2
	u2 := float64(n1*n2) - u1
	u := u1
	if u2 < u {
		u = u2
	}
	n := float64(n1 + n2)
	mu := float64(n1*n2) / 2
	sigma2 := float64(n1*n2) / 12 * ((n + 1) - tieTerm/(n*(n-1)))
	if sigma2 <= 0 {
		if u1 == mu {
			return 1
		}
		return 0
	}
	z := (math.Abs(u-mu) - 0.5) / math.Sqrt(sigma2)
	if z < 0 {
		z = 0
	}
	return ClampPValue(math.Erfc(z / math.Sqrt2))
}

func regIncBeta(a, b, x float64) float64 {
	if x <= 0 {
		return 0
	}
	if x >= 1 {
		return 1
	}
	lnBeta := logGamma(a) + logGamma(b) - logGamma(a+b)
	front := math.Exp(math.Log(x)*a + math.Log(1-x)*b - lnBeta)
	if x < (a+1)/(a+b+2) {
		return ClampPValue(front * betaCF(a, b, x) / a)
	}
	return ClampPValue(1 - front*betaCF(b, a, 1-x)/b)
}

func betaCF(a, b, x float64) float64 {
	const maxIter = 200
	const eps = 3e-14
	const fpmin = 1e-30
	qab := a + b
	qap := a + 1
	qam := a - 1
	c := 1.0
	d := 1 - qab*x/qap
	if math.Abs(d) < fpmin {
		d = fpmin
	}
	d = 1 / d
	h := d
	for m := 1; m <= maxIter; m++ {
		mf := float64(m)
		m2 := mf * 2
		aa := mf * (b - mf) * x / ((qam + m2) * (a + m2))
		d = 1 + aa*d
		if math.Abs(d) < fpmin {
			d = fpmin
		}
		c = 1 + aa/c
		if math.Abs(c) < fpmin {
			c = fpmin
		}
		d = 1 / d
		h *= d * c
		aa = -(a + mf) * (qab + mf) * x / ((a + m2) * (qap + m2))
		d = 1 + aa*d
		if math.Abs(d) < fpmin {
			d = fpmin
		}
		c = 1 + aa/c
		if math.Abs(c) < fpmin {
			c = fpmin
		}
		d = 1 / d
		del := d * c
		h *= del
		if math.Abs(del-1) < eps {
			break
		}
	}
	return h
}

func logGamma(x float64) float64 {
	v, _ := math.Lgamma(x)
	return v
}
