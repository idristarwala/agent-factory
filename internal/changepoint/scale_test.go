package changepoint

import (
	"math"
	"math/rand"
	"testing"
)

func TestPELTFindsAShiftInASmallRate(t *testing.T) {
	rate, flat := make([]float64, 100), make([]float64, 100)
	for i := range rate {
		rate[i], flat[i] = 0.02, 0.1
		if i >= 50 {
			rate[i] = 0.20
		}
	}
	if got := PELT(rate, Options{}).ChangePoints; len(got) != 1 || got[0] != 50 {
		t.Fatalf("change points %v, want [50]", got)
	}
	for _, cost := range []string{"l2", "var"} {
		if got := PELT(flat, Options{Cost: cost}).ChangePoints; len(got) != 0 {
			t.Fatalf("%s: a constant series was split at %v", cost, got)
		}
	}
}

func TestPELTStaysQuietOnNoise(t *testing.T) {
	split := 0
	for seed := int64(0); seed < 100; seed++ {
		rng := rand.New(rand.NewSource(seed))
		values := make([]float64, 120)
		for i := range values {
			values[i] = 0.05 + 0.01*rng.NormFloat64()
		}
		if len(PELT(values, Options{MinSize: 4}).ChangePoints) > 0 {
			split++
		}
	}
	if split > 5 {
		t.Fatalf("%d of 100 noise series were split", split)
	}
}

func TestAStationarySeasonIsNotAChange(t *testing.T) {
	values := make([]float64, 84)
	for i := range values {
		values[i] = 50 + 10*math.Sin(2*math.Pi*float64(i)/7)
	}
	for index := 2; index < len(values)-2; index++ {
		if got := ClassifyChange(values, index, 7); got.Kind == "seasonality" || got.Kind == "slope" {
			t.Fatalf("index %d reported %#v", index, got)
		}
	}
}

func TestRegimesDoNotDependOnTheUnit(t *testing.T) {
	rng := rand.New(rand.NewSource(3))
	base := make([]float64, 120)
	for i := range base {
		base[i] = 200 + 2*rng.NormFloat64()
		if i < 60 {
			base[i] += 2 * float64(i)
		} else {
			base[i] += 2 * float64(120-i)
		}
	}
	want := DetectRegimes(base, 2, 8)
	slopes := 0
	for _, got := range want {
		if got.Kind == "slope" && got.Index > 50 && got.Index < 70 {
			slopes++
		}
	}
	if slopes == 0 {
		t.Fatalf("slope change missed: %#v", want)
	}
	for _, scale := range []float64{1e-3, 1e6} {
		scaled := make([]float64, len(base))
		for i := range base {
			scaled[i] = base[i] * scale
		}
		got := DetectRegimes(scaled, 2, 8)
		if len(got) != len(want) {
			t.Fatalf("scale %g: %#v, want %#v", scale, got, want)
		}
		for i := range got {
			if got[i].Kind != want[i].Kind || got[i].Index != want[i].Index || math.Abs(got[i].Confidence-want[i].Confidence) > 1e-6 {
				t.Fatalf("scale %g: %#v, want %#v", scale, got[i], want[i])
			}
		}
	}
}

func TestNoiseHasNoSlopeChange(t *testing.T) {
	found := 0
	for seed := int64(0); seed < 100; seed++ {
		rng := rand.New(rand.NewSource(seed))
		values := make([]float64, 120)
		for i := range values {
			values[i] = 1e4 + 50*rng.NormFloat64()
		}
		if len(scanFeatureShift(values, 7, "slope")) > 0 {
			found++
		}
	}
	if found > 5 {
		t.Fatalf("%d of 100 noise series had a slope change", found)
	}
}
