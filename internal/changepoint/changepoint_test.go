package changepoint

import (
	"math"
	"math/rand"
	"reflect"
	"slices"
	"testing"
)

func TestPELTFindsMeanShift(t *testing.T) {
	values := make([]float64, 80)
	for i := 0; i < 40; i++ {
		values[i] = 2
	}
	for i := 40; i < 80; i++ {
		values[i] = 12
	}
	got := PELT(values, Options{MinSize: 6})
	if len(got.ChangePoints) == 0 {
		t.Fatalf("expected a change point, got %#v", got)
	}
	found := false
	for _, idx := range got.ChangePoints {
		if idx >= 36 && idx <= 44 {
			found = true
		}
	}
	if !found {
		t.Fatalf("change points %v not near 40", got.ChangePoints)
	}
}

func TestPELTQuietSeriesStaysUnsplit(t *testing.T) {
	values := make([]float64, 60)
	for i := range values {
		values[i] = 5 + float64(i%3)*0.01
	}
	got := PELT(values, Options{MinSize: 8, Penalty: 50})
	if len(got.ChangePoints) != 0 {
		t.Fatalf("quiet series split at %v", got.ChangePoints)
	}
}

func TestClassifyVarianceAndSeasonality(t *testing.T) {
	values := make([]float64, 64)
	for i := 0; i < 32; i++ {
		values[i] = 10
	}
	for i := 32; i < 64; i++ {
		if i%2 == 0 {
			values[i] = 20
		} else {
			values[i] = 1
		}
	}
	got := ClassifyChange(values, 32, 4)
	if got.Kind != "variance" && got.Kind != "seasonality" && got.Kind != "level" {
		t.Fatalf("kind=%s", got.Kind)
	}
}

func TestDetectRegimesVarianceAndSeasonality(t *testing.T) {
	vals := make([]float64, 80)
	for i := 0; i < 40; i++ {
		vals[i] = 10
	}
	for i := 40; i < 80; i++ {
		if i%2 == 0 {
			vals[i] = 18
		} else {
			vals[i] = 2
		}
	}
	got := DetectRegimes(vals, 7, 8)
	if len(got) == 0 {
		t.Fatalf("variance regime missed; pelt=%v", PELT(vals, Options{MinSize: 7, Cost: "var", Penalty: 12}))
	}
	seas := make([]float64, 80)
	for i := 0; i < 40; i++ {
		if i%7 < 3 {
			seas[i] = 15
		} else {
			seas[i] = 5
		}
	}
	for i := 40; i < 80; i++ {
		if i%7 >= 4 {
			seas[i] = 15
		} else {
			seas[i] = 5
		}
	}
	got = DetectRegimes(seas, 7, 8)
	if len(got) == 0 {
		t.Fatal("seasonality regime missed")
	}
}

func TestBOCPDDetectsShift(t *testing.T) {
	values := make([]float64, 50)
	for i := 0; i < 25; i++ {
		values[i] = 1
	}
	for i := 25; i < 50; i++ {
		values[i] = 8
	}
	got := BOCPD(values, BOCPDOptions{Hazard: 0.05, Threshold: 0.3})
	if got.N != 50 {
		t.Fatalf("n=%d", got.N)
	}
	if len(got.ChangePoints) != 1 || got.ChangePoints[0] < 24 || got.ChangePoints[0] > 26 {
		t.Fatalf("change points %v, want one near 25", got.ChangePoints)
	}
	if len(got.Scores) != 1 || got.Scores[0] < 0.3 {
		t.Fatalf("scores %v do not match the change", got.Scores)
	}
	low, high := 1.0, 0.0
	for _, p := range got.PChange {
		low, high = math.Min(low, p), math.Max(high, p)
	}
	if low > 0.1 || high < 0.9 {
		t.Fatalf("change probability stays between %g and %g", low, high)
	}
}

// noisySeries has neighbors correlated at rho and a level that moves by shift,
// in noise units, halfway through.
func noisySeries(seed int64, n int, level, noise, rho, shift float64) []float64 {
	rng := rand.New(rand.NewSource(seed))
	values := make([]float64, n)
	prev := 0.0
	for i := range values {
		prev = rho*prev + math.Sqrt(1-rho*rho)*rng.NormFloat64()
		values[i] = level + noise*prev
		if i >= n/2 {
			values[i] += noise * shift
		}
	}
	return values
}

func TestBOCPDFindsShiftsInAnyUnit(t *testing.T) {
	for _, unit := range []struct{ level, noise float64 }{{0, 1}, {0.5, 0.01}, {1000, 30}, {1e6, 1e4}} {
		for seed := int64(0); seed < 20; seed++ {
			got := BOCPD(noisySeries(seed, 120, unit.level, unit.noise, 0, 5), BOCPDOptions{})
			if len(got.ChangePoints) != 1 || got.ChangePoints[0] < 58 || got.ChangePoints[0] > 62 {
				t.Fatalf("level %g seed %d: change points %v, want one near 60", unit.level, seed, got.ChangePoints)
			}
		}
	}
}

func TestBOCPDStaysQuietWithoutAShift(t *testing.T) {
	// 400 points also covers series longer than the run lengths that are kept.
	for _, n := range []int{120, 400} {
		for _, rho := range []float64{0, 0.5, 0.8} {
			alarms := 0
			for seed := int64(0); seed < 20; seed++ {
				if len(BOCPD(noisySeries(seed, n, 1000, 30, rho, 0), BOCPDOptions{}).ChangePoints) > 0 {
					alarms++
				}
			}
			if alarms > 2 {
				t.Errorf("n=%d rho=%g: %d of 20 stationary series reported a change", n, rho, alarms)
			}
		}
	}
	if got := BOCPD(make([]float64, 300), BOCPDOptions{}); len(got.ChangePoints) != 0 {
		t.Fatalf("constant series split at %v", got.ChangePoints)
	}
}

func TestBOCPDIgnoresASingleSpike(t *testing.T) {
	alarms := 0
	for seed := int64(0); seed < 20; seed++ {
		values := noisySeries(seed, 120, 1000, 30, 0, 0)
		values[40] += 300
		if len(BOCPD(values, BOCPDOptions{}).ChangePoints) > 0 {
			alarms++
		}
	}
	if alarms > 1 {
		t.Fatalf("%d of 20 single spikes reported as a new regime", alarms)
	}
}

func TestBOCPDLaterPointsDoNotChangeEarlierResults(t *testing.T) {
	for name, tail := range map[string]struct{ level, noise float64 }{
		"wild": {5000, 300}, "same regime": {1120, 30}, "higher": {1240, 30}, "quiet": {1120, 5},
	} {
		for seed := int64(0); seed < 20; seed++ {
			prefix := noisySeries(seed, 120, 1000, 30, 0.3, 4)
			whole := append(append([]float64{}, prefix...), noisySeries(seed+100, 120, tail.level, tail.noise, 0, 0)...)
			alone, longer := BOCPD(prefix, BOCPDOptions{}), BOCPD(whole, BOCPDOptions{})
			if !reflect.DeepEqual(alone.PChange, longer.PChange[:120]) || !reflect.DeepEqual(alone.RunLength, longer.RunLength[:120]) {
				t.Fatalf("%s, seed %d: later points changed earlier probabilities", name, seed)
			}
			// A change is confirmed a few points after it starts, so the longer
			// series may add one near the end of the prefix but never drop one.
			n := len(alone.ChangePoints)
			if len(longer.ChangePoints) < n || !slices.Equal(alone.ChangePoints, longer.ChangePoints[:n]) {
				t.Fatalf("%s, seed %d: %v became %v", name, seed, alone.ChangePoints, longer.ChangePoints)
			}
			for _, idx := range longer.ChangePoints[n:] {
				if idx <= 120-bocpdRecent {
					t.Fatalf("%s, seed %d: later points added a change at %d", name, seed, idx)
				}
			}
		}
	}
}

func TestBOCPDFindsTheFirstSalesAfterZeros(t *testing.T) {
	values := make([]float64, 80)
	for i := 40; i < 80; i++ {
		values[i] = 20 + float64(i*37%11)
	}
	got := BOCPD(values, BOCPDOptions{})
	if len(got.ChangePoints) != 1 || got.ChangePoints[0] < 39 || got.ChangePoints[0] > 42 {
		t.Fatalf("change points %v, want one near 40", got.ChangePoints)
	}
}

func TestBOCPDUsesAnExplicitPrior(t *testing.T) {
	values := noisySeries(1, 120, 10, 1, 0, 6)
	got := BOCPD(values, BOCPDOptions{Mu0: 10, Beta0: 1, MaxRunKeep: 1})
	if len(got.ChangePoints) != 1 || got.ChangePoints[0] < 58 || got.ChangePoints[0] > 62 {
		t.Fatalf("change points %v, want one near 60", got.ChangePoints)
	}
}

func TestSegmentCostMatchesDirectSum(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	values := make([]float64, 200)
	for i := range values {
		values[i] = 1000 + rng.NormFloat64()*3
	}
	l2, spread := segmentCost(values, "l2"), segmentCost(values, "var")
	for start := 0; start < len(values); start += 17 {
		for end := start + 2; end <= len(values); end += 13 {
			segment := values[start:end]
			n := float64(len(segment))
			want := variance(segment) * (n - 1)
			if got := l2(start, end); math.Abs(got-want) > 1e-6 {
				t.Fatalf("l2 cost of [%d:%d] = %g, want %g", start, end, got, want)
			}
			want = n * math.Log(variance(segment))
			if got := spread(start, end); math.Abs(got-want) > 1e-6 {
				t.Fatalf("var cost of [%d:%d] = %g, want %g", start, end, got, want)
			}
		}
	}
}
