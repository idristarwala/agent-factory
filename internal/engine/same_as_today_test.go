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
	omitted := LabeledCase{ID: "i", Observations: []InlineEvidence{{Name: "history", Value: "100, 100"}}, Input: map[string]any{"history": "100, 100"}, Expected: 104.0}
	if _, ok := latestKnownValue(omitted, "answer"); ok {
		t.Fatal("an omitted evidence status is unknown, not today's value")
	}
	facts := caseFacts(omitted)
	state, _ := facts["history"].(map[string]any)
	if state["evidence_status"] != model.EvidenceUnknown {
		t.Fatalf("omitted status %v", facts["history"])
	}
	if _, kept := state["value"]; kept {
		t.Fatal("unknown evidence must not keep its value")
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

func TestNearKeysStayWithTheScoredCase(t *testing.T) {
	d := model.Domain{AnswerFields: []model.AnswerField{{Name: "answer", Type: "number"}}}
	scored := []LabeledCase{
		{ID: "c1", Input: map[string]any{"history": "100, 100"}, Expected: 104.0},
		{ID: "", Input: map[string]any{"history": "100, 100"}, Expected: 104.0},
		{ID: "", Input: map[string]any{"history": "100, 100"}, Expected: 104.0},
		{ID: "dup", Input: map[string]any{"history": "100, 100"}, Expected: 104.0},
		{ID: "dup", Input: map[string]any{"history": "110, 110"}, Expected: 114.0},
	}
	score := model.SwarmScore{Total: 5, Numbers: 5, Near: map[string]float64{}}
	for i := range scored {
		score.Near[caseNearKey(scored[i], i)] = float64(i) / 10
	}
	if score.Near["#3"] == score.Near["#4"] {
		t.Fatal("duplicate ids must keep separate closeness")
	}
	checks := []model.AnswerCheck{{CaseID: "c1", Status: model.AnswerWaiting, Recorded: 104.0}}
	indexes := comparedScored(d, scored, checks)
	if len(indexes) != 4 || indexes[0] != 1 || indexes[3] != 4 {
		t.Fatalf("left-out case shifted indexes: %v", indexes)
	}
	rate := closenessOn(score, scored, indexes)
	want := (0.1 + 0.2 + 0.3 + 0.4) / 4
	if math.Abs(rate-want) > 1e-12 {
		t.Fatalf("design rate %v want %v", rate, want)
	}
}

func TestDigitPrefixedTextIsNotANumber(t *testing.T) {
	for _, text := range []string{"1-day", "12-pack", "1-high", "2026-12-31", "123-456"} {
		if _, ok := plainNumber(text); ok {
			t.Fatalf("%q should not be a number", text)
		}
	}
	if n, ok := plainNumber("104.5"); !ok || n != 104.5 {
		t.Fatalf("numeric text %v %v", n, ok)
	}
	dated := []LabeledCase{{
		ID: "a", Input: map[string]any{"today": 100.0, "history": "1, 2"},
		Expected: map[string]any{"due": "2026-12-31", "action": "hold"},
	}}
	if names := numericFieldNames(dated); len(names) != 0 {
		t.Fatalf("a date field made the domain numeric: %v", names)
	}
	scalar := []LabeledCase{{ID: "b", Input: map[string]any{"today": 100.0}, Expected: "1-day"}}
	if names := numericFieldNames(scalar); len(names) != 0 {
		t.Fatalf("digit-prefixed text made the domain numeric: %v", names)
	}
	item := LabeledCase{ID: "c", Input: map[string]any{"today": "2026-12-31", "last": "123-456"}, Expected: 10.0}
	if _, ok := latestKnownValue(item, "answer"); ok {
		t.Fatal("a date or dashed code is not today's value")
	}
}

func TestBuildDefaultsMinSkill(t *testing.T) {
	in, err := buildDefaults(BuildSwarmInput{Goal: "Forecast demand"})
	if err != nil {
		t.Fatal(err)
	}
	if in.MinSkill != defaultMinSkill {
		t.Fatalf("min skill %v", in.MinSkill)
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
