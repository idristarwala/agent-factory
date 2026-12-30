package learning_test

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
)

func TestIssue642ConflictPairs(t *testing.T) {
	cases := []struct {
		left, right string
		want        bool
	}{
		{"at most 6", "at least 8", true},
		{"The code must be 14 digits", "The code must be 12 digits", true},
		{"always keep the promised date", "never keep the promised date", true},
		{"Always split X", "Never split X", true},
		{"Use title case for the color group name", "Do not merge flavor and scent", false},
		{"Different widths are different products", "Missing width needs a person", false},
	}
	for _, tc := range cases {
		got := learning.StatementsConflict(tc.left, tc.right)
		if got != tc.want {
			t.Fatalf("StatementsConflict(%q, %q)=%v want %v", tc.left, tc.right, got, tc.want)
		}
		found := learning.FindConflicts(
			model.Lesson{ID: "a", Statement: tc.left, Scope: map[string]any{"kind": "all"}},
			[]model.Lesson{{ID: "b", Statement: tc.right, Scope: map[string]any{"kind": "all"}}},
		)
		if tc.want && len(found) != 1 {
			t.Fatalf("FindConflicts missed %q vs %q: %#v", tc.left, tc.right, found)
		}
		if !tc.want && len(found) != 0 {
			t.Fatalf("FindConflicts false positive %q vs %q: %#v", tc.left, tc.right, found)
		}
	}
}
