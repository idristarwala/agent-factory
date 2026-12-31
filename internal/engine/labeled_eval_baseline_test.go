package engine

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func TestAddSameAsTodayScoresByCaseIndex(t *testing.T) {
	d := model.Domain{AnswerFields: []model.AnswerField{{Name: "answer", Type: "number"}}, Scoring: &model.ScoringConfig{Mode: "numeric", MinSkill: floatPtr(0.2)}}
	cases := []LabeledCase{
		{Input: map[string]any{"history": "100, 100"}, Expected: 104.0},
		{Input: map[string]any{"sku": "x"}, Expected: 104.0},
	}
	perCase := []map[string]any{
		{"id": "eval-1", "closeness": 1.0},
		{"id": "eval-2", "closeness": 0.0},
	}
	card := map[string]any{}
	addSameAsToday(card, d, cases, perCase)
	if card["baseline_cases"] != 1 {
		t.Fatalf("baseline cases %v", card["baseline_cases"])
	}
	if card["design_rate"] != 1.0 {
		t.Fatalf("design rate %v; the case with no prior value must stay out", card["design_rate"])
	}
	if _, ok := perCase[0]["same_as_today"]; !ok {
		t.Fatal("the compared case should record the same-as-today answer")
	}
	if _, ok := perCase[1]["same_as_today"]; ok {
		t.Fatal("a case with no prior value should not get a baseline answer")
	}
	if card["min_skill"] != 0.2 {
		t.Fatalf("min skill %v", card["min_skill"])
	}
}

func floatPtr(v float64) *float64 { return &v }
