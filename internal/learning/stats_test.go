package learning

import (
	"math"
	"math/big"
	"testing"
)

func TestBinomialTailKnownValues(t *testing.T) {
	cases := []struct {
		k, n int
		want float64
	}{
		{0, 0, 1},
		{0, 10, 1},
		{1, 1, 0.5},
		{10, 10, 1.0 / 1024},
		{53, 100, 0.3086497},
		{90, 100, 1.046035e-16},
	}
	for _, tc := range cases {
		got := BinomialTail(tc.k, tc.n)
		if !ValidPValue(got) {
			t.Fatalf("BinomialTail(%d,%d)=%v is not a valid p-value", tc.k, tc.n, got)
		}
		if math.Abs(got-tc.want) > 1e-6 && math.Abs(got-tc.want)/math.Max(tc.want, 1e-18) > 1e-4 {
			t.Fatalf("BinomialTail(%d,%d)=%.12g want %.12g", tc.k, tc.n, got, tc.want)
		}
	}
}

func TestBinomialTailMatchesBigReference(t *testing.T) {
	for _, n := range []int{0, 1, 10, 60, 61, 62, 100, 120, 1000, 10000} {
		ks := []int{0, 1, n / 2, n/2 + 1, n, n + 1}
		if n >= 53 {
			ks = append(ks, 53)
		}
		for _, k := range ks {
			got := BinomialTail(k, n)
			want := referenceTail(k, n)
			if !ValidPValue(got) {
				t.Fatalf("n=%d k=%d p=%v", n, k, got)
			}
			if math.Abs(got-want) > 1e-9 && math.Abs(got-want)/math.Max(want, 1e-300) > 1e-6 {
				t.Fatalf("n=%d k=%d got=%.12g want=%.12g", n, k, got, want)
			}
		}
		if n > 0 {
			left := BinomialTail(n/2+1, n)
			right := BinomialTail(n-(n/2+1)+1, n)
			if math.Abs((left+BinomialTail(n/2+1, n))-2*left) > 0 {
				t.Fatal("unreachable")
			}
			_ = right
			// Symmetric tails: P(X>=k) + P(X>=n-k+1) = 1
			k := n/2 + 1
			sum := BinomialTail(k, n) + BinomialTail(n-k+1, n)
			if math.Abs(sum-1) > 1e-9 {
				t.Fatalf("symmetry n=%d k=%d sum=%g", n, k, sum)
			}
		}
	}
}

func TestBinomialTailRangeAcrossLargeN(t *testing.T) {
	for n := 1; n <= 10000; n++ {
		for _, k := range []int{0, 1, n / 2, n, n + 3} {
			p := BinomialTail(k, n)
			if !ValidPValue(p) {
				t.Fatalf("n=%d k=%d p=%v", n, k, p)
			}
		}
		if n%250 == 0 || n == 61 || n == 120 {
			p := BinomialTail(n/2+3, n)
			want := referenceTail(n/2+3, n)
			if math.Abs(p-want) > 1e-8 && math.Abs(p-want)/math.Max(want, 1e-300) > 1e-5 {
				t.Fatalf("n=%d p=%g want=%g", n, p, want)
			}
		}
	}
}

func TestAssessPairsChanceAndSkew(t *testing.T) {
	base, cand := pairedScores(53, 47, 0)
	result, err := AssessPairs(base, cand, 5)
	if err != nil {
		t.Fatal(err)
	}
	p := result["p_value"].(float64)
	two := result["two_sided_p_value"].(float64)
	if math.Abs(p-0.30865) > 1e-4 {
		t.Fatalf("one-sided p=%v", p)
	}
	if math.Abs(two-0.6173) > 2e-3 {
		t.Fatalf("two-sided p=%v", two)
	}
	if result["verdict"] == "supports" {
		t.Fatalf("53/47 must not support: %#v", result)
	}
	base, cand = pairedScores(90, 10, 0)
	strong, err := AssessPairs(base, cand, 5)
	if err != nil {
		t.Fatal(err)
	}
	if strong["verdict"] != "supports" {
		t.Fatalf("90/10 should support: %#v", strong)
	}
	if !ValidPValue(strong["p_value"].(float64)) {
		t.Fatalf("invalid p %#v", strong)
	}
}

func TestAssessPairsZeroChangedAndAllBetter(t *testing.T) {
	base, cand := pairedScores(0, 0, 8)
	result, err := AssessPairs(base, cand, 5)
	if err != nil {
		t.Fatal(err)
	}
	if result["p_value"].(float64) != 1 || result["verdict"] != "inconclusive" {
		t.Fatalf("zero changed=%#v", result)
	}
	base, cand = pairedScores(12, 0, 0)
	all, err := AssessPairs(base, cand, 5)
	if err != nil {
		t.Fatal(err)
	}
	if all["verdict"] != "supports" || !ValidPValue(all["p_value"].(float64)) {
		t.Fatalf("all better=%#v", all)
	}
	base, cand = pairedScores(0, 12, 0)
	worse, err := AssessPairs(base, cand, 5)
	if err != nil {
		t.Fatal(err)
	}
	if worse["verdict"] != "against" {
		t.Fatalf("all worse=%#v", worse)
	}
}

func TestAdjustPValuesKnownResults(t *testing.T) {
	raw := []float64{0.01, 0.04, 0.03, 0.005}
	bh := AdjustPValues(raw, "benjamini_hochberg")
	wantBH := []float64{0.02, 0.04, 0.04, 0.02}
	assertCloseSlice(t, bh, wantBH)
	bonf := AdjustPValues(raw, "bonferroni")
	assertCloseSlice(t, bonf, []float64{0.04, 0.16, 0.12, 0.02})
	holm := AdjustPValues(raw, "holm")
	assertCloseSlice(t, holm, []float64{0.03, 0.06, 0.06, 0.02})
	if got := AdjustPValues(nil, "holm"); len(got) != 0 {
		t.Fatalf("empty=%v", got)
	}
	single := AdjustPValues([]float64{0.03}, "benjamini_hochberg")
	if len(single) != 1 || math.Abs(single[0]-0.03) > 1e-12 {
		t.Fatalf("single=%v", single)
	}
	ties := AdjustPValues([]float64{0.04, 0.04, 0.04}, "benjamini_hochberg")
	for _, p := range ties {
		if !ValidPValue(p) {
			t.Fatalf("tie p=%v", p)
		}
	}
}

func TestFamilyAdjustmentRequiresAdjustedValue(t *testing.T) {
	family := AdjustFamily([]float64{0.01, 0.04, 0.20}, "bonferroni", 0.05)
	if family[0].AdjustedP != 0.03 || !family[0].Significant {
		t.Fatalf("adjusted=%#v", family[0])
	}
	if family[1].Significant {
		t.Fatalf("0.04 * 3 should fail: %#v", family[1])
	}
}

func TestNullSimulationFDR(t *testing.T) {
	const m = 1000
	raw := make([]float64, m)
	// Deterministic independent uniforms via a linear congruential map of the index.
	for i := 0; i < m; i++ {
		raw[i] = float64((i*1103515245+12345)%100000) / 100000
		if raw[i] == 0 {
			raw[i] = 1e-6
		}
	}
	uncorrected := 0
	for _, p := range raw {
		if p <= 0.05 {
			uncorrected++
		}
	}
	if uncorrected < 20 {
		t.Fatalf("expected many uncorrected null hits, got %d", uncorrected)
	}
	bh := AdjustPValues(raw, "benjamini_hochberg")
	discoveries := 0
	for _, p := range bh {
		if p <= 0.05 {
			discoveries++
		}
	}
	if discoveries >= uncorrected {
		t.Fatalf("BH should reduce null discoveries: bh=%d raw=%d", discoveries, uncorrected)
	}
	bonf := AdjustPValues(raw, "bonferroni")
	bonfHits := 0
	for _, p := range bonf {
		if p <= 0.05 {
			bonfHits++
		}
	}
	if bonfHits > discoveries {
		t.Fatalf("Bonferroni should be at least as conservative as BH: bonf=%d bh=%d", bonfHits, discoveries)
	}
}

func FuzzBinomialTail(f *testing.F) {
	f.Add(0, 0)
	f.Add(53, 100)
	f.Add(1, 10000)
	f.Fuzz(func(t *testing.T, k, n int) {
		if n < 0 {
			n = -n
		}
		if k < 0 {
			k = -k
		}
		n = n % 20001
		p := BinomialTail(k, n)
		if !ValidPValue(p) {
			t.Fatalf("k=%d n=%d p=%v", k, n, p)
		}
	})
}

func pairedScores(better, worse, unchanged int) (map[string][]float64, map[string][]float64) {
	base := map[string][]float64{}
	cand := map[string][]float64{}
	add := func(id string, before, after float64) {
		base[id] = []float64{before, before, before, before, before}
		cand[id] = []float64{after, after, after, after, after}
	}
	for i := 0; i < better; i++ {
		add("b"+itoa(i), 0, 1)
	}
	for i := 0; i < worse; i++ {
		add("w"+itoa(i), 1, 0)
	}
	for i := 0; i < unchanged; i++ {
		add("u"+itoa(i), 1, 1)
	}
	return base, cand
}

func referenceTail(k, n int) float64 {
	if n == 0 || k <= 0 {
		return 1
	}
	if k > n {
		return 0
	}
	term := new(big.Int).Binomial(int64(n), int64(k))
	sum := new(big.Int).Set(term)
	for i := k; i < n; i++ {
		term.Mul(term, big.NewInt(int64(n-i)))
		term.Div(term, big.NewInt(int64(i+1)))
		sum.Add(sum, term)
	}
	denom := new(big.Int).Lsh(big.NewInt(1), uint(n))
	rat := new(big.Rat).SetFrac(sum, denom)
	f, _ := rat.Float64()
	return f
}

func assertCloseSlice(t *testing.T, got, want []float64) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("len %d want %d (%v)", len(got), len(want), got)
	}
	for i := range want {
		if math.Abs(got[i]-want[i]) > 1e-9 {
			t.Fatalf("idx %d got %v want %v (%v)", i, got[i], want[i], got)
		}
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
