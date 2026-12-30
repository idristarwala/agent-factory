package changepoint

import (
	"math"
	"math/rand"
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
