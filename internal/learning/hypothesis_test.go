package learning

import (
	"math"
	"math/rand"
	"testing"
)

func TestFisherAndRestRateBoundaries(t *testing.T) {
	sig := RateDifferencePValue(10, 40, 1, 100)
	if !ValidPValue(sig) || sig >= 0.05 {
		t.Fatalf("25%% vs 1%% should be significant, p=%v", sig)
	}
	matched := RateDifferencePValue(26, 40, 26, 40)
	if !ValidPValue(matched) || matched < 0.99 {
		t.Fatalf("65%% vs 65%% should have p ~ 1, p=%v", matched)
	}
	if TwoSidedBinomial(3, 2) != ClampPValue(2*BinomialTail(3, 5)) {
		t.Fatalf("two-sided identity drifted")
	}
	if math.Abs(BinomialTail(53, 100)-0.30865) > 1e-4 {
		t.Fatalf("lesson one-sided tail must stay unchanged: %v", BinomialTail(53, 100))
	}
}

func TestWelchAndMannWhitneyDirections(t *testing.T) {
	upSample := []float64{500, 501, 499, 500, 502, 498, 500, 501, 499, 500, 500, 501}
	upRest := []float64{20, 21, 19, 20, 22, 18, 20, 21, 19, 20, 20, 21}
	up := ContinuousTwoSamplePValue(upSample, upRest)
	if !ValidPValue(up) || up >= 0.05 {
		t.Fatalf("upward anomaly p=%v", up)
	}
	down := ContinuousTwoSamplePValue(upRest, upSample)
	if !ValidPValue(down) || down >= 0.05 {
		t.Fatalf("downward anomaly p=%v", down)
	}
	noiseA := []float64{10, 90, 20, 80, 15, 85, 25, 75, 12, 88}
	noiseB := []float64{40, 120, 50, 110, 45, 115, 55, 105, 35, 125}
	noise := WelchTTest(noiseA, noiseB)
	if !ValidPValue(noise) || noise < 0.05 {
		t.Fatalf("high-variance noise p=%v", noise)
	}
}

func TestRateAndContinuousNullFalsePositiveRate(t *testing.T) {
	rng := rand.New(rand.NewSource(536))
	const trials = 200
	fp := 0
	for i := 0; i < trials; i++ {
		sliceHits, restHits := 0, 0
		for j := 0; j < 30; j++ {
			if rng.Float64() < 0.2 {
				sliceHits++
			}
			if rng.Float64() < 0.2 {
				restHits++
			}
		}
		if RateDifferencePValue(sliceHits, 30, restHits, 30) < 0.05 {
			fp++
		}
		a := make([]float64, 16)
		b := make([]float64, 16)
		for j := 0; j < 16; j++ {
			a[j] = rng.NormFloat64()
			b[j] = rng.NormFloat64()
		}
		if ContinuousTwoSamplePValue(a, b) < 0.05 {
			fp++
		}
	}
	rate := float64(fp) / float64(trials*2)
	if rate > 0.05 {
		t.Fatalf("null false-positive rate %.3f exceeds 5%% (%d / %d)", rate, fp, trials*2)
	}
}
