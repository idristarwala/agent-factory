package timeseries

import (
	"math"
	"testing"
	"time"
)

func seasonalSeries(n, period int, amp, trend float64) []float64 {
	out := make([]float64, n)
	for i := 0; i < n; i++ {
		out[i] = 10 + trend*float64(i) + amp*math.Sin(2*math.Pi*float64(i)/float64(period))
	}
	return out
}

func TestScoreAnomaliesFindsPlantedSpikesOnTrendAndSeason(t *testing.T) {
	values := seasonalSeries(192, 24, 2, 0.03)
	values[40] += 18
	values[130] -= 16
	got := ScoreAnomalies(values, []int{24}, 3.5)
	if got.N != 192 {
		t.Fatalf("n=%d", got.N)
	}
	if len(got.Scores) != 192 {
		t.Fatalf("scores truncated: %d", len(got.Scores))
	}
	if !containsIndex(got.Point, 40) || !containsIndex(got.Point, 130) {
		t.Fatalf("missed planted spikes: %#v", got.Point)
	}
	if got.ResidualMAD <= 0 {
		t.Fatal("expected residual MAD")
	}
}

func TestScoreAnomaliesDoesNotStopAt64(t *testing.T) {
	values := make([]float64, 200)
	for i := range values {
		values[i] = 5
	}
	for i := 0; i < 80; i++ {
		values[i*2+1] = 40
	}
	got := ScoreAnomalies(values, []int{24}, 3.5)
	if len(got.Scores) != 200 {
		t.Fatalf("scores truncated at %d", len(got.Scores))
	}
	if len(got.Point) <= 64 {
		t.Fatalf("expected more than 64 scored anomalies, got %d", len(got.Point))
	}
}

func TestScoreAnomaliesNullSeriesStaysQuiet(t *testing.T) {
	values := seasonalSeries(96, 12, 1.5, 0)
	got := ScoreAnomalies(values, []int{12}, 3.5)
	if len(got.Point) != 0 {
		t.Fatalf("null series flagged %d points: %#v", len(got.Point), got.Point)
	}
}

func TestMSTLHandlesTwoSeasons(t *testing.T) {
	n := 240
	values := make([]float64, n)
	for i := 0; i < n; i++ {
		values[i] = math.Sin(2*math.Pi*float64(i)/12) + 0.6*math.Sin(2*math.Pi*float64(i)/24)
	}
	got := MSTL(values, []int{12, 24})
	if len(got.Residual) != n {
		t.Fatalf("residual n=%d", len(got.Residual))
	}
	if MAD(got.Residual) >= MAD(values) {
		t.Fatalf("MSTL residual MAD %v not below raw %v", MAD(got.Residual), MAD(values))
	}
}

func TestPELTFindsMultipleMeanShifts(t *testing.T) {
	values := make([]float64, 90)
	for i := 0; i < 30; i++ {
		values[i] = 1
		values[30+i] = 8
		values[60+i] = 2
	}
	got := PELT(values, 8, 4)
	if len(got) < 2 {
		t.Fatalf("expected at least two change points, got %#v", got)
	}
	if !nearAny(got, 30, 3) || !nearAny(got, 60, 3) {
		t.Fatalf("change points %#v missed 30/60", got)
	}
}

func TestBOCPDFindsOnlineShift(t *testing.T) {
	values := make([]float64, 80)
	for i := 0; i < 40; i++ {
		values[i] = 0.1 * float64(i%3)
		values[40+i] = 6 + 0.1*float64(i%3)
	}
	got := BOCPD(values, 1.0/40.0, 0.2)
	if len(got) == 0 {
		t.Fatal("BOCPD found no change")
	}
	if !nearAny(got, 40, 6) {
		t.Fatalf("BOCPD %#v missed shift near 40", got)
	}
	for _, cp := range got {
		if cp.Score < 0.2 || cp.Score > 1 {
			t.Fatalf("score %g is not the probability that confirmed the change", cp.Score)
		}
	}
}

func TestDetectChangepointsMergesBothMethods(t *testing.T) {
	values := make([]float64, 80)
	for i := range values {
		values[i] = 1000 + 5*float64(i*37%11)
		if i >= 40 {
			values[i] += 400
		}
	}
	online := DetectChangepoints(values, "bocpd", 0)
	if len(online) != 1 || online[0].Method != "bocpd" || !nearAny(online, 40, 2) {
		t.Fatalf("online change points %#v, want one near 40", online)
	}
	near := 0
	for _, cp := range DetectChangepoints(values, "", 0) {
		if absInt(cp.Index-40) <= 3 {
			near++
		}
	}
	if near != 1 {
		t.Fatalf("the change both methods found is listed %d times", near)
	}
	if got := BOCPD(values[:7], 0, 0); got != nil {
		t.Fatalf("seven points gave %#v", got)
	}
}

func TestDetectChangepointsNullHasNoHits(t *testing.T) {
	values := make([]float64, 64)
	for i := range values {
		values[i] = 3
	}
	if got := DetectChangepoints(values, "pelt", 20); len(got) != 0 {
		t.Fatalf("constant series produced %#v", got)
	}
}

func TestSubsequenceScorerFlagsDiscord(t *testing.T) {
	values := seasonalSeries(128, 16, 1, 0)
	for i := 70; i < 78; i++ {
		values[i] += 9
	}
	got := ScoreSubsequences(values, 8)
	if len(got.Scores) != 128 {
		t.Fatalf("scores n=%d", len(got.Scores))
	}
	hit := false
	for _, idx := range got.Discords {
		if idx >= 68 && idx <= 80 {
			hit = true
		}
	}
	if !hit {
		t.Fatalf("discords %#v missed planted subsequence", got.Discords)
	}
}

func TestVUSPrefersAlignedScoresAndIgnoresPAInflation(t *testing.T) {
	n := 80
	labels := make([]int, n)
	good := make([]float64, n)
	bad := make([]float64, n)
	for i := 30; i < 38; i++ {
		labels[i] = 1
		good[i] = 10
	}
	for i := range bad {
		bad[i] = 0.1
	}
	// A single hit inside a long anomaly inflates point-adjusted F1 but not VUS-PR.
	bad[33] = 9
	aligned := VUS(good, labels, 4)
	weak := VUS(bad, labels, 4)
	if aligned.VUSPR <= weak.VUSPR {
		t.Fatalf("aligned VUS-PR %v should beat weak %v", aligned.VUSPR, weak.VUSPR)
	}
	if aligned.VUSROC <= 0.5 {
		t.Fatalf("aligned VUS-ROC %v", aligned.VUSROC)
	}
}

func TestVUSNullLabelsAreZero(t *testing.T) {
	scores := []float64{0.1, 0.2, 0.3, 0.4, 0.5, 0.6, 0.7, 0.8}
	labels := []int{0, 0, 0, 0, 0, 0, 0, 0}
	got := VUS(scores, labels, 2)
	if got.VUSPR != 0 {
		t.Fatalf("null VUS-PR=%v", got.VUSPR)
	}
}

func containsIndex(points []AnomalyPoint, idx int) bool {
	for _, p := range points {
		if p.Index == idx {
			return true
		}
	}
	return false
}

func nearAny(cps []ChangePoint, target, tol int) bool {
	for _, cp := range cps {
		if absInt(cp.Index-target) <= tol {
			return true
		}
	}
	return false
}

func TestMSTLSeparatesTwoSeasons(t *testing.T) {
	n := 168
	values := make([]float64, n)
	for i := range values {
		values[i] = math.Sin(2*math.Pi*float64(i)/7) + 0.6*math.Sin(2*math.Pi*float64(i)/12)
	}
	got := MSTL(values, []int{7, 12})
	if MAD(got.Residual) > 0.2*MAD(values) {
		t.Fatalf("residual MAD %v is not well below raw %v", MAD(got.Residual), MAD(values))
	}
	for i, want := range []float64{1, 0.6} {
		if amp := math.Sqrt(2 * Variance(got.Seasons[i])); math.Abs(amp-want) > 0.15 {
			t.Fatalf("season %d amplitude %v, want about %v", got.Periods[i], amp, want)
		}
	}
}

func TestVUSGroupsTiedScores(t *testing.T) {
	flat := []float64{0, 0, 0, 0}
	for _, labels := range [][]int{{0, 0, 1, 1}, {1, 1, 0, 0}} {
		if got := rocAUC(rankGroups(flat), labels); got != 0.5 {
			t.Fatalf("roc of tied scores with labels %v = %v, want 0.5", labels, got)
		}
		if got := prAUC(rankGroups(flat), labels); got != 0.5 {
			t.Fatalf("pr of tied scores with labels %v = %v, want the 0.5 base rate", labels, got)
		}
		// The buffer widens the label, so only the unbuffered half has both classes in every run.
		if got := VUS(flat, labels, 1); got.VUSROC != 0.5 {
			t.Fatalf("vus_roc=%v, want 0.5", got.VUSROC)
		}
	}
}

func TestVUSHandlesLongSeries(t *testing.T) {
	n := 5000
	scores, labels := make([]float64, n), make([]int, n)
	for i := range scores {
		scores[i] = float64((i * 7919) % n)
		if i%500 < 40 {
			labels[i] = 1
		}
	}
	start := time.Now()
	VUS(scores, labels, 0)
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("VUS on %d points took %s", n, took)
	}
}
