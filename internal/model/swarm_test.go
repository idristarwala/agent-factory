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

// The missing answers count in whatever the comparison measures, not only in
// exact matches, which a forecast almost never has.
func TestMissingAnswersCountInWhatIsCompared(t *testing.T) {
	near := SwarmScore{Total: 24, Fields: 24, Numbers: 24, Closeness: 23.9}
	for _, tt := range []struct {
		name        string
		score, over SwarmScore
		want        bool
	}{
		{"numbers win despite an outage", near, SwarmScore{Total: 24, Fields: 24, Numbers: 24, Closeness: 15, Errors: 1}, true},
		{"numbers an outage could explain", near, SwarmScore{Total: 24, Fields: 24, Numbers: 24, Closeness: 23, Errors: 1}, false},
		{"two numbers a case", SwarmScore{Total: 10, Numbers: 20, Closeness: 18}, SwarmScore{Total: 10, Numbers: 20, Closeness: 16.5, Errors: 1}, false},
		{"fields win despite an outage", SwarmScore{Total: 8, Correct: 3, Fields: 16, FieldsCorrect: 13}, SwarmScore{Total: 8, Correct: 2, Fields: 16, FieldsCorrect: 6, Errors: 1}, true},
		{"fields an outage could explain", SwarmScore{Total: 8, Correct: 5, Fields: 16, FieldsCorrect: 12}, SwarmScore{Total: 8, Correct: 2, Fields: 16, FieldsCorrect: 11, Errors: 1}, false},
		{"cases an outage could explain", SwarmScore{Total: 8, Correct: 5}, SwarmScore{Total: 8, Correct: 4, Errors: 1}, false},
		{"cases win despite an outage", SwarmScore{Total: 8, Correct: 6}, SwarmScore{Total: 8, Correct: 4, Errors: 1}, true},
	} {
		if got := tt.score.Better(tt.over); got != tt.want {
			t.Errorf("%s: got %v", tt.name, got)
		}
	}
}
