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
	observed := LabeledCase{ID: "e", Observations: []InlineEvidence{{Name: "history", Status: model.EvidencePresent, Value: "7, 8, 9"}}, Input: map[string]any{}, Expected: 10.0}
	if got, ok := latestKnownValue(observed, "answer"); !ok || got != 9 {
		t.Fatalf("present observations %v %v", got, ok)
	}
	failedObs := LabeledCase{ID: "f", Observations: []InlineEvidence{{Name: "sales", Status: model.EvidenceFailed, Value: "1, 2, 3"}}, Input: map[string]any{"sales": "1, 2, 3"}, Expected: 4.0}
	if _, ok := latestKnownValue(failedObs, "answer"); ok {
		t.Fatal("failed observations must not fall back to input")
	}
	unknownObs := LabeledCase{ID: "g", Observations: []InlineEvidence{{Name: "sales", Status: model.EvidenceUnknown}}, Input: map[string]any{"sales": "1, 2, 3"}, Expected: 4.0}
	if _, ok := latestKnownValue(unknownObs, "answer"); ok {
		t.Fatal("unknown observations must not fall back to input")
	}
	postal := LabeledCase{ID: "h", Input: map[string]any{"postal_code": "94107", "category": "a"}, Expected: 10.0}
	if _, ok := latestKnownValue(postal, "answer"); ok {
		t.Fatal("a postal code is not a prior series")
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

func TestStructuredForecastUsesItsOwnField(t *testing.T) {
	d := model.Domain{}
	cases := []LabeledCase{{ID: "a", Input: map[string]any{"history": "100, 100"}, Expected: map[string]any{"forecast": 104.0}}}
	score, compared := scoreSameAsToday(d, cases)
	if compared != 1 {
		t.Fatalf("compared %d", compared)
	}
	want := 1 - 4.0/104.0
	if math.Abs(score.Rate()-want) > 1e-9 {
		t.Fatalf("baseline rate %v want %v", score.Rate(), want)
	}
	scored := domainWithNumbers(d, cases)
	near, _ := closeness(scored, asNumberAnswer(scored, map[string]any{"forecast": 999999.0}), asNumberAnswer(scored, cases[0].Expected))
	if near != 0 {
		t.Fatalf("a wild forecast scored %v", near)
	}
}

func TestBaselineUsesTheAnswerInUse(t *testing.T) {
	d := model.Domain{AnswerFields: []model.AnswerField{{Name: "answer", Type: "number"}}}
	cases := []LabeledCase{
		{ID: "kept", Input: map[string]any{"history": "100, 100"}, Expected: 100.0},
		{ID: "waiting", Input: map[string]any{"history": "100, 100"}, Expected: 104.0},
	}
	checks := []model.AnswerCheck{{CaseID: "waiting", Status: model.AnswerWaiting, Recorded: 104.0}}
	heldOut := usable(cases, checks)
	if len(heldOut) != 1 || heldOut[0].ID != "kept" {
		t.Fatalf("usable cases %+v", heldOut)
	}
	score, compared := scoreSameAsToday(d, heldOut)
	if compared != 1 || score.Rate() != 1 {
		t.Fatalf("baseline should use the answer in use, compared %d rate %v", compared, score.Rate())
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
