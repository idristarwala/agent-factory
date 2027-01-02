package steward

import (
	"fmt"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func numberCases(from int, input func(i int) map[string]any, answers ...float64) []Case {
	var out []Case
	for i, answer := range answers {
		out = append(out, Case{ID: fmt.Sprintf("c%d", from+i), Input: input(i), Expected: answer})
	}
	return out
}

func judgeNumbers(practice, heldOut []Case, answer func(Case) float64) (*run, string) {
	d := model.Domain{AnswerFields: []model.AnswerField{{Name: "answer", Type: "number"}}}
	score, _ := scoreGuess(d, heldOut, func(_ model.Domain, item Case, _ []string) (any, bool) { return answer(item), true })
	r := &run{build: model.SwarmBuild{Single: &score}, fields: d.AnswerFields, practice: practice, heldOut: heldOut}
	return r, r.judge()
}

func noHistory(i int) map[string]any { return map[string]any{"sku": fmt.Sprintf("p-%d", i)} }

// No case knows an earlier value. An answer that is close only because all
// answers are alike must not count as a goal that was met.
func TestANumericGoalWithoutEarlierValuesNeedsSkill(t *testing.T) {
	practice := numberCases(0, noHistory, 100, 102, 98, 101, 99)
	heldOut := numberCases(10, noHistory, 97, 103, 101, 99)
	r, why := judgeNumbers(practice, heldOut, func(Case) float64 { return 100 })
	if r.build.GoalMet == nil || *r.build.GoalMet || !strings.Contains(why, "always giving the usual past value is") {
		t.Fatalf("met %v: %s", r.build.GoalMet, why)
	}
	if r.build.BaselineToday == nil || *r.build.BaselineToday != 0 || r.build.Baseline.Total != 4 {
		t.Fatalf("today %v baseline %+v", r.build.BaselineToday, r.build.Baseline)
	}
	// A number that the evidence really gives is a goal that was met.
	if r, why = judgeNumbers(practice, heldOut, func(item Case) float64 { return item.Expected.(float64) }); !*r.build.GoalMet || why != "" {
		t.Fatalf("exact answers did not meet the goal: %s", why)
	}
}

// One case has a value for today. The verdict rests on all of them, and the
// reason says how many had one.
func TestCasesWithoutAValueForTodayStillCount(t *testing.T) {
	practice := numberCases(0, noHistory, 100, 102, 98)
	heldOut := numberCases(10, func(i int) map[string]any {
		if i == 0 {
			return map[string]any{"today": 50.0}
		}
		return noHistory(i)
	}, 97, 103, 101, 99)
	r, why := judgeNumbers(practice, heldOut, func(item Case) float64 {
		if item.ID == "c10" {
			return 97
		}
		return 110
	})
	if r.build.Baseline.Total != 4 || *r.build.BaselineToday != 1 {
		t.Fatalf("today %v baseline %+v", *r.build.BaselineToday, r.build.Baseline)
	}
	if name := BaselineName(r.build); !strings.Contains(name, "known for 1 of 4 cases") {
		t.Fatalf("%s (%s)", name, why)
	}
}

func TestANumericGoalWithNothingToCompareIsNotMet(t *testing.T) {
	r, why := judgeNumbers(nil, numberCases(10, noHistory, 97, 103), func(item Case) float64 { return item.Expected.(float64) })
	if *r.build.GoalMet || !strings.Contains(why, "no earlier value and no past answer") || r.build.Baseline != nil {
		t.Fatalf("met %v: %s", *r.build.GoalMet, why)
	}
}

func TestUsualAnswerIsTheMedianOfEachNumber(t *testing.T) {
	d := model.Domain{AnswerFields: []model.AnswerField{{Name: "units", Type: "number"}, {Name: "price", Type: "number"}}}
	past := []Case{
		{Expected: map[string]any{"units": 1.0, "price": 10.0}}, {Expected: map[string]any{"units": 3.0, "price": 30.0}},
		{Expected: map[string]any{"units": 500.0, "price": 20.0}}, {Expected: map[string]any{"units": 5.0, "price": 20.0}},
	}
	got, ok := usualAnswer(d, past, []string{"units", "price"})
	if answer, _ := got.(map[string]any); !ok || answer["units"] != 4.0 || answer["price"] != 20.0 {
		t.Fatalf("%v %v", got, ok)
	}
}
