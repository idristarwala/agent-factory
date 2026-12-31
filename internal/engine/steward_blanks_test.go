package engine

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func TestABlankAnswerMatchesAMissingOne(t *testing.T) {
	d := model.Domain{AnswerFields: []model.AnswerField{{Name: "code", Type: "string", Required: true}, {Name: "weight", Type: "number"}}}
	want := map[string]any{"code": "a", "weight": ""}
	for _, got := range []map[string]any{{"code": "a"}, {"code": "a", "weight": nil}} {
		near, exact := closeness(d, got, want)
		if !pastAnswerMatches(d, got, want) || matchingFields(got, want) != 2 || near != 1 || exact != 1 {
			t.Fatalf("%v: match %v, fields %d, near %v, exact %d", got, pastAnswerMatches(d, got, want), matchingFields(got, want), near, exact)
		}
	}
	invented := map[string]any{"code": "a", "weight": 3.0}
	if near, _ := closeness(d, invented, want); pastAnswerMatches(d, invented, want) || matchingFields(invented, want) != 1 || near != 0 {
		t.Fatal("an invented number counted as right")
	}
	if near, _ := closeness(d, nil, want); matchingFields(nil, want) != 0 || near != 0 {
		t.Fatal("no answer counted as a blank one")
	}
}

func TestABlankNumberStaysAnOptionalNumber(t *testing.T) {
	for name, blank := range map[string]any{"empty": "", "null": nil, "spaces": " "} {
		_, fields, err := answerShape([]LabeledCase{
			{Expected: map[string]any{"count": 1.0, "weight": 2.5}},
			{Expected: map[string]any{"count": 2.0, "weight": blank}},
		})
		if err != nil || len(fields) != 2 || fields[0].Type != "number" || !fields[0].Required || fields[1].Type != "number" || fields[1].Required {
			t.Fatalf("%s: %+v err %v", name, fields, err)
		}
	}
}

func TestAddingScoresKeepsEveryCount(t *testing.T) {
	// A mixed answer: every number is right and every name is wrong.
	half := model.SwarmScore{Total: 5, Fields: 10, FieldsCorrect: 5, Numbers: 5, NumbersExact: 5, Closeness: 5}
	both := addScores(half, half)
	if both.NumbersExact != 10 || both.Share() != 0.5 {
		t.Fatalf("share %v of %+v", both.Share(), both)
	}
}

func TestANumberWrittenAsTextIsNotCountedTwice(t *testing.T) {
	d := model.Domain{AnswerFields: []model.AnswerField{{Name: "code", Type: "string"}, {Name: "weight", Type: "number"}}}
	got, want := map[string]any{"code": "x", "weight": "100.0"}, map[string]any{"code": "a", "weight": 100.0}
	near, exact := closeness(d, got, want)
	score := model.SwarmScore{Total: 1, Fields: 2, FieldsCorrect: matchingFields(got, want), Numbers: 1, NumbersExact: exact, Closeness: near}
	if score.Share() != 0.5 {
		t.Fatalf("share %v of %+v", score.Share(), score)
	}
}
