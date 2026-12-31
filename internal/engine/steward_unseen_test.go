package engine

import (
	"fmt"
	"slices"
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

func TestMissingAnswersOnUnseenCasesAreNotATie(t *testing.T) {
	score := func(shown, unseen, errors int) practiceScore {
		return practiceScore{shown: model.SwarmScore{Correct: shown, Total: 20}, unseen: model.SwarmScore{Correct: unseen, Total: 10, Errors: errors}}
	}
	for _, failed := range []practiceScore{score(16, 0, 10), score(16, 7, 1), score(16, 8, 1)} {
		if failed.better(score(15, 8, 0)) {
			t.Fatalf("%+v won on the examples", failed.unseen)
		}
	}
	if !score(15, 8, 0).better(score(16, 0, 10)) {
		t.Fatal("a design that gave no answers could not be replaced")
	}
	if score(16, 7, 0).better(score(15, 7, 1)) {
		t.Fatal("an unknown answer counted as wrong")
	}
}

func TestAFewUnseenCasesDoNotDecideAlone(t *testing.T) {
	score := func(shown, unseen int) practiceScore {
		return practiceScore{shown: model.SwarmScore{Correct: shown, Total: 20}, unseen: model.SwarmScore{Correct: unseen, Total: 1}}
	}
	if score(12, 1).better(score(20, 0)) {
		t.Fatal("one unseen case outweighed all others")
	}
}

func TestACaseTheStewardWasShownStaysShown(t *testing.T) {
	item := func(n int, answer string) LabeledCase {
		return LabeledCase{ID: fmt.Sprint(n), Input: map[string]any{"n": n}, Expected: answer}
	}
	var small, rare, open []LabeledCase
	for i := range 11 {
		small = append(small, item(i, "yes"))
	}
	for i := range 15 {
		rare, open = append(rare, item(i, "yes")), append(open, item(i, "yes"))
	}
	rare[5].Expected, open[5].Expected = "no", "no"
	more := func(cases []LabeledCase, answer func(int) string) []LabeledCase {
		out := slices.Clone(cases)
		for i := range 30 {
			out = append(out, item(100+i, answer(i)))
		}
		return out
	}
	for name, test := range map[string]struct {
		before, after []LabeledCase
		hidden        []int
	}{
		"a small set grows":             {small, more(small, func(int) string { return "yes" }), []int{}},
		"a rare answer gets company":    {rare, more(rare, func(int) string { return "no" }), []int{2, 8, 11, 14}},
		"most answers become different": {open, more(open, func(i int) string { return fmt.Sprint(i) }), []int{2, 8, 11, 14}},
	} {
		hidden := hideCases(test.before, nil, 0)
		if !slices.Equal(hidden, test.hidden) {
			t.Fatalf("%s: hidden %v", name, hidden)
		}
		later := hideCases(test.after, hidden, len(test.before))
		if len(later) < len(hidden)+9 || !slices.Equal(later[:len(hidden)], hidden) || later[len(hidden)] < len(test.before) {
			t.Fatalf("%s: a case changed sides: %v then %v", name, hidden, later)
		}
	}
	// A twin of an unseen case would show the steward what was hidden.
	hidden := hideCases(rare, nil, 0)
	if later := hideCases(append(slices.Clone(rare), item(2, "yes")), hidden, len(rare)); !slices.Contains(later, len(rare)) {
		t.Fatalf("a twin of an unseen case was shown: %v", later)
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
	if got := hideCases(cases(11, same, own), nil, 0); len(got) != 0 {
		t.Fatalf("a small set lost examples: %v", got)
	}
	if got := hideCases(cases(30, same, own), nil, 0); len(got) != 10 {
		t.Fatalf("%d of 30 cases unseen", len(got))
	}
	rare := func(i int) string {
		if i == 5 {
			return "no"
		}
		return "yes"
	}
	if got := hideCases(cases(30, rare, own), nil, 0); slices.Contains(got, 5) || len(got) != 9 {
		t.Fatalf("the only example of an answer was hidden: %v", got)
	}
	if got := hideCases(cases(30, same, func(i int) int { return i / 2 }), nil, 0); len(got) != 0 {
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
