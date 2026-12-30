package learning_test

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
)

func TestPlainLanguageConflictsWithoutFixedAnswers(t *testing.T) {
	always := model.Lesson{
		ID: "les-always", Statement: "Always split X", Scope: map[string]any{"kind": "all"},
		Effect: map[string]any{}, State: model.LessonActive,
	}
	never := model.Lesson{
		ID: "les-never", Statement: "Never split X", Scope: map[string]any{"kind": "all"},
		Effect: map[string]any{}, State: model.LessonUnderAssessment,
	}
	found := learning.FindConflicts(never, []model.Lesson{always})
	if len(found) != 1 || found[0].ID != always.ID {
		t.Fatalf("plain-language split conflict missed: %#v", found)
	}

	atMost := model.Lesson{
		ID: "les-max", Statement: "at most 6", Scope: map[string]any{"kind": "all"},
		Effect: map[string]any{},
	}
	atLeast := model.Lesson{
		ID: "les-min", Statement: "at least 8", Scope: map[string]any{"kind": "all"},
		Effect: map[string]any{},
	}
	found = learning.FindConflicts(atLeast, []model.Lesson{atMost})
	if len(found) != 1 || found[0].ID != atMost.ID {
		t.Fatalf("numeric bound conflict missed: %#v", found)
	}
}

func TestCompatiblePlainLanguageLessonsDoNotConflict(t *testing.T) {
	left := model.Lesson{
		ID: "les-a", Statement: "Different widths are different products", Scope: map[string]any{"kind": "all"},
		Effect: map[string]any{},
	}
	right := model.Lesson{
		ID: "les-b", Statement: "Missing width needs a person", Scope: map[string]any{"kind": "all"},
		Effect: map[string]any{},
	}
	if found := learning.FindConflicts(right, []model.Lesson{left}); len(found) != 0 {
		t.Fatalf("compatible lessons conflicted: %#v", found)
	}
}
