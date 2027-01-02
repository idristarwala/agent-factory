package learning

import (
	"math"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func TestNumericScoresDecreaseWithDistance(t *testing.T) {
	d := model.Domain{Scoring: &model.ScoringConfig{Mode: "numeric", Metric: "smape"}}
	s100 := ScoreAnswerConfigured(d, "", model.AnswerGiven, 100.0, 100.0, 0, 1, false)
	s101 := ScoreAnswerConfigured(d, "", model.AnswerGiven, 101.0, 100.0, 0, 1, false)
	s500 := ScoreAnswerConfigured(d, "", model.AnswerGiven, 500.0, 100.0, 0, 1, false)
	if !(s100 > s101 && s101 > s500) {
		t.Fatalf("scores 100=%v 101=%v 500=%v", s100, s101, s500)
	}
	if s100 != 1 {
		t.Fatalf("exact forecast should score 1, got %v", s100)
	}
	if s101 < 0.95 {
		t.Fatalf("101 vs 100 should be near-perfect, got %v", s101)
	}
	if s500 > 0.5 {
		t.Fatalf("500 vs 100 should score poorly, got %v", s500)
	}
}

func TestExactScoringUnchangedWithoutNumericMode(t *testing.T) {
	d := model.Domain{}
	if ScoreAnswerConfigured(d, "", model.AnswerGiven, 101.0, 100.0, 0, 1, false) != 0 {
		t.Fatal("existing domains must keep exact matching")
	}
	if ScoreAnswerConfigured(d, "", model.AnswerGiven, 100.0, 100.0, 0, 1, false) != 1 {
		t.Fatal("exact match should still score 1")
	}
}

func TestZeroAndNegativeActualsStayFinite(t *testing.T) {
	spec := ScoreSpec{Mode: ScoreModeNumeric, Metric: MetricMAPE, Scale: 1, Quantile: 0.5}
	for _, pair := range [][2]float64{{0, 0}, {1, 0}, {0, 1}, {-5, -4}, {-2, 3}} {
		got := ScoreNumeric(pair[0], pair[1], spec)
		if math.IsNaN(got.Score) || math.IsInf(got.Score, 0) {
			t.Fatalf("non-finite score for %v vs %v: %#v", pair[0], pair[1], got)
		}
		if got.Score < 0 || got.Score > 1 {
			t.Fatalf("score out of bounds: %#v", got)
		}
	}
	smapeSpec := spec
	smapeSpec.Metric = MetricSMAPE
	if ScoreNumeric(0, 0, smapeSpec).Score != 1 {
		t.Fatal("0 vs 0 should be perfect")
	}
}

func TestToleranceBoundaries(t *testing.T) {
	abs := 1.0
	rel := 0.02
	spec := ScoreSpec{Mode: ScoreModeNumeric, Metric: MetricMAE, AbsTolerance: abs, Scale: 10}
	if ScoreNumeric(101, 100, spec).Score != 1 {
		t.Fatal("absolute tolerance should accept 101 vs 100")
	}
	if ScoreNumeric(102, 100, spec).Score == 1 {
		t.Fatal("102 vs 100 is outside abs tolerance 1")
	}
	spec.AbsTolerance = 0
	spec.RelTolerance = rel
	if ScoreNumeric(102, 100, spec).Score != 1 {
		t.Fatal("2% relative tolerance should accept 102 vs 100")
	}
	if ScoreNumeric(103, 100, spec).Score == 1 {
		t.Fatal("103 vs 100 is outside 2% relative tolerance")
	}
}

func TestAggregateMetricsMatchHandValues(t *testing.T) {
	forecasts := []float64{110, 90, 100}
	actuals := []float64{100, 100, 100}
	got := AggregateNumeric(forecasts, actuals, ScoreSpec{Scale: 10, Quantile: 0.5})
	if math.Abs(got["mae"]-20.0/3.0) > 1e-9 {
		t.Fatalf("mae=%v", got["mae"])
	}
	if math.Abs(got["rmse"]-math.Sqrt(200.0/3.0)) > 1e-9 {
		t.Fatalf("rmse=%v", got["rmse"])
	}
	if math.Abs(got["wape"]-0.2/3.0) > 1e-9 {
		t.Fatalf("wape=%v", got["wape"])
	}
}

func TestMixedCategoricalAndNumericFields(t *testing.T) {
	d := model.Domain{
		AnswerFields: []model.AnswerField{
			{Name: "forecast", Type: "number", Scoring: &model.ScoringConfig{Mode: "numeric", Metric: "mae"}},
			{Name: "category", Type: "enum"},
		},
	}
	got := map[string]any{"forecast": 101.0, "category": "shoes"}
	want := map[string]any{"forecast": 100.0, "category": "shoes"}
	score, _ := MixFieldScores(d, got, want)
	if score <= 0.5 || score >= 1 {
		t.Fatalf("mixed score=%v", score)
	}
	want["category"] = "apparel"
	score, _ = MixFieldScores(d, got, want)
	if score >= 0.6 {
		t.Fatalf("categorical miss should drop the mix, got %v", score)
	}
}

func TestPinballAndMissingValues(t *testing.T) {
	spec := ScoreSpec{Mode: ScoreModeNumeric, Metric: MetricPinball, Quantile: 0.9, Scale: 10}
	over := ScoreNumeric(120, 100, spec)
	under := ScoreNumeric(80, 100, spec)
	if over.Score <= under.Score {
		t.Fatalf("q=0.9 should penalize under-forecast more: over=%v under=%v", over.Score, under.Score)
	}
	missing := ScoreNumeric("nope", 100, spec)
	if missing.Score != 0 {
		t.Fatalf("missing forecast should score 0, got %#v", missing)
	}
}

func TestMASEIsScaledOnce(t *testing.T) {
	for _, scale := range []float64{1, 10, 100} {
		spec := ScoreSpec{Metric: MetricMASE, Scale: scale}
		if got := boundedScore(metricError(spec, 100+scale, 100, scale), spec, 100); got != 0.5 {
			t.Fatalf("MASE 1 at scale %v scored %v, want 0.5", scale, got)
		}
	}
}
