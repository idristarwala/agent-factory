package learning_test

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/learning"
)

func TestDecisionChangedComparesWithAndWithoutLesson(t *testing.T) {
	wrong := []any{"incomplete", "incomplete", "incomplete", "incomplete", "incomplete"}
	sameWrong, err := learning.DecisionChanged(wrong, wrong, 5)
	if err != nil {
		t.Fatal(err)
	}
	if sameWrong {
		t.Fatal("a case that stays wrong in the same way must not count as a changed decision")
	}

	fixed := []any{"complete", "complete", "complete", "complete", "complete"}
	changed, err := learning.DecisionChanged(wrong, fixed, 5)
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Fatal("a different majority answer with the lesson must count as changed")
	}
	before, err := learning.MajorityAnswer(wrong, 5)
	if err != nil {
		t.Fatal(err)
	}
	after, err := learning.MajorityAnswer(fixed, 5)
	if err != nil {
		t.Fatal(err)
	}
	if got := learning.DecisionOutcome(before, after, "complete"); got != "improved" {
		t.Fatalf("outcome=%s", got)
	}
	if got := learning.DecisionOutcome(after, before, "complete"); got != "worsened" {
		t.Fatalf("outcome=%s", got)
	}
}
