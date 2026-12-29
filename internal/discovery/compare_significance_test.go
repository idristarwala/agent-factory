package discovery

import (
	"fmt"
	"math"
	"math/rand"
	"testing"

	"github.com/idristarwala/agent-factory/internal/learning"
)

func boolToRate(v bool) float64 {
	if v {
		return 1
	}
	return 0
}

func candidateFor(t *testing.T, got Result, dim, value string) Candidate {
	t.Helper()
	for _, cand := range got.Candidates {
		if fmt.Sprint(cand.Slice.Dimensions[dim]) == value {
			return cand
		}
	}
	t.Fatalf("missing slice %s=%s in %#v", dim, value, got.Candidates)
	return Candidate{}
}

func TestCompareUpwardContinuousAnomalyIsSignificant(t *testing.T) {
	var records []Record
	for i := 0; i < 12; i++ {
		records = append(records, Record{
			ID:     fmt.Sprintf("slow-%d", i),
			Fields: map[string]any{"service": "slow", "latency_ms": 500.0 + float64(i%3)},
		})
		records = append(records, Record{
			ID:     fmt.Sprintf("fast-%d", i),
			Fields: map[string]any{"service": "fast", "latency_ms": 20.0 + float64(i%3)},
		})
	}
	got, err := Compare(records, Options{GroupBy: []string{"service"}, Measure: "latency_ms", MinSupport: 3})
	if err != nil {
		t.Fatal(err)
	}
	slow := candidateFor(t, got, "service", "slow")
	if slow.MeasureMean == nil || *slow.MeasureMean < 400 {
		t.Fatalf("slow mean=%v", slow.MeasureMean)
	}
	if !learning.ValidPValue(slow.PValue) {
		t.Fatalf("upward anomaly p-value is not finite in [0,1]: %v", slow.PValue)
	}
	if slow.PValue >= 0.05 {
		t.Fatalf("upward latency anomaly 500ms vs 20ms should be significant, p=%v", slow.PValue)
	}
}

func TestCompareDownwardContinuousAnomalyIsSignificant(t *testing.T) {
	var records []Record
	for i := 0; i < 12; i++ {
		records = append(records, Record{
			ID:     fmt.Sprintf("low-%d", i),
			Fields: map[string]any{"service": "low", "latency_ms": 20.0 + float64(i%3)},
		})
		records = append(records, Record{
			ID:     fmt.Sprintf("high-%d", i),
			Fields: map[string]any{"service": "high", "latency_ms": 500.0 + float64(i%3)},
		})
	}
	got, err := Compare(records, Options{GroupBy: []string{"service"}, Measure: "latency_ms", MinSupport: 3})
	if err != nil {
		t.Fatal(err)
	}
	low := candidateFor(t, got, "service", "low")
	if !learning.ValidPValue(low.PValue) || low.PValue >= 0.05 {
		t.Fatalf("downward latency anomaly should be significant, p=%v", low.PValue)
	}
}

func TestCompareHighVarianceNoiseIsNotSignificant(t *testing.T) {
	// Means differ enough to clear the effect-size floor, but both groups are
	// noisy enough that a variance-aware test must not call the slice significant.
	slice := []float64{10, 90, 20, 80, 15, 85, 25, 75}
	rest := []float64{40, 120, 50, 110, 45, 115, 55, 105, 35, 125, 60, 100}
	var records []Record
	for i, v := range slice {
		records = append(records, Record{ID: fmt.Sprintf("n-%d", i), Fields: map[string]any{"bucket": "noise", "value": v}})
	}
	for i, v := range rest {
		records = append(records, Record{ID: fmt.Sprintf("r-%d", i), Fields: map[string]any{"bucket": "rest", "value": v}})
	}
	got, err := Compare(records, Options{GroupBy: []string{"bucket"}, Measure: "value", MinSupport: 3})
	if err != nil {
		t.Fatal(err)
	}
	noise := candidateFor(t, got, "bucket", "noise")
	if !learning.ValidPValue(noise.PValue) {
		t.Fatalf("noise p-value invalid: %v", noise.PValue)
	}
	if noise.PValue < 0.05 {
		t.Fatalf("high-variance noise should be non-significant, p=%v effect=%v", noise.PValue, noise.EffectSize)
	}
}

func TestCompareBinaryRateUsesRestRate(t *testing.T) {
	var records []Record
	for i := 0; i < 40; i++ {
		hit := i < 10 // 25% error slice
		records = append(records, Record{
			ID:     fmt.Sprintf("hot-%d", i),
			Fields: map[string]any{"lane": "hot", "load": 1.0, "error": boolToRate(hit)},
		})
	}
	for i := 0; i < 100; i++ {
		hit := i == 0 // 1% baseline
		records = append(records, Record{
			ID:     fmt.Sprintf("cold-%d", i),
			Fields: map[string]any{"lane": "cold", "load": 1.0, "error": boolToRate(hit)},
		})
	}
	got, err := Compare(records, Options{GroupBy: []string{"lane"}, Measure: "load", Outcome: "error", MinSupport: 3})
	if err != nil {
		t.Fatal(err)
	}
	hot := candidateFor(t, got, "lane", "hot")
	if hot.Rate == nil || hot.RestRate == nil {
		t.Fatalf("missing rates %#v", hot)
	}
	if math.Abs(*hot.Rate-0.25) > 1e-9 || math.Abs(*hot.RestRate-0.01) > 1e-9 {
		t.Fatalf("rates slice=%v rest=%v", *hot.Rate, *hot.RestRate)
	}
	if !learning.ValidPValue(hot.PValue) || hot.PValue >= 0.05 {
		t.Fatalf("25%% error slice vs 1%% baseline should be significant, p=%v", hot.PValue)
	}
}

func TestCompareMatchedBinaryRatesAreNotSignificant(t *testing.T) {
	var records []Record
	for _, lane := range []string{"a", "b"} {
		for i := 0; i < 40; i++ {
			records = append(records, Record{
				ID:     fmt.Sprintf("%s-%d", lane, i),
				Fields: map[string]any{"lane": lane, "load": 1.0, "error": boolToRate(i < 26)}, // 65%
			})
		}
	}
	got, err := Compare(records, Options{GroupBy: []string{"lane"}, Measure: "load", Outcome: "error", MinSupport: 3})
	if err != nil {
		t.Fatal(err)
	}
	for _, cand := range got.Candidates {
		if cand.Rate == nil || cand.RestRate == nil {
			continue
		}
		if math.Abs(*cand.Rate-*cand.RestRate) < 1e-9 && cand.PValue < 0.5 {
			t.Fatalf("65%% slice vs 65%% baseline should have p ~ 1, got p=%v slice=%#v", cand.PValue, cand.Slice)
		}
	}
}

func TestCompareNullDistributionFalsePositiveRate(t *testing.T) {
	rng := rand.New(rand.NewSource(536))
	const trials = 80
	fp := 0
	for trial := 0; trial < trials; trial++ {
		var records []Record
		for i := 0; i < 24; i++ {
			records = append(records, Record{
				ID: fmt.Sprintf("t%d-a-%d", trial, i),
				Fields: map[string]any{
					"group": "a",
					"value": rng.NormFloat64(),
					"error": boolToRate(rng.Float64() < 0.2),
				},
			})
			records = append(records, Record{
				ID: fmt.Sprintf("t%d-b-%d", trial, i),
				Fields: map[string]any{
					"group": "b",
					"value": rng.NormFloat64(),
					"error": boolToRate(rng.Float64() < 0.2),
				},
			})
		}
		cont, err := Compare(records, Options{GroupBy: []string{"group"}, Measure: "value", MinSupport: 3})
		if err != nil {
			t.Fatal(err)
		}
		for _, cand := range cont.Candidates {
			if cand.PValue < 0.05 {
				fp++
				break
			}
		}
		bin, err := Compare(records, Options{GroupBy: []string{"group"}, Measure: "value", Outcome: "error", MinSupport: 3})
		if err != nil {
			t.Fatal(err)
		}
		for _, cand := range bin.Candidates {
			if cand.PValue < 0.05 {
				fp++
				break
			}
		}
	}
	// Two families per trial. Bound the combined false-positive rate at 5%.
	rate := float64(fp) / float64(trials*2)
	if rate > 0.05 {
		t.Fatalf("null false-positive rate %.3f exceeds 5%% (%d / %d)", rate, fp, trials*2)
	}
}
