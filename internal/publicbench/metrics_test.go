package publicbench

import (
	"math"
	"testing"
)

func TestHandCalculatedAUROCAndVUS(t *testing.T) {
	scores := []float64{0.1, 0.4, 0.35, 0.8}
	labels := []int{0, 0, 1, 1}
	auc, err := AUROC(scores, labels)
	if err != nil {
		t.Fatal(err)
	}
	// pairs: 0.35>0.1, 0.35<0.4, 0.8>0.1, 0.8>0.4 => 3/4
	if math.Abs(auc-0.75) > 1e-9 {
		t.Fatalf("auroc %v", auc)
	}
	vus, err := VUSROC(scores, labels, 0)
	if err != nil || math.Abs(vus-auc) > 1e-9 {
		t.Fatalf("vus window 0 should equal auroc: %v %v", vus, err)
	}
	pr, err := AUPRC([]float64{0.9, 0.8, 0.1}, []int{1, 0, 1})
	if err != nil {
		t.Fatal(err)
	}
	// ranked: 0.9(y1) p=1; 0.8(y0); 0.1(y1) p=2/3; AP=(1+2/3)/2=0.8333
	if math.Abs(pr-(1.0+2.0/3.0)/2.0) > 1e-9 {
		t.Fatalf("auprc %v", pr)
	}
}

func TestWRMSSEAndWSPLHandExample(t *testing.T) {
	series := []SeriesForecast{{
		ID: "s1", Train: []float64{1, 2, 3, 4}, Actual: []float64{5, 6}, Point: []float64{5, 6}, Weight: 1,
		Quantiles: map[string][]float64{
			"0.005": {5, 6}, "0.025": {5, 6}, "0.165": {5, 6}, "0.250": {5, 6}, "0.500": {5, 6},
			"0.5": {5, 6}, "0.750": {5, 6}, "0.75": {5, 6}, "0.835": {5, 6}, "0.975": {5, 6}, "0.995": {5, 6},
		},
	}}
	w, err := WRMSSE(series)
	if err != nil || w != 0 {
		t.Fatalf("perfect wrmsse %v %v", w, err)
	}
	spl, err := WSPL(series)
	if err != nil || spl != 0 {
		t.Fatalf("perfect wspl %v %v", spl, err)
	}
}

func TestPassHatK(t *testing.T) {
	got := PassHatK([][]bool{{true, true}, {true, false}, {true, true}})
	if math.Abs(got-2.0/3.0) > 1e-9 {
		t.Fatalf("pass^k %v", got)
	}
}

func TestNaNRejected(t *testing.T) {
	if _, err := AUROC([]float64{math.NaN()}, []int{1}); err == nil {
		t.Fatal("expected NaN rejection")
	}
}

func TestAUPRCCountsTiedScoresTogether(t *testing.T) {
	for _, labels := range [][]int{{1, 1, 0, 0}, {0, 0, 1, 1}} {
		if got, err := AUPRC([]float64{0, 0, 0, 0}, labels); err != nil || got != 0.5 {
			t.Fatalf("labels %v: got %v %v, want the base rate 0.5", labels, got, err)
		}
	}
	// One clear hit, then a tie of one hit and one miss.
	if got, _ := AUPRC([]float64{0.9, 0.5, 0.5}, []int{1, 0, 1}); got < 0.833 || got > 0.834 {
		t.Fatalf("got %v, want (1 + 2/3) / 2", got)
	}
}
