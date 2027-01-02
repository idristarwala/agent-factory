package timeseries

import (
	"math"
	"testing"
)

func TestOnlyTheOddStretchIsADiscord(t *testing.T) {
	values := make([]float64, 96)
	for i := range values {
		values[i] = math.Sin(2 * math.Pi * float64(i) / 8)
	}
	for _, score := range ScoreSubsequences(values, 8).Scores {
		if score != 0 {
			t.Fatalf("a repeated motif scored %v", score)
		}
	}
	for i := 48; i < 56; i++ {
		values[i] = 2 - 0.5*float64(i%3)
	}
	got := ScoreSubsequences(values, 8)
	if len(got.Discords) == 0 || got.Discords[0] < 44 || got.Discords[0] > 60 {
		t.Fatalf("planted discord is not first: %v", got.Discords)
	}
	if got.Scores[8] != 0 || got.Scores[88] != 0 {
		t.Fatalf("a repeated motif scored beside a discord: %v %v", got.Scores[8], got.Scores[88])
	}
}

func TestALowDistanceIsNotUnusual(t *testing.T) {
	if got := upperRobustZ(1, 5, 1, 1e-6); got != 0 {
		t.Fatalf("below the median scored %v", got)
	}
	if got := upperRobustZ(5+2*madScale, 5, 1, 1e-6); math.Abs(got-2) > 1e-9 {
		t.Fatalf("two scaled deviations scored %v", got)
	}
}
