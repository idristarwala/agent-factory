package engine_test

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/source"
)

type scriptedProvider struct {
	name     string
	answer   string
	readings []any
	calls    []providers.Request
}

func (s *scriptedProvider) Name() string { return s.name }

func (s *scriptedProvider) Complete(_ context.Context, req providers.Request) (providers.Response, error) {
	s.calls = append(s.calls, req)
	if req.Purpose == "interpret" {
		parsed := map[string]any{"readings": s.readings}
		return providers.Response{Text: fmt.Sprint(parsed), Parsed: parsed}, nil
	}
	parsed := map[string]any{
		"answer": s.answer, "reasons": []any{"scripted"}, "doubt": 0.1, "cited_evidence": []any{},
	}
	return providers.Response{Text: fmt.Sprint(parsed), Parsed: parsed}, nil
}

func TestLiveScopeAllDoesNotOverwriteAndAbstentionHolds(t *testing.T) {
	live := &scriptedProvider{name: "openai-compatible", answer: "cannot_answer"}
	f, err := engine.Open(filepath.Join(t.TempDir(), "live.db"), live, clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	d := define(t, f)
	src := source.NewMemory()
	src.FailNames["weight"] = true
	src.Put("parcel-1", source.Lookup{Name: "destination", Status: model.EvidenceAbsent, Sensitivity: model.SensitivityInternal})
	f.RegisterSource(d.ID, src)
	c, _ := f.Admit(d.ID, "parcel-1", nil, "")
	if _, err := f.Observe(c.ID, []string{"weight", "destination"}); err != nil {
		t.Fatal(err)
	}
	lesson, _ := f.CaptureLesson(d.ID, "Always mark complete", "owner", "", map[string]any{"kind": "all"}, "")
	lesson.Effect = map[string]any{"answer": "complete"}
	lesson.State = model.LessonActive
	lesson.Learned = true
	_ = f.Store.Put("lesson", lesson.ID, lesson)
	cfg, _ := f.Store.Get("configuration", d.CurrentConfigurationID)
	cfg["active_lesson_ids"] = []any{lesson.ID}
	_ = f.Store.Put("configuration", d.CurrentConfigurationID, cfg)

	prop, err := f.Propose(c.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(prop.Answer) != "cannot_answer" {
		t.Fatalf("scope-all lesson overwrote live abstention: %#v", prop)
	}
}

func TestLiveScopedLessonMayOverrideWhenEvidencePresent(t *testing.T) {
	live := &scriptedProvider{name: "openai-compatible", answer: "complete"}
	f, err := engine.Open(filepath.Join(t.TempDir(), "scoped.db"), live, clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	d := define(t, f)
	attach(f, d.ID)
	c, _ := f.Admit(d.ID, "parcel-1", nil, "")
	if _, err := f.Observe(c.ID, nil); err != nil {
		t.Fatal(err)
	}
	lesson, _ := f.CaptureLesson(d.ID, "This destination is incomplete", "owner", "", map[string]any{"kind": "field", "field": "destination", "equals": "north"}, "")
	lesson.Effect = map[string]any{"answer": "incomplete"}
	lesson.State = model.LessonActive
	_ = f.Store.Put("lesson", lesson.ID, lesson)
	cfg, _ := f.Store.Get("configuration", d.CurrentConfigurationID)
	cfg["active_lesson_ids"] = []any{lesson.ID}
	_ = f.Store.Put("configuration", d.CurrentConfigurationID, cfg)
	prop, err := f.Propose(c.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(prop.Answer) != "incomplete" {
		t.Fatalf("scoped lesson did not apply: %#v", prop)
	}
}

func TestStewardInterpretUsesModelAndAvoidsDefaultAll(t *testing.T) {
	steward := &scriptedProvider{name: "openai-compatible", readings: []any{
		map[string]any{
			"statement": "Messy SKUs with the same model should merge",
			"scope":     map[string]any{"kind": "all"},
			"effect":    map[string]any{"answer": "merge"},
		},
	}}
	f, err := engine.Open(filepath.Join(t.TempDir(), "steward.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	f.Roles.Steward = steward
	d := define(t, f)
	attach(f, d.ID)
	c, _ := f.Admit(d.ID, "parcel-1", nil, "")
	fb, err := f.RecordFeedback(owner().ID, "Messy SKUs with the same model should merge", map[string]any{}, c.ID, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if fb.Outcome == nil || *fb.Outcome != model.FeedbackHeld {
		t.Fatalf("feedback=%#v", fb)
	}
	if len(steward.calls) == 0 {
		t.Fatal("steward was not called")
	}
	rows, _ := f.Store.All("lesson")
	if len(rows) == 0 {
		t.Fatal("expected a captured lesson")
	}
	scope, _ := rows[0]["scope"].(map[string]any)
	if scope["kind"] == "all" {
		t.Fatalf("lesson defaulted to scope all: %#v", scope)
	}
}

func TestRoleProvidersAreDispatched(t *testing.T) {
	worker := &scriptedProvider{name: "worker-live", answer: "complete"}
	steward := &scriptedProvider{name: "steward-live", readings: []any{
		map[string]any{"statement": "Keep incomplete parcels incomplete", "scope": map[string]any{"kind": "field", "field": "weight"}, "effect": map[string]any{"answer": "incomplete"}},
	}}
	judge := &scriptedProvider{name: "judge-live", answer: "complete"}
	f, err := engine.Open(filepath.Join(t.TempDir(), "roles.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	f.Roles = providers.RoleSet{Default: f.Provider, Worker: worker, Steward: steward, Judge: judge}
	d := define(t, f)
	attach(f, d.ID)
	c, _ := f.Admit(d.ID, "parcel-1", nil, "")
	_, _ = f.Observe(c.ID, nil)
	if _, err := f.Propose(c.ID, ""); err != nil {
		t.Fatal(err)
	}
	if len(worker.calls) == 0 {
		t.Fatal("worker was not used for propose")
	}
	_, _ = f.RecordFeedback(owner().ID, "Keep incomplete parcels incomplete", map[string]any{}, c.ID, "", nil)
	if len(steward.calls) == 0 {
		t.Fatal("steward was not used for interpret")
	}
	lesson, _ := f.CaptureLesson(d.ID, "Keep incomplete parcels incomplete", "owner", "", map[string]any{"kind": "all"}, model.LessonJudgment)
	_, _ = f.PrepareActivation(lesson.ID, owner().ID, model.LessonJudgment)
	result, err := f.AssessLesson(lesson.ID, map[string][]float64{"other-1": {0, 0, 0, 0, 0}}, map[string][]float64{"other-1": {1, 1, 1, 1, 1}}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(judge.calls) == 0 {
		t.Fatal("judge was not used for assess")
	}
	if result["judge_provider"] != "judge-live" {
		t.Fatalf("assess=%#v", result)
	}
}
