package lessons_test

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

func TestTenantLessonUsesTheCallingFactoryStore(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	if _, err := f.CaptureLesson(d.ID, "Original tenant lesson", "owner-1", "", map[string]any{"kind": "all"}, model.LessonJudgment); err != nil {
		t.Fatal(err)
	}

	tenant := f.WithTenant(store.WithTenant(nil, "tenant-a"))
	td := define(t, tenant)
	lesson, err := tenant.CaptureLesson(td.ID, "Tenant lesson stays on this tenant", "owner-1", "", map[string]any{"kind": "all"}, model.LessonJudgment)
	if err != nil {
		t.Fatal(err)
	}
	confirmed, err := tenant.ConfirmUnderstanding(lesson.ID, "owner-1", lesson.Statement, lesson.Scope)
	if err != nil {
		t.Fatalf("tenant copy should find its own lesson: %v", err)
	}
	if confirmed.State != model.LessonUnderstood {
		t.Fatalf("state %s", confirmed.State)
	}

	other := f.WithTenant(store.WithTenant(nil, "tenant-b"))
	if _, err := other.ConfirmUnderstanding(lesson.ID, "owner-1", lesson.Statement, lesson.Scope); err == nil {
		t.Fatal("another tenant must not see this lesson")
	}
}
