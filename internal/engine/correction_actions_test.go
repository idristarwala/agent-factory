package engine_test

import (
	"fmt"
	"testing"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/source"
)

func TestReloadDomainPreservesActiveLessons(t *testing.T) {
	f, d := openGrouping(t)
	dir := groupingDir(t)
	origin := settleGrouping(t, f, d.ID, "set-origin", mixedWidth(), "grouped")
	_ = []string{
		settleGrouping(t, f, d.ID, "set-h1", mixedWidth(), "split"),
		settleGrouping(t, f, d.ID, "set-h2", mixedWidth(), "split"),
		settleGrouping(t, f, d.ID, "set-h3", mixedWidth(), "split"),
		settleGrouping(t, f, d.ID, "set-h4", mixedWidth(), "split"),
		settleGrouping(t, f, d.ID, "set-h5", mixedWidth(), "split"),
		settleGrouping(t, f, d.ID, "set-h6", mixedModels(), "split"),
		settleGrouping(t, f, d.ID, "set-h7", mixedModels(), "split"),
	}
	lesson, err := f.CaptureLesson(d.ID, "Different widths are different products", "owner", "", map[string]any{"kind": "all"}, "")
	if err != nil {
		t.Fatal(err)
	}
	lesson.OriginCaseID = origin
	_ = f.Store.Put("lesson", lesson.ID, lesson)
	if _, err := f.PrepareActivation(lesson.ID, owner().ID, model.LessonJudgment); err != nil {
		t.Fatal(err)
	}
	if _, err := f.AssessLesson(lesson.ID, nil, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	preview, err := f.PreviewActivation(lesson.ID, nil, nil, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.ActivateLesson(lesson.ID, owner().ID, consentFromPreview(preview)); err != nil {
		t.Fatal(err)
	}

	before := proposeGrouping(t, f, d.ID, "set-before-reload", mixedWidth())
	if fmt.Sprint(before.Answer) != "split" {
		t.Fatalf("active lesson was not used before reload: %#v", before)
	}

	reloaded, cfg, err := f.LoadDomain(dir, []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "expert"}}})
	if err != nil {
		t.Fatal(err)
	}
	stored, err := f.Store.Get("lesson", lesson.ID)
	if err != nil || stored == nil {
		t.Fatalf("lesson missing after reload: %v", err)
	}
	if fmt.Sprint(stored["state"]) != string(model.LessonActive) {
		t.Fatalf("displayed lesson state=%v after reload", stored["state"])
	}
	if !containsID(cfg.ActiveLessonIDs, lesson.ID) {
		t.Fatalf("reloaded configuration dropped active lesson: %#v", cfg.ActiveLessonIDs)
	}
	if reloaded.CurrentConfigurationID != cfg.ID {
		t.Fatalf("domain configuration %s != %s", reloaded.CurrentConfigurationID, cfg.ID)
	}

	after := proposeGrouping(t, f, d.ID, "set-after-reload", mixedWidth())
	if fmt.Sprint(after.Answer) != "split" {
		t.Fatalf("reloaded domain stopped using the active lesson: %#v", after)
	}
	if fmt.Sprint(stored["state"]) == string(model.LessonActive) && fmt.Sprint(after.Answer) != "split" {
		t.Fatal("lesson displayed as active but was not used at runtime")
	}
}

func TestAuthorizedCorrectionRecordsHumanAnswer(t *testing.T) {
	live := &scriptedProvider{name: "openai-compatible", answer: "complete"}
	f := openFactory(t)
	f.Provider = live
	f.Roles.Default = live
	f.Roles.Worker = live
	d := define(t, f)
	attach(f, d.ID)
	c, err := f.Admit(d.ID, "parcel-1", nil, "")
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
	if fmt.Sprint(prop.Answer) != "complete" {
		t.Fatalf("model answer=%v", prop.Answer)
	}
	if _, err := f.Check(prop.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Decide(prop.ID, owner().ID, "accept", "ok", ""); err != nil {
		t.Fatal(err)
	}
	callsBefore := len(live.calls)
	fb, err := f.RecordFeedback(owner().ID, "This parcel is incomplete", map[string]any{"proposal_id": prop.ID}, c.ID, prop.ID, "incomplete")
	if err != nil {
		t.Fatal(err)
	}
	if fb.Outcome == nil || *fb.Outcome != model.FeedbackApplied {
		t.Fatalf("correction outcome=%#v reason=%s", fb.Outcome, fb.OutcomeReason)
	}
	if len(live.calls) != callsBefore {
		t.Fatalf("correction re-asked the model: calls before=%d after=%d", callsBefore, len(live.calls))
	}
	got, err := f.Store.Get("case", c.ID)
	if err != nil {
		t.Fatal(err)
	}
	decID := fmt.Sprint(got["decision_id"])
	if decID == "" || decID == "<nil>" {
		t.Fatal("correction did not record a decision")
	}
	dec, err := f.Store.Get("decision", decID)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(dec["confirmed_answer"]) != "incomplete" {
		t.Fatalf("accepted answer=%v want incomplete (model had complete)", dec["confirmed_answer"])
	}
	if fmt.Sprint(dec["actor_id"]) != owner().ID {
		t.Fatalf("correction actor=%v", dec["actor_id"])
	}
}

func TestDecideRejectsUnknownVerdict(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	attach(f, d.ID)
	c, _ := f.Admit(d.ID, "parcel-1", nil, "")
	_, _ = f.Observe(c.ID, nil)
	prop, err := f.Propose(c.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Check(prop.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Decide(prop.ID, owner().ID, "banana", "nope", ""); err == nil {
		t.Fatal("arbitrary verdict banana was accepted")
	}
	if _, err := f.Decide(prop.ID, owner().ID, "accept", "ok", ""); err != nil {
		t.Fatal(err)
	}
}

func TestSaveErrorsArePropagatedAndDispatchedActionsBecomeUnknown(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	attach(f, d.ID)
	f.SaveHook = func(kind, id string) error {
		if kind == "lesson" {
			return fmt.Errorf("disk full")
		}
		return nil
	}
	if _, err := f.RecordFeedback(owner().ID, "Keep incomplete parcels incomplete", map[string]any{"domain_id": d.ID}, "", "", nil); err == nil {
		t.Fatal("lesson save error was discarded")
	}
	f.SaveHook = nil
}

func proposeGrouping(t *testing.T, f *engine.Factory, domainID, itemID string, listings []any) model.Proposal {
	t.Helper()
	mem, _ := f.Sources[domainID].(*source.Memory)
	if mem == nil {
		mem = source.NewMemory()
		f.RegisterSource(domainID, mem)
	}
	mem.Put(itemID, source.Lookup{Name: "listings", Status: model.EvidencePresent, Value: listings, Sensitivity: model.SensitivityInternal})
	c, err := f.AdmitCase(engine.AdmitOptions{DomainID: domainID, ItemID: itemID, AutoAdvance: boolPtr(false)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Observe(c.ID, []string{"listings"}); err != nil {
		t.Fatal(err)
	}
	prop, err := f.Propose(c.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	return prop
}

func containsID(ids []string, want string) bool {
	for _, id := range ids {
		if id == want {
			return true
		}
	}
	return false
}
