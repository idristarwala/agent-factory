package engine

import (
	"math"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func TestLatestKnownValueReadsTheLastNumber(t *testing.T) {
	item := LabeledCase{ID: "a", Input: map[string]any{"sales": "96, 98, 100", "sku": "p-1"}, Expected: 104.0}
	got, ok := latestKnownValue(withEvidence(item), "answer")
	if !ok || got != 100 {
		t.Fatalf("latest %v %v", got, ok)
	}
	plain := LabeledCase{ID: "b", Input: map[string]any{"today": 42.0}, Expected: 43.0}
	if got, ok := latestKnownValue(plain, "answer"); !ok || got != 42 {
		t.Fatalf("today %v %v", got, ok)
	}
	missing := LabeledCase{ID: "c", Input: map[string]any{"sku": "p-2"}, Expected: 10.0}
	if _, ok := latestKnownValue(missing, "answer"); ok {
		t.Fatal("a case with no prior value should leave the baseline undefined")
	}
	failed := LabeledCase{ID: "d", Evidence: []InlineEvidence{{Name: "sales", Status: model.EvidenceFailed, Value: "1, 2, 3"}}, Expected: 4.0}
	if _, ok := latestKnownValue(failed, "answer"); ok {
		t.Fatal("failed evidence is not today's value")
	}
}

func TestSameAsTodayLeavesOutCasesWithNoPrior(t *testing.T) {
	d := model.Domain{AnswerFields: []model.AnswerField{{Name: "answer", Type: "number"}}}
	cases := []LabeledCase{
		{ID: "with", Input: map[string]any{"sales": "100, 100"}, Expected: 104.0},
		{ID: "without", Input: map[string]any{"sku": "x"}, Expected: 104.0},
	}
	score, compared := scoreSameAsToday(d, cases)
	if compared != 1 || score.Total != 1 {
		t.Fatalf("compared %d score %+v", compared, score)
	}
	want := 1 - 4.0/104.0
	if math.Abs(score.Rate()-want) > 1e-9 {
		t.Fatalf("baseline rate %v want %v", score.Rate(), want)
	}
}

func TestSkillOverBaseline(t *testing.T) {
	// Repeating 100 when the answer is 104 is about 96% close.
	base := 1 - 4.0/104.0
	if skill := skillOver(base, base); math.Abs(skill) > 1e-12 {
		t.Fatalf("repeating today has skill %v", skill)
	}
	if skill := skillOver(1, base); skill < 0.10 {
		t.Fatalf("a perfect design should beat the baseline, skill %v", skill)
	}
	if skill := skillOver(0.5, 1); skill >= 0 {
		t.Fatalf("a worse design got skill %v", skill)
	}
}
