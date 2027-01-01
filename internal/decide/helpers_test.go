package decide

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func TestDecisionVerdictAndFieldMatch(t *testing.T) {
	if !validDecisionVerdict("accept") || validDecisionVerdict("maybe") {
		t.Fatal("verdict check changed")
	}
	d := model.Domain{AnswerFields: []model.AnswerField{{Name: "status", Required: true}}}
	if !domainHasFields(d) {
		t.Fatal("structured domain should report fields")
	}
}
