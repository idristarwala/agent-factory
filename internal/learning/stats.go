package learning

import (
	"math"
	"sort"
)

const (
	DefaultCorrection = "benjamini_hochberg"
	DefaultAlpha      = 0.05
)

// ValidPValue reports whether p is a finite probability in [0, 1].
func ValidPValue(p float64) bool {
	return !math.IsNaN(p) && !math.IsInf(p, 0) && p >= 0 && p <= 1
}

// ClampPValue maps a computed tail probability onto [0, 1]. Non-finite values
// fail closed as 1 so a gate cannot treat them as significance.
func ClampPValue(p float64) float64 {
	if !ValidPValue(p) {
		if math.IsInf(p, -1) || p < 0 {
			return 0
		}
		return 1
	}
	return p
}

// BinomialTail is the one-sided sign-test p-value P(X >= k) for X ~ Binomial(n, 1/2).
// Lesson assessment and CodeMode stats.binomial keep this one-sided tail.
// CodeMode stats.sign_test uses TwoSidedBinomial. Discovery comparison and
// SQL slice search use RateDifferencePValue / ContinuousTwoSamplePValue.
// Unchanged pairs are excluded by the caller. The computation is exact in log
// space, so n in the tens of thousands stays finite and inside [0, 1].
func BinomialTail(k, n int) float64 {
	if n < 0 || k < 0 {
		return 1
	}
	if n == 0 {
		return 1
	}
	if k <= 0 {
		return 1
	}
	if k > n {
		return 0
	}
	if k == n {
		return math.Ldexp(1, -n) // 2^-n, exact until n > 1023
	}
	// Walk log binomial coefficients from C(n,k) upward and accumulate with
	// log-sum-exp. Starting at the observed k keeps the first term well scaled.
	logC := logChoose(n, k)
	logHalfN := float64(n) * math.Ln2 * -1
	maxLog := logC + logHalfN
	logs := make([]float64, 0, n-k+1)
	logs = append(logs, maxLog)
	for i := k; i < n; i++ {
		logC += math.Log(float64(n-i)) - math.Log(float64(i+1))
		term := logC + logHalfN
		logs = append(logs, term)
		if term > maxLog {
			maxLog = term
		}
	}
	sum := 0.0
	for _, term := range logs {
		sum += math.Exp(term - maxLog)
	}
	p := math.Exp(maxLog) * sum
	return ClampPValue(p)
}

// TwoSidedBinomial is the two-sided sign-test p-value for better vs worse counts.
func TwoSidedBinomial(better, worse int) float64 {
	n := better + worse
	if n == 0 {
		return 1
	}
	k := better
	if worse > better {
		k = worse
	}
	p := 2 * BinomialTail(k, n)
	if p > 1 {
		p = 1
	}
	return ClampPValue(p)
}

func logChoose(n, k int) float64 {
	if k < 0 || k > n {
		return math.Inf(-1)
	}
	if k > n-k {
		k = n - k
	}
	sum := 0.0
	for i := 1; i <= k; i++ {
		sum += math.Log(float64(n-k+i)) - math.Log(float64(i))
	}
	return sum
}

// AdjustPValues returns multiplicity-adjusted p-values in the original order.
// Empty input yields an empty slice. Unknown methods fall back to Benjamini-Hochberg.
func AdjustPValues(raw []float64, method string) []float64 {
	n := len(raw)
	out := make([]float64, n)
	if n == 0 {
		return out
	}
	cleaned := make([]float64, n)
	for i, p := range raw {
		cleaned[i] = ClampPValue(p)
	}
	switch normalizeCorrection(method) {
	case "bonferroni":
		for i, p := range cleaned {
			out[i] = ClampPValue(p * float64(n))
		}
	case "holm":
		holmAdjust(cleaned, out)
	case "benjamini_yekutieli":
		bhAdjust(cleaned, out, harmonic(n))
	default:
		bhAdjust(cleaned, out, 1)
	}
	return out
}

// AdjustPValuesInFamily is AdjustPValues for a few results picked from a larger
// family of tests. The tests that are not listed count as having found nothing. A
// family smaller than the list is the list.
func AdjustPValuesInFamily(raw []float64, method string, family int) []float64 {
	all := append(make([]float64, 0, max(family, len(raw))), raw...)
	for len(all) < family {
		all = append(all, 1)
	}
	return AdjustPValues(all, method)[:len(raw)]
}

func normalizeCorrection(method string) string {
	switch method {
	case "bonferroni", "holm", "benjamini_yekutieli", "benjamini_hochberg", "":
		if method == "" {
			return DefaultCorrection
		}
		return method
	default:
		return DefaultCorrection
	}
}

func harmonic(n int) float64 {
	if n <= 1 {
		return 1
	}
	h := 0.0
	for i := 1; i <= n; i++ {
		h += 1 / float64(i)
	}
	return h
}

type indexedP struct {
	i int
	p float64
}

func sortedP(raw []float64) []indexedP {
	items := make([]indexedP, len(raw))
	for i, p := range raw {
		items[i] = indexedP{i: i, p: p}
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].p == items[j].p {
			return items[i].i < items[j].i
		}
		return items[i].p < items[j].p
	})
	return items
}

func holmAdjust(raw, out []float64) {
	n := len(raw)
	items := sortedP(raw)
	running := 0.0
	for rank, item := range items {
		adj := float64(n-rank) * item.p
		if adj < running {
			adj = running
		}
		running = adj
		out[item.i] = ClampPValue(adj)
	}
}

func bhAdjust(raw, out []float64, dependence float64) {
	n := len(raw)
	items := sortedP(raw)
	adj := make([]float64, n)
	for rank := n; rank >= 1; rank-- {
		item := items[rank-1]
		value := item.p * float64(n) * dependence / float64(rank)
		if rank < n && value > adj[rank] {
			value = adj[rank]
		}
		adj[rank-1] = value
	}
	for rank, item := range items {
		out[item.i] = ClampPValue(adj[rank])
	}
}

// FamilyAdjustment records one hypothesis after a discovery-run correction.
type FamilyAdjustment struct {
	RawP        float64 `json:"raw_p"`
	AdjustedP   float64 `json:"adjusted_p"`
	Method      string  `json:"method"`
	FamilySize  int     `json:"family_size"`
	Threshold   float64 `json:"threshold"`
	Significant bool    `json:"significant"`
}

// AdjustFamily applies the configured correction to every hypothesis in a run,
// including abandoned and failed tests. Promotion must use AdjustedP.
func AdjustFamily(raw []float64, method string, alpha float64) []FamilyAdjustment {
	if alpha <= 0 {
		alpha = DefaultAlpha
	}
	method = normalizeCorrection(method)
	adjusted := AdjustPValues(raw, method)
	out := make([]FamilyAdjustment, len(raw))
	for i := range raw {
		out[i] = FamilyAdjustment{
			RawP: ClampPValue(raw[i]), AdjustedP: adjusted[i], Method: method,
			FamilySize: len(raw), Threshold: alpha, Significant: adjusted[i] <= alpha,
		}
	}
	return out
}
