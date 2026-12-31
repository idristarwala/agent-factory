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
