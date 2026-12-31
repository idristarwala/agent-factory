package engine

import (
	"fmt"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func TestADesignThatRepeatsItsExamplesLoses(t *testing.T) {
	score := func(shown, unseen int) practiceScore {
		return practiceScore{shown: model.SwarmScore{Correct: shown, Total: 20}, unseen: model.SwarmScore{Correct: unseen, Total: 10}}
	}
	if score(20, 5).better(score(15, 8)) || !score(15, 8).better(score(20, 5)) {
		t.Fatal("the examples outweighed the unseen cases")
	}
	if !score(16, 8).better(score(15, 8)) || score(15, 8).better(score(15, 8)) {
		t.Fatal("the examples did not decide between equals")
	}
}

func TestUnseenCasesLeaveTheStewardEnoughToLearnFrom(t *testing.T) {
	cases := func(n int, answer func(int) string, input func(int) int) []LabeledCase {
		out := make([]LabeledCase, n)
		for i := range out {
			out[i] = LabeledCase{ID: fmt.Sprint(i), Input: map[string]any{"n": input(i)}, Expected: answer(i)}
		}
		return out
	}
	same, own := func(int) string { return "yes" }, func(i int) int { return i }
	if got := unseenCases(cases(11, same, own)); got != nil {
		t.Fatalf("a small set lost examples: %v", got)
	}
	if got := unseenCases(cases(30, same, own)); len(got) != 10 {
		t.Fatalf("%d of 30 cases unseen", len(got))
	}
	rare := func(i int) string {
		if i == 5 {
			return "no"
		}
		return "yes"
	}
	if got := unseenCases(cases(30, rare, own)); got[5] || len(got) != 9 {
		t.Fatalf("the only example of an answer was hidden: %v", got)
	}
	if got := unseenCases(cases(30, same, func(i int) int { return i / 2 })); len(got) != 0 {
		t.Fatalf("a case with a twin among the examples was hidden: %v", got)
	}
}

func TestABuildSaysWhenPracticeFlattersIt(t *testing.T) {
	score := func(right, total int) model.SwarmScore { return model.SwarmScore{Correct: right, Total: total} }
	if text := practiceGap(score(28, 30), score(9, 15)); !strings.Contains(text, "28 of 30") {
		t.Fatalf("no warning: %q", text)
	}
	if text := practiceGap(score(28, 30), score(13, 15)); text != "" {
		t.Fatalf("a small drop got a warning: %q", text)
	}
}
