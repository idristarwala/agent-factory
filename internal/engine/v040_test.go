package engine_test

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/source"
)

func TestNestedJSONLessonIsInjectedAndRecorded(t *testing.T) {
	live := &scriptedProvider{name: "openai-compatible", answer: "complete"}
	f, err := engine.Open(filepath.Join(t.TempDir(), "nested.db"), live, clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	d := define(t, f)
	c, err := f.AdmitCase(engine.AdmitOptions{
		DomainID: d.ID, ItemID: "sku-1", AutoAdvance: boolPtr(false),
		Evidence: []engine.InlineEvidence{{
			Name: "product_record", Status: model.EvidencePresent, Sensitivity: model.SensitivityInternal,
			Value: map[string]any{"brands": "", "quantity": "12 oz"},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	matched, _ := f.CaptureLesson(d.ID, "Empty brands are incomplete", "owner", "", map[string]any{"kind": "condition", "field": "brands", "when": "empty"}, "")
	matched.Effect = map[string]any{"answer": "incomplete"}
	matched.State = model.LessonActive
	_ = f.Store.Put("lesson", matched.ID, matched)
	skipped, _ := f.CaptureLesson(d.ID, "South destination is incomplete", "owner", "", map[string]any{"kind": "field", "field": "destination", "equals": "south"}, "")
	skipped.Effect = map[string]any{"answer": "incomplete"}
	skipped.State = model.LessonActive
	_ = f.Store.Put("lesson", skipped.ID, skipped)
	cfg, _ := f.Store.Get("configuration", d.CurrentConfigurationID)
	cfg["active_lesson_ids"] = []any{matched.ID, skipped.ID}
	_ = f.Store.Put("configuration", d.CurrentConfigurationID, cfg)

	prop, err := f.Propose(c.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(prop.Answer) != "complete" {
		t.Fatalf("live worker answer overwritten: %#v", prop)
	}
	if len(prop.LessonIDs) != 1 || prop.LessonIDs[0] != matched.ID {
		t.Fatalf("lesson_ids=%v want only %s", prop.LessonIDs, matched.ID)
	}
	if len(live.calls) == 0 {
		t.Fatal("worker was not called")
	}
	foundMatched, foundSkipped := false, false
	for _, item := range live.calls[0].LessonGuidance {
		switch fmt.Sprint(item["id"]) {
		case matched.ID:
			foundMatched = true
		case skipped.ID:
			foundSkipped = true
		}
	}
	if !foundMatched {
		t.Fatalf("nested lesson missing from prompt: %#v", live.calls[0].LessonGuidance)
	}
	if foundSkipped {
		t.Fatalf("non-matching lesson entered prompt: %#v", live.calls[0].LessonGuidance)
	}
}

func TestZeroMatchingLessonsRecordsEmptyLessonIDs(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	attach(f, d.ID)
	c, _ := f.Admit(d.ID, "parcel-1", nil, "")
	_, _ = f.Observe(c.ID, nil)
	lesson, _ := f.CaptureLesson(d.ID, "South only", "owner", "", map[string]any{"kind": "field", "field": "destination", "equals": "south"}, "")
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
	if prop.LessonIDs == nil || len(prop.LessonIDs) != 0 {
		t.Fatalf("expected empty lesson_ids, got %#v", prop.LessonIDs)
	}
}

func TestCaseScopedLessonIDsStayOnOrigin(t *testing.T) {
	live := &scriptedProvider{name: "openai-compatible", answer: "complete"}
	f, err := engine.Open(filepath.Join(t.TempDir(), "case-ids.db"), live, clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	d := define(t, f)
	attach(f, d.ID)
	origin, _ := f.Admit(d.ID, "parcel-1", nil, "")
	_, _ = f.Observe(origin.ID, nil)
	lesson, _ := f.CaptureLesson(d.ID, "Origin only", "owner", "", map[string]any{"kind": "case", "case_id": origin.ID}, "")
	lesson.Effect = map[string]any{"answer": "incomplete"}
	lesson.State = model.LessonActive
	_ = f.Store.Put("lesson", lesson.ID, lesson)
	cfg, _ := f.Store.Get("configuration", d.CurrentConfigurationID)
	cfg["active_lesson_ids"] = []any{lesson.ID}
	_ = f.Store.Put("configuration", d.CurrentConfigurationID, cfg)
	originProp, err := f.Propose(origin.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(originProp.LessonIDs) != 1 || originProp.LessonIDs[0] != lesson.ID {
		t.Fatalf("origin lesson_ids=%v", originProp.LessonIDs)
	}
}

func TestNonRegressionAssessmentActivatesWithoutForce(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	attach(f, d.ID)
	origin := settleParcel(t, f, d.ID, "parcel-1")
	held := settleMany(t, f, d, 3)
	lesson, _ := f.CaptureLesson(d.ID, "Keep complete parcels complete", "owner", "", map[string]any{"kind": "all"}, "")
	lesson.Effect = map[string]any{"answer": "complete"}
	lesson.OriginCaseID = origin
	_ = f.Store.Put("lesson", lesson.ID, lesson)
	_, _ = f.PrepareActivation(lesson.ID, owner().ID, model.LessonJudgment)
	result, err := f.AssessLessonHeldOut(lesson.ID, nil, nil, nil, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if result["verdict"] != "passed_no_regressions" || result["non_regression"] != true {
		t.Fatalf("assess=%#v held=%v", result, held)
	}
	_, _ = f.PreviewActivation(lesson.ID, map[string]any{}, map[string][]any{}, map[string][]float64{held[0]: {1, 1, 1, 1, 1}}, map[string][]float64{held[0]: {1, 1, 1, 1, 1}}, map[string][]float64{held[0]: {1, 1, 1, 1, 1}}, map[string][]float64{held[0]: {1, 1, 1, 1, 1}})
	if _, err := f.ActivateLesson(lesson.ID, owner().ID, nil); err != nil {
		t.Fatal(err)
	}
}

func TestRegressionAndColdStartStillBlockActivation(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	attach(f, d.ID)
	origin := settleParcel(t, f, d.ID, "parcel-1")
	_ = settleMany(t, f, d, 3)
	lesson, _ := f.CaptureLesson(d.ID, "Flip complete parcels", "owner", "", map[string]any{"kind": "all"}, "")
	lesson.Effect = map[string]any{"answer": "incomplete"}
	lesson.OriginCaseID = origin
	_ = f.Store.Put("lesson", lesson.ID, lesson)
	_, _ = f.PrepareActivation(lesson.ID, owner().ID, model.LessonJudgment)
	result, err := f.AssessLessonHeldOut(lesson.ID, nil, nil, nil, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if result["verdict"] != "failed" {
		t.Fatalf("expected failed regression, got %#v", result)
	}
	_, _ = f.PreviewActivation(lesson.ID, map[string]any{}, map[string][]any{}, map[string][]float64{"z": {1, 1, 1, 1, 1}}, map[string][]float64{"z": {1, 1, 1, 1, 1}}, map[string][]float64{"z": {1, 1, 1, 1, 1}}, map[string][]float64{"z": {1, 1, 1, 1, 1}})
	if _, err := f.ActivateLesson(lesson.ID, owner().ID, nil); err == nil || !errs.IsConflict(err) {
		t.Fatalf("regression should conflict, got %v", err)
	}

	cold, _ := f.CaptureLesson(d.ID, "Cold start guardrail", "owner", "", map[string]any{"kind": "all"}, "")
	cold.OriginCaseID = origin
	_ = f.Store.Put("lesson", cold.ID, cold)
	_, _ = f.PrepareActivation(cold.ID, owner().ID, model.LessonJudgment)
	empty, err := f.AssessLessonWithOptions(cold.ID, nil, nil, nil, nil, engine.AssessOptions{HeldOut: true, HeldOutCaseIDs: []string{"missing-case"}})
	if err != nil {
		t.Fatal(err)
	}
	if empty["verdict"] != "inconclusive" {
		t.Fatalf("cold start=%#v", empty)
	}
	_, _ = f.PreviewActivation(cold.ID, map[string]any{}, map[string][]any{}, map[string][]float64{"z": {1}}, map[string][]float64{"z": {1}}, map[string][]float64{"z": {1}}, map[string][]float64{"z": {1}})
	if _, err := f.ActivateLesson(cold.ID, owner().ID, nil); err == nil || !errs.IsConflict(err) {
		t.Fatalf("cold start should conflict, got %v", err)
	}
}

func TestHeldOutCaseIDsAndIncludeProposed(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	attach(f, d.ID)
	origin := settleParcel(t, f, d.ID, "parcel-1")
	proposed := admitProposed(t, f, d, "parcel-p")
	lesson, _ := f.CaptureLesson(d.ID, "Keep complete parcels complete", "owner", "", map[string]any{"kind": "all"}, "")
	lesson.Effect = map[string]any{"answer": "complete"}
	lesson.OriginCaseID = origin
	_ = f.Store.Put("lesson", lesson.ID, lesson)
	_, _ = f.PrepareActivation(lesson.ID, owner().ID, model.LessonJudgment)

	without, err := f.AssessLessonHeldOut(lesson.ID, nil, nil, nil, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if without["verdict"] != "inconclusive" {
		t.Fatalf("proposed case leaked into default held-out: %#v", without)
	}

	withProposed, err := f.AssessLessonWithOptions(lesson.ID, nil, nil, nil, nil, engine.AssessOptions{HeldOut: true, IncludeProposed: true})
	if err != nil {
		t.Fatal(err)
	}
	if withProposed["held_out_cases"] != 1 && fmt.Sprint(withProposed["evaluated"]) != "1" {
		t.Fatalf("include_proposed=%#v", withProposed)
	}

	explicit, err := f.AssessLessonWithOptions(lesson.ID, nil, nil, nil, nil, engine.AssessOptions{HeldOutCaseIDs: []string{proposed}})
	if err != nil {
		t.Fatal(err)
	}
	if explicit["verdict"] != "passed_no_regressions" {
		t.Fatalf("explicit held-out=%#v", explicit)
	}
}

func settleParcel(t *testing.T, f *engine.Factory, domainID, itemID string) string {
	t.Helper()
	c, err := f.AdmitCase(engine.AdmitOptions{DomainID: domainID, ItemID: itemID, AutoAdvance: boolPtr(false)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Observe(c.ID, nil); err != nil {
		t.Fatal(err)
	}
	prop, err := f.Propose(c.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Check(prop.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Decide(prop.ID, owner().ID, "accept", "ok", ""); err != nil {
		t.Fatal(err)
	}
	return c.ID
}

func settleMany(t *testing.T, f *engine.Factory, d model.Domain, n int) []string {
	t.Helper()
	ids := make([]string, 0, n)
	for i := 0; i < n; i++ {
		item := fmt.Sprintf("held-%d", i)
		attachItem(f, d.ID, item)
		ids = append(ids, settleParcel(t, f, d.ID, item))
	}
	return ids
}

func admitProposed(t *testing.T, f *engine.Factory, d model.Domain, itemID string) string {
	t.Helper()
	attachItem(f, d.ID, itemID)
	c, err := f.AdmitCase(engine.AdmitOptions{DomainID: d.ID, ItemID: itemID, AutoAdvance: boolPtr(false)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Observe(c.ID, nil); err != nil {
		t.Fatal(err)
	}
	prop, err := f.Propose(c.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Check(prop.ID, nil); err != nil {
		t.Fatal(err)
	}
	return c.ID
}

func attachItem(f *engine.Factory, domainID, itemID string) {
	mem, _ := f.Sources[domainID].(*source.Memory)
	if mem == nil {
		mem = source.NewMemory()
		f.RegisterSource(domainID, mem)
	}
	mem.Put(itemID, source.Lookup{Name: "weight", Status: model.EvidencePresent, Value: 2, Sensitivity: model.SensitivityInternal})
	mem.Put(itemID, source.Lookup{Name: "destination", Status: model.EvidencePresent, Value: "north", Sensitivity: model.SensitivityInternal})
}

func boolPtr(v bool) *bool { return &v }
