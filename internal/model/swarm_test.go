package model

import (
	"strings"
	"testing"
)

func TestAnOutageNeverDecidesAComparison(t *testing.T) {
	broken := SwarmScore{Total: 24, Correct: 2, Fields: 48, FieldsCorrect: 5, Errors: 21}
	partial := SwarmScore{Total: 24, Correct: 6, Fields: 48, FieldsCorrect: 16, Errors: 13}
	whole := SwarmScore{Total: 24, Correct: 24, Fields: 48, FieldsCorrect: 48}
	if partial.Better(broken) {
		t.Fatal("a team won because one agent got no answers")
	}
	if !whole.Better(broken) {
		t.Fatal("a perfect score must win even if every missing answer had been right")
	}
	if broken.Better(whole) || !whole.Better(partial) {
		t.Fatal("missing answers helped the side that missed them")
	}
	if !strings.Contains(broken.Tally(), "21 without an answer") {
		t.Fatalf("the tally hides missing answers: %s", broken.Tally())
	}
}
