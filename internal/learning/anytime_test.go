package learning

import (
	"math"
	"math/rand"
	"testing"
	"time"
)

func TestWelchMannWhitneyFisherMatchSciPy(t *testing.T) {
	a := []float64{1, 2, 3, 4, 5, 6, 7, 8}
	b := []float64{2, 3, 4, 5, 8, 9, 10, 12}
	if got := WelchTTest(a, b); math.Abs(got-0.1938636888635604) > 1e-9 {
		t.Fatalf("WelchTTest=%g want scipy 0.1938636888635604", got)
	}
	if got := MannWhitneyU(a, b); math.Abs(got-0.24625169969252703) > 1e-6 {
		t.Fatalf("MannWhitneyU=%g want scipy asymptotic 0.24625169969252703", got)
	}
	if got := FisherExactTwoSided(8, 2, 1, 5); math.Abs(got-0.034965034965034975) > 1e-9 {
		t.Fatalf("FisherExactTwoSided=%g want scipy 0.034965034965034975", got)
	}
	if got := FisherExactTwoSided(10, 5, 3, 12); math.Abs(got-0.025327687033676133) > 1e-9 {
		t.Fatalf("FisherExactTwoSided second table=%g", got)
	}
}

func TestCohenDAndCliffsDeltaMatchSciPy(t *testing.T) {
	a := []float64{1, 2, 3, 4, 5, 6, 7, 8}
	b := []float64{2, 3, 4, 5, 8, 9, 10, 12}
	if got := CohenD(a, b); math.Abs(got-(-0.6871842709362768)) > 1e-9 {
		t.Fatalf("CohenD=%g", got)
	}
	if got := CliffsDelta(a, b); math.Abs(got-(-0.359375)) > 1e-12 {
		t.Fatalf("CliffsDelta=%g", got)
	}
}

func TestAdjustPValuesMatchSciPyBHAndBY(t *testing.T) {
	raw := []float64{0.001, 0.008, 0.039, 0.041, 0.042, 0.06, 0.074, 0.205}
	bh := AdjustPValues(raw, "benjamini_hochberg")
	wantBH := []float64{0.008, 0.032, 0.0672, 0.0672, 0.0672, 0.08, 0.08457142857142856, 0.205}
	assertCloseSliceTol(t, bh, wantBH, 1e-12)
	by := AdjustPValues(raw, "benjamini_yekutieli")
	wantBY := []float64{0.02174285714285714, 0.08697142857142856, 0.18264, 0.18264, 0.18264, 0.21742857142857136, 0.22985306122448973, 0.5571607142857142}
	assertCloseSliceTol(t, by, wantBY, 1e-12)
}

func TestPermutationMeanDiffDetectsShiftAndHoldsNull(t *testing.T) {
	a := []float64{1, 2, 3, 4, 5, 6, 7, 8}
	b := []float64{2, 3, 4, 5, 8, 9, 10, 12}
	p := PermutationMeanDiff(a, b, 999, 13)
	if !ValidPValue(p) {
		t.Fatalf("invalid p=%v", p)
	}
	same := PermutationMeanDiff(a, a, 399, 7)
	if same < 0.2 {
		t.Fatalf("identical samples should not look significant: %g", same)
	}
	shiftedB := make([]float64, len(a))
	for i, v := range a {
		shiftedB[i] = v + 8
	}
	strong := PermutationMeanDiff(a, shiftedB, 999, 21)
	if strong > 0.01 {
		t.Fatalf("large shift should be significant: %g", strong)
	}
}

func TestPToEAndEBHRejectStrongSignals(t *testing.T) {
	if math.Abs(PToE(1)-0.5) > 1e-12 {
		t.Fatalf("PToE(1)=%g", PToE(1))
	}
	if PToE(1e-12) <= PToE(0.04) {
		t.Fatal("smaller p-values must yield larger e-values")
	}
	rejected := EBHFromP([]float64{1e-12, 0.8, 0.9, 0.7}, 0.05)
	if !rejected[0] {
		t.Fatalf("strong e-value should survive e-BH: %v", rejected)
	}
	if rejected[1] || rejected[2] || rejected[3] {
		t.Fatalf("null e-values should not be rejected: %v", rejected)
	}
	if SequentialEValue([]float64{2, 3}) != 6 {
		t.Fatalf("sequential product")
	}
}

func TestAnytimeFDRNullStructuredAndPower(t *testing.T) {
	const trials = 60
	falseDiscoveries := 0
	confirmedNull := 0
	for seed := 1; seed <= trials; seed++ {
		kindNull := seed%3 != 0
		a, b := syntheticPair(seed, 0, kindNull)
		p := ContinuousTwoSamplePValue(a, b)
		family := []float64{p, PermutationMeanDiff(a, b, 199, int64(seed)), WelchTTest(a, b)}
		by := AdjustPValues(family, "benjamini_yekutieli")
		ebh := EBHFromP(family, 0.05)
		hit := false
		for i := range family {
			if by[i] <= 0.05 && ebh[i] && PassesEffectSize(a, b, 0.5, 0.2) {
				hit = true
			}
		}
		if hit {
			falseDiscoveries++
			confirmedNull++
		}
	}
	fdr := float64(falseDiscoveries) / float64(trials)
	if fdr > 0.03 {
		t.Fatalf("empirical FDR %g exceeds 0.03 (%d/%d)", fdr, falseDiscoveries, trials)
	}
	if confirmedNull > 1 {
		t.Fatalf("null confirmations %d", confirmedNull)
	}

	powered := 0
	planted := 40
	for seed := 1; seed <= planted; seed++ {
		a, b := syntheticPair(seed+100, 0.5, true)
		if ContinuousTwoSamplePValue(a, b) <= 0.05 {
			powered++
		}
	}
	power := float64(powered) / float64(planted)
	if power < 0.95 {
		t.Fatalf("power %g below 0.95 (%d/%d)", power, powered, planted)
	}
}

func syntheticPair(seed int, shift float64, independent bool) ([]float64, []float64) {
	rng := rand.New(rand.NewSource(int64(seed)*17 + 3))
	n := 180
	a := make([]float64, n)
	b := make([]float64, n)
	if independent {
		for i := 0; i < n; i++ {
			a[i] = rng.NormFloat64()
			b[i] = rng.NormFloat64() + shift
		}
		return a, b
	}
	// Autocorrelated structured null: AR(1) with shared mean.
	prevA, prevB := 0.0, 0.0
	for i := 0; i < n; i++ {
		prevA = 0.7*prevA + rng.NormFloat64()
		prevB = 0.7*prevB + rng.NormFloat64()
		a[i] = prevA
		b[i] = prevB + shift
	}
	return a, b
}

func assertCloseSliceTol(t *testing.T, got, want []float64, tol float64) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("len %d want %d", len(got), len(want))
	}
	for i := range got {
		if math.Abs(got[i]-want[i]) > tol {
			t.Fatalf("index %d got %g want %g", i, got[i], want[i])
		}
	}
}

func TestFisherExactMatchesTheDirectSum(t *testing.T) {
	direct := func(a, b, c, d int) float64 {
		n1, n2, hits := a+b, c+d, a+c
		obs, sum := logHypergeometric(a, n1, n2, hits), 0.0
		for k := max(0, hits-n2); k <= min(hits, n1); k++ {
			if lp := logHypergeometric(k, n1, n2, hits); lp <= obs+1e-9 {
				sum += math.Exp(lp)
			}
		}
		return ClampPValue(sum)
	}
	for a := 0; a <= 9; a++ {
		for b := 0; b <= 9; b += 3 {
			for c := 0; c <= 9; c++ {
				for d := 1; d <= 40; d += 13 {
					if a+b == 0 {
						continue
					}
					got, want := FisherExactTwoSided(a, b, c, d), direct(a, b, c, d)
					if math.Abs(got-want) > 1e-9*want {
						t.Fatalf("[%d %d %d %d] = %g, want %g", a, b, c, d, got, want)
					}
				}
			}
		}
	}
	if got, want := FisherExactTwoSided(520, 480, 430, 570), direct(520, 480, 430, 570); math.Abs(got-want) > 1e-8*want {
		t.Fatalf("large table %g, want %g", got, want)
	}
	// 1,200,000 rows took minutes when every term was built from scratch.
	start := time.Now()
	if p := FisherExactTwoSided(300000, 300000, 300000, 300000); math.Abs(p-1) > 1e-6 {
		t.Fatalf("balanced table p=%g", p)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Fatalf("took %s", took)
	}
}
