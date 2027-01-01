package engine

import (
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

// lockWatch is a clock that notes whether the rules were locked when it was read.
type lockWatch struct {
	clock.Clock
	f    *Factory
	open int
}

func (w *lockWatch) NowISO() string {
	if w.f != nil && w.f.ruleMu.TryLock() {
		w.f.ruleMu.Unlock()
		w.open++
	}
	return w.Clock.NowISO()
}

func lockedFactory(t *testing.T) (*Factory, model.Lesson) {
	t.Helper()
	f, err := Open(filepath.Join(t.TempDir(), "lock.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	person := model.Person{ID: "ana", Name: "Ana", Authorities: []string{"owner", "decide"}}
	if _, _, err := f.Define(DefineInput{
		DomainID: "orders", Goal: "label an order", CaseDefinition: "order", AllowedAnswers: []string{"a", "b"},
		People: []model.Person{person}, Authorities: map[string][]string{"owner": {"decide", "policy"}}, Skill: "x", SpendingLimit: 5, HMax: 0.2,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.CaptureLesson("orders", "always keep the promised date", "owner", "", map[string]any{}, model.LessonJudgment); err != nil {
		t.Fatal(err)
	}
	lesson, err := f.CaptureLesson("orders", "call the customer first", "owner", "", map[string]any{}, model.LessonJudgment)
	if err != nil {
		t.Fatal(err)
	}
	return f, lesson
}

// A pause between the save and the note about the conflict would be overwritten.
func TestAConflictIsNotedBeforeAnyoneElseChangesTheRule(t *testing.T) {
	f, lesson := lockedFactory(t)
	watch := &lockWatch{Clock: f.Clock, f: f}
	f.Clock = watch
	if _, err := f.ConfirmUnderstanding(lesson.ID, "ana", "never keep the promised date", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	if raw, _ := f.Store.Get("conflict", lesson.ID); raw == nil {
		t.Fatal("the two rules do not conflict, so this shows nothing")
	}
	if watch.open > 0 {
		t.Fatalf("the rules were open to changes %d times", watch.open)
	}
}

func TestEvidenceIsOnlyKeptForTheLessonThatWasAssessed(t *testing.T) {
	f, before := lockedFactory(t)
	before.Evidence = map[string]any{"verdict": "helps"}
	if _, err := f.ConfirmUnderstanding(before.ID, "ana", before.Statement, before.Scope); err != nil {
		t.Fatal(err)
	}
	if err := f.saveEvidence(before); err == nil {
		t.Fatal("evidence for the old state was kept")
	}
	now, err := f.getLesson(before.ID)
	if err != nil || now.State != model.LessonUnderstood || now.Evidence["verdict"] != nil {
		t.Fatalf("%+v %v", now, err)
	}
	now.Evidence = map[string]any{"verdict": "helps"}
	if err := f.saveEvidence(now); err != nil {
		t.Fatal(err)
	}
}
