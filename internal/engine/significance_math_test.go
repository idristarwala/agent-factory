package engine

import (
	"fmt"
	"math"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestSQLSliceSearchRateAgainstRest(t *testing.T) {
	var records []map[string]any
	for i := 0; i < 40; i++ {
		outcome := 0.0
		if i < 10 {
			outcome = 1.0
		}
		records = append(records, map[string]any{"store_id": "S1", "category": "hot", "outcome": outcome})
	}
	for i := 0; i < 100; i++ {
		outcome := 0.0
		if i == 0 {
			outcome = 1.0
		}
		records = append(records, map[string]any{"store_id": "S2", "category": "cold", "outcome": outcome})
	}
	found := SQLSliceSearch(records, []string{"store_id", "category"}, "outcome", 0.05)
	if len(found) == 0 {
		t.Fatal("25% error slice vs 1% baseline should be significant against RestRate")
	}
	hot := false
	for _, row := range found {
		slice, _ := row["slice"].(map[string]any)
		if fmt.Sprint(slice["category"]) == "hot" {
			hot = true
			p, _ := row["raw_p"].(float64)
			if !learning.ValidPValue(p) || p >= 0.05 {
				t.Fatalf("hot slice raw_p=%v", row["raw_p"])
			}
		}
	}
	if !hot {
		t.Fatalf("expected hot slice in %#v", found)
	}
}

func TestSQLSliceSearchMatchedRatesAreNotSignificant(t *testing.T) {
	var records []map[string]any
	for _, store := range []string{"S1", "S2"} {
		for i := 0; i < 40; i++ {
			outcome := 0.0
			if i < 26 {
				outcome = 1.0
			}
			records = append(records, map[string]any{"store_id": store, "category": "same", "outcome": outcome})
		}
	}
	found := SQLSliceSearch(records, []string{"store_id"}, "outcome", 0.05)
	if len(found) != 0 {
		t.Fatalf("65%% slice vs 65%% baseline should yield p ~ 1 and no confirmation, got %#v", found)
	}
}

func TestOutcomeLessonRatioBiasAndTargetField(t *testing.T) {
	f, err := Open(filepath.Join(t.TempDir(), "outcome-math.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	min := 0.0
	d, _, err := f.Define(DefineInput{
		Goal: "Forecast demand and quantity", CaseDefinition: "sku",
		Authorities: map[string][]string{"owner": {"decide", "act", "policy"}},
		People:      []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner"}}},
		AnswerFields: []model.AnswerField{
			{Name: "forecast", Type: "number", Required: true, Min: &min, Scoring: &model.ScoringConfig{Mode: "numeric", Metric: "smape"}},
			{Name: "quantity", Type: "number", Required: true, Min: &min},
			{Name: "category", Type: "enum", Required: true, Enum: []string{"shoes", "apparel"}},
		},
		AllowedActions: []string{"update_forecast"},
		Risk:           "low", SpendingLimit: 50, HMax: 0.2, ExpertTimeLimit: 20,
		Sources:          []map[string]any{{"name": "sku"}},
		Checks:           []map[string]any{{"name": "format"}, {"name": "allowed"}, {"name": "citations"}},
		RandomReviewRate: Float64Ptr(-1),
		Scoring:          &model.ScoringConfig{Mode: "numeric", Metric: "smape"},
		OfflineRules: []map[string]any{{
			"when": "default", "fields": map[string]any{"forecast": 100.0, "quantity": 50.0, "category": "shoes"},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Asymmetric forecasts: mean of per-row ratios is 40%, ratio-of-sums is ~14.3%.
	rows := []struct {
		id       string
		forecast float64
		actual   float64
	}{
		{"sku-a", 100, 110},
		{"sku-b", 100, 110},
		{"sku-c", 10, 20},
	}
	for _, row := range rows {
		pred := model.LivePrediction{
			ID: "prd-" + row.id, DomainID: d.ID, CaseID: "case-" + row.id,
			Predicted:   map[string]any{"forecast": row.forecast, "quantity": 50.0, "category": "shoes"},
			TargetField: "forecast", ConfigurationID: d.CurrentConfigurationID, CreatedAt: f.Clock.NowISO(),
		}
		if err := f.save("live_prediction", pred.ID, pred); err != nil {
			t.Fatal(err)
		}
		score := 0.5
		out := model.LiveOutcome{
			ID: "out-" + row.id, DomainID: d.ID, CaseID: pred.CaseID, PredictionID: pred.ID,
			TargetField: "forecast", Actual: row.actual, Score: &score, CreatedAt: f.Clock.NowISO(),
		}
		if err := f.save("live_outcome", out.ID, out); err != nil {
			t.Fatal(err)
		}
	}

	lesson, err := f.maybeCaptureOutcomeLesson(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if lesson.ID == "" {
		t.Fatal("expected a candidate outcome lesson")
	}
	adjs := learning.ParseNumericAdjustments(lesson.Effect, "")
	if len(adjs) == 0 {
		t.Fatalf("missing adjustments %#v", lesson.Effect)
	}
	if adjs[0].Field != "forecast" {
		t.Fatalf("adjustment must target forecast, got field=%q effect=%#v", adjs[0].Field, lesson.Effect)
	}
	if adjs[0].Percent == nil {
		t.Fatalf("missing percent %#v", adjs[0])
	}
	wantPct := ((110.0 + 110.0 + 20.0) - (100.0 + 100.0 + 10.0)) / (100.0 + 100.0 + 10.0) * 100
	if math.Abs(*adjs[0].Percent-wantPct) > 0.05 {
		t.Fatalf("ratio bias percent=%v want %v (mean of ratios would be 40)", *adjs[0].Percent, wantPct)
	}
	if d.CurrentConfigurationID != "" && lesson.ConfigurationID != d.CurrentConfigurationID {
		t.Fatalf("lesson configuration_id=%q want %q", lesson.ConfigurationID, d.CurrentConfigurationID)
	}

	got, _ := learning.ApplyNumericAdjustments(map[string]any{"forecast": 100.0, "quantity": 50.0, "category": "shoes"}, adjs)
	fields, _ := got.(map[string]any)
	if fields["quantity"] != 50.0 {
		t.Fatalf("quantity must stay unchanged, got %#v", got)
	}
	forecast, _ := learning.ParseScoreNumber(fields["forecast"])
	wantForecast := 100.0 * (1 + wantPct/100)
	if math.Abs(forecast-wantForecast) > 1e-6 {
		t.Fatalf("forecast=%v want %v", forecast, wantForecast)
	}
}
