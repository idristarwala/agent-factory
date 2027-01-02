package causal

import (
	"math"
	"math/rand"
	"testing"
)

func lcg(seed uint64) func() float64 {
	state := seed
	return func() float64 {
		state = state*6364136223846793005 + 1
		return float64(int(state%2000)-1000) / 1000
	}
}

func chainSeries(n int, seed uint64) map[string][]float64 {
	rnd := lcg(seed)
	cause := make([]float64, n)
	symptom := make([]float64, n)
	down := make([]float64, n)
	target := make([]float64, n)
	decoy := make([]float64, n)
	for i := 0; i < n; i++ {
		cause[i] = rnd()
		decoy[i] = rnd()
		if i == 0 {
			symptom[i] = rnd() * 0.1
			down[i] = rnd() * 0.1
			target[i] = rnd() * 0.1
			continue
		}
		symptom[i] = 0.92*cause[i-1] + 0.08*rnd()
		down[i] = 0.92*symptom[i-1] + 0.08*rnd()
		target[i] = 0.9*cause[i-1] + 0.1*rnd()
	}
	return map[string][]float64{"cause": cause, "symptom": symptom, "downstream": down, "target": target, "decoy": decoy}
}

func TestDiscoverGraphFindsLaggedCause(t *testing.T) {
	series := chainSeries(120, 7)
	got, err := DiscoverGraph(series, 2, 0.05)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range got.Edges {
		if e.Source == "cause" && e.Target == "target" && e.Lag >= 1 {
			found = true
			if e.PValue > 0.05 {
				t.Fatalf("edge p=%v", e.PValue)
			}
		}
	}
	if !found {
		t.Fatalf("missing cause->target edge: %#v", got.Edges)
	}
}

func TestEstimateEffectRefutations(t *testing.T) {
	series := chainSeries(120, 11)
	got, err := EstimateEffect(series, "cause", "target", nil)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(got.Estimate) < 0.3 {
		t.Fatalf("weak effect %#v", got)
	}
	if len(got.Refutations) != 3 {
		t.Fatalf("refutations=%d", len(got.Refutations))
	}
	if !got.Survived {
		t.Fatalf("true effect failed refutation: %#v", got)
	}
}

func TestCausalRanksBeatCorrelation(t *testing.T) {
	top1, top3, corr1, corr3, n := 0, 0, 0, 0, 12
	for i := 0; i < n; i++ {
		series := chainSeries(140, uint64(20+i))
		graph, err := DiscoverGraph(series, 2, 0.05)
		if err != nil {
			t.Fatal(err)
		}
		ranked := RankRootCauses(series, graph, "target")
		if len(ranked) > 0 && ranked[0]["cause"] == "cause" {
			top1++
		}
		if inTop(ranked, "cause", 3) {
			top3++
		}
		corr := CorrelationBaseline(series, "target")
		if len(corr) > 0 && corr[0] == "cause" {
			corr1++
		}
		if contains(corr, "cause", 3) {
			corr3++
		}
	}
	acc1 := float64(top1) / float64(n)
	acc3 := float64(top3) / float64(n)
	base1 := float64(corr1) / float64(n)
	if acc1 < 0.70 {
		t.Fatalf("top-1 accuracy %.2f", acc1)
	}
	if acc3 < 0.85 {
		t.Fatalf("top-3 accuracy %.2f", acc3)
	}
	if acc1 < base1+0.20 && acc1 < 0.99 {
		t.Fatalf("causal top-1 %.2f not 20pts above correlation %.2f", acc1, base1)
	}
	_ = corr3
}

func TestDiscoverGraphNullIndependent(t *testing.T) {
	rnd := lcg(99)
	series := map[string][]float64{"a": {}, "b": {}, "c": {}}
	for i := 0; i < 80; i++ {
		series["a"] = append(series["a"], rnd())
		series["b"] = append(series["b"], rnd())
		series["c"] = append(series["c"], rnd())
	}
	got, err := DiscoverGraph(series, 2, 0.01)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Edges) > 2 {
		t.Fatalf("null graph too dense: %#v", got.Edges)
	}
}

func inTop(ranked []map[string]any, name string, k int) bool {
	if k > len(ranked) {
		k = len(ranked)
	}
	for i := 0; i < k; i++ {
		if ranked[i]["cause"] == name {
			return true
		}
	}
	return false
}

func contains(names []string, name string, k int) bool {
	if k > len(names) {
		k = len(names)
	}
	for i := 0; i < k; i++ {
		if names[i] == name {
			return true
		}
	}
	return false
}

func TestEstimateEffectLagUsesControlsBeforeTheOutcome(t *testing.T) {
	const n = 2000
	rnd := lcg(5)
	a, m, y := make([]float64, n), make([]float64, n), make([]float64, n)
	for i := range a {
		a[i] = rnd()
		m[i], y[i] = 0.1*rnd(), 0.1*rnd()
		if i > 0 {
			m[i] += a[i-1]
			y[i] += m[i]
		}
	}
	got, err := EstimateEffectLag(map[string][]float64{"A": a, "M": m, "Y": y}, "A", "Y", []string{"M"}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(got.Estimate-1) > 0.1 {
		t.Fatalf("effect through the mediator was adjusted away: %v, want about 1", got.Estimate)
	}

	z, x, w := make([]float64, n), make([]float64, n), make([]float64, n)
	for i := range z {
		z[i] = rnd()
		x[i] = z[i] + 0.3*rnd()
		if i > 0 {
			w[i] = z[i-1] + 0.1*rnd()
		}
	}
	got, err = EstimateEffectLag(map[string][]float64{"Z": z, "X": x, "W": w}, "X", "W", []string{"Z"}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(got.Estimate) > 0.1 {
		t.Fatalf("confounded effect %v, want about 0", got.Estimate)
	}
}

func TestEstimateEffectRefusesUnusableInput(t *testing.T) {
	series := map[string][]float64{"x": {1, 2, 3}, "y": {1, 2, 3}, "short": {1}}
	if _, err := EstimateEffectLag(series, "x", "y", []string{"short"}, 0); err == nil {
		t.Fatal("a control of another length was accepted")
	}
	if _, err := EstimateEffectLag(series, "x", "y", []string{"gone"}, 0); err == nil {
		t.Fatal("a missing control was accepted")
	}
	if _, err := EstimateEffectLag(series, "x", "y", nil, 3); err == nil {
		t.Fatal("a lag as long as the series was accepted")
	}
}

func TestEffectDoesNotDependOnTheTreatmentLevel(t *testing.T) {
	rng := rand.New(rand.NewSource(5))
	x, far, y := make([]float64, 80), make([]float64, 80), make([]float64, 80)
	for i := range x {
		x[i], y[i] = rng.NormFloat64(), rng.NormFloat64()
		far[i] = x[i] + 10000
	}
	want, err := EstimateEffect(map[string][]float64{"x": x, "y": y}, "x", "y", nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := EstimateEffect(map[string][]float64{"x": far, "y": y}, "x", "y", nil)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(got.Estimate-want.Estimate) > 1e-5 || math.Abs(got.PValue-want.PValue) > 1e-5 {
		t.Fatalf("shifted %#v, want %#v", got, want)
	}
	if _, err := EstimateEffect(map[string][]float64{"x": x, "y": y}, "x", "y", []string{"x"}); err == nil {
		t.Fatal("the treatment was accepted as its own control")
	}
}
