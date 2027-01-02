package causal

import (
	"fmt"
	"math"
	"math/rand"
	"testing"
)

// autoregressive returns a series in which each value keeps the share phi of
// the one before it.
func autoregressive(rng *rand.Rand, n int, phi float64) []float64 {
	out := make([]float64, n)
	value := 0.0
	for i := -50; i < n; i++ {
		value = phi*value + rng.NormFloat64()
		if i >= 0 {
			out[i] = value
		}
	}
	return out
}

// At most 5% of graphs over unrelated series may hold an edge. Both ways of
// conditioning are covered: 24 series of 80 rows are too short for all lags.
func TestUnrelatedSeriesHaveNoEdges(t *testing.T) {
	for _, c := range []struct {
		series, rows, graphs int
		phi                  float64
	}{{4, 120, 200, 0}, {4, 120, 200, 0.8}, {24, 120, 40, 0}, {24, 120, 40, 0.8}, {24, 80, 40, 0.8}} {
		rng := rand.New(rand.NewSource(2))
		wrong := 0
		for g := 0; g < c.graphs; g++ {
			series := map[string][]float64{}
			for i := 0; i < c.series; i++ {
				series[fmt.Sprintf("s%02d", i)] = autoregressive(rng, c.rows, c.phi)
			}
			got, err := DiscoverGraph(series, 3, 0.05)
			if err != nil {
				t.Fatal(err)
			}
			if len(got.Edges) > 0 {
				wrong++
			}
		}
		if float64(wrong) > 0.05*float64(c.graphs) {
			t.Errorf("%+v: %d graphs have an edge", c, wrong)
		}
	}
}

func TestEdgesAreAdjustedForEveryPair(t *testing.T) {
	got, err := DiscoverGraph(chainSeries(140, 7), 2, 0.05)
	if err != nil || len(got.Edges) == 0 {
		t.Fatalf("%#v %v", got, err)
	}
	for _, edge := range got.Edges {
		// 5 series, 4 possible sources each, 2 lags.
		if edge.AdjustedP < edge.PValue || edge.AdjustedP > 0.05 {
			t.Fatalf("edge %#v", edge)
		}
	}
	if row := got.GraphMap()["edges"].([]map[string]any)[0]; row["adjusted_p_value"] == nil {
		t.Fatalf("row=%#v", row)
	}
}

// target follows its own past two steps back. A source that also follows the
// target's past is then correlated with it, and is not a cause.
func TestTheTargetsOwnPastIsHeldConstant(t *testing.T) {
	wrong := 0
	for seed := int64(0); seed < 40; seed++ {
		rng := rand.New(rand.NewSource(seed))
		target, echo := make([]float64, 200), make([]float64, 200)
		for i := range target {
			target[i], echo[i] = rng.NormFloat64(), 0.3*rng.NormFloat64()
			if i >= 2 {
				target[i] += 0.8 * target[i-2]
			}
			if i >= 1 {
				echo[i] += target[i-1]
			}
		}
		got, err := DiscoverGraph(map[string][]float64{"target": target, "echo": echo}, 3, 0.05)
		if err != nil {
			t.Fatal(err)
		}
		forward := false
		for _, edge := range got.Edges {
			if edge.Target == "target" {
				wrong++
			}
			forward = forward || edge.Source == "target" && edge.Lag == 1
		}
		if !forward {
			t.Fatalf("seed %d: the real edge is missing: %#v", seed, got.Edges)
		}
	}
	if wrong > 2 {
		t.Fatalf("the echo was reported as a cause %d times in 40", wrong)
	}
}

func TestRepeatedAndConstantSeriesHaveNoEdgeOfTheirOwn(t *testing.T) {
	series := chainSeries(120, 7)
	series["copy"] = series["cause"]
	series["flat"] = make([]float64, 120)
	got, err := DiscoverGraph(series, 2, 0.05)
	if err != nil {
		t.Fatal(err)
	}
	for _, edge := range got.Edges {
		if edge.Source == "flat" || edge.Target == "flat" || edge.Source == "copy" || edge.Source == "cause" {
			t.Fatalf("edge %#v cannot be told apart from its copy", edge)
		}
	}
}

// The expected numbers come from a separate matrix calculation in NumPy of the
// Newey-West covariance, with the t tail integrated numerically.
func TestEffectMatchesAReferenceCalculation(t *testing.T) {
	const n = 30
	x, z, y := make([]float64, n), make([]float64, n), make([]float64, n)
	for i := range x {
		x[i], z[i] = float64(i*7%11), float64(i*5%13)
		y[i] = 0.3*x[i] + 0.5*z[i] + float64(i*i%7)
	}
	estimate, p := olsEffect(y, x, [][]float64{z})
	if math.Abs(estimate-0.24013647183458903) > 1e-9 || math.Abs(p-0.010851995983114704) > 1e-7 {
		t.Fatalf("estimate %v p %v", estimate, p)
	}
}

func TestChoosingTheBestLagDoesNotInflateSignificance(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	significant, survived := 0, 0
	const runs = 300
	for k := 0; k < runs; k++ {
		series := map[string][]float64{"x": autoregressive(rng, 400, 0.5), "y": autoregressive(rng, 400, 0.5)}
		chosen, err := EstimateEffect(series, "x", "y", nil)
		if err != nil {
			t.Fatal(err)
		}
		given, err := EstimateEffectLag(series, "x", "y", nil, chosen.Lag)
		if err != nil {
			t.Fatal(err)
		}
		if want := math.Min(1, 4*given.PValue); math.Abs(chosen.PValue-want) > 1e-5 {
			t.Fatalf("chosen lag p=%v, want %v for 4 lags tried", chosen.PValue, want)
		}
		if chosen.PValue <= 0.05 {
			significant++
		}
		if chosen.Survived {
			survived++
		}
	}
	// 15 of 300 are expected, and 23 is the 95% limit of that.
	if significant > 23 || survived > 15 {
		t.Fatalf("unrelated series: %d significant and %d survived of %d", significant, survived, runs)
	}
}

func TestPlaceboComparesManyBlockShuffles(t *testing.T) {
	rng := rand.New(rand.NewSource(4))
	x := centered(autoregressive(rng, 200, 0.9))
	real, unrelated := make([]float64, 200), autoregressive(rng, 200, 0.9)
	for i := range real {
		real[i] = 0.5*x[i] + 0.2*rng.NormFloat64()
	}
	if typical, p := placeboTest(x, centered(real)); p != 1.0/(placeboResamples+1) || typical <= 0 || typical >= 0.5 {
		t.Fatalf("real effect: placebo %v p %v", typical, p)
	}
	wrong := 0
	for k := 0; k < 100; k++ {
		if _, p := placeboTest(centered(autoregressive(rng, 200, 0.5)), centered(autoregressive(rng, 200, 0.5))); p <= 0.05 {
			wrong++
		}
	}
	if wrong > 11 {
		t.Fatalf("%d of 100 unrelated treatments passed the placebo test", wrong)
	}
	if _, p := placeboTest(make([]float64, 20), unrelated[:20]); p != 1 {
		t.Fatalf("a constant treatment got p=%v", p)
	}
}

func TestAnEffectAboveFivePercentDoesNotSurvive(t *testing.T) {
	seen := false
	for seed := int64(0); seed < 200; seed++ {
		rng := rand.New(rand.NewSource(seed))
		x, y := autoregressive(rng, 60, 0), make([]float64, 60)
		for i := range y {
			y[i] = 0.25*x[i] + rng.NormFloat64()
		}
		got, err := EstimateEffectLag(map[string][]float64{"x": x, "y": y}, "x", "y", nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		if got.PValue > 0.05 && got.PValue <= 0.1 {
			seen = true
			if got.Survived {
				t.Fatalf("seed %d: p=%v survived", seed, got.PValue)
			}
		}
	}
	if !seen {
		t.Fatal("no seed gave a p-value between 0.05 and 0.1")
	}
}

// inverseCorr is the same calculation with the whole inverse written out. It is
// slow and serves as the reference for partialCorr.
func inverseCorr(gram [][]float64, withNow []float64, nowNow float64, at int) float64 {
	inverse := invertGram(gram)
	own := 1 / inverse[at][at]
	if own <= 1e-10 {
		return 0
	}
	beta, residual := 0.0, nowNow
	for i := range gram {
		beta += inverse[at][i] * withNow[i]
		for j := range gram {
			residual -= withNow[i] * inverse[i][j] * withNow[j]
		}
	}
	without := math.Max(residual, 0) + beta*beta*own
	if without <= 1e-10*nowNow {
		return 0
	}
	return math.Max(-1, math.Min(1, beta*math.Sqrt(own/without)))
}

func invertGram(gram [][]float64) [][]float64 {
	n := len(gram)
	m := make([][]float64, n)
	for i := range m {
		m[i] = append(append([]float64{}, gram[i]...), make([]float64, n)...)
		m[i][i] += 1e-11
		m[i][n+i] = 1
	}
	for i := range m {
		div := m[i][i]
		for c := range m[i] {
			m[i][c] /= div
		}
		for r := range m {
			if f := m[r][i]; r != i {
				for c := range m[r] {
					m[r][c] -= f * m[i][c]
				}
			}
		}
	}
	for i := range m {
		m[i] = m[i][n:]
	}
	return m
}

func TestPartialCorrelationMatchesTheFullInverse(t *testing.T) {
	const columns, rows = 12, 60
	for seed := int64(0); seed < 20; seed++ {
		rng := rand.New(rand.NewSource(seed))
		cols := make([][]float64, columns)
		for i := range cols {
			values := autoregressive(rng, rows, 0.5)
			if i > 0 {
				for k := range values {
					values[k] += float64(seed%3) * cols[i-1][k] // seeds differ in how related the columns are
				}
			}
			cols[i] = unit(values)
		}
		cols[4], cols[5] = cols[3], make([]float64, rows) // a repeated and a constant column
		outcome := autoregressive(rng, rows, 0.5)
		for k := range outcome {
			outcome[k] += 2 * cols[0][k]
		}
		now := unit(outcome)
		gram, withNow, all := make([][]float64, columns), make([]float64, columns), make([]int, columns)
		for i := range cols {
			all[i], withNow[i], gram[i] = i, dot(cols[i], now), make([]float64, columns)
			for j := range cols {
				gram[i][j] = dot(cols[i], cols[j])
			}
		}
		factor := factorGram(gram, all)
		for at := range cols {
			got, _ := partialCorr(forwardUnit(factor, at), forwardSolve(factor, withNow), dot(now, now), rows-1-columns)
			if want := inverseCorr(gram, withNow, dot(now, now), at); math.Abs(got-want) > 1e-6 {
				t.Errorf("seed %d column %d: %v, want %v", seed, at, got, want)
			}
		}
	}
}
