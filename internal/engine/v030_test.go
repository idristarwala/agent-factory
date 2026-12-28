package engine_test

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/worker"
)

func TestAdmitInlineEvidenceBeforeWorkers(t *testing.T) {
	live := &scriptedProvider{name: "openai-compatible", answer: "complete"}
	f, err := engine.Open(filepath.Join(t.TempDir(), "admit-inline.db"), live, clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	d := define(t, f)
	pool := worker.New(f, 2)
	pool.Start(context.Background())
	t.Cleanup(pool.Stop)

	c, err := f.AdmitCase(engine.AdmitOptions{
		DomainID: d.ID, ItemID: "parcel-1",
		Evidence: []engine.InlineEvidence{
			{Name: "weight", Status: model.EvidencePresent, Value: 2, Source: "scale", Sensitivity: model.SensitivityInternal},
			{Name: "destination", Status: model.EvidencePresent, Value: "north", Source: "label", Sensitivity: model.SensitivityInternal},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if c.SnapshotID == "" {
		t.Fatal("inline evidence was not attached at admit")
	}
	deadline := time.Now().Add(2 * time.Second)
	var prop model.Proposal
	for time.Now().Before(deadline) {
		got, _ := f.Store.Get("case", c.ID)
		if got != nil && fmt.Sprint(got["proposal_id"]) != "" {
			raw, _ := f.Store.Get("proposal", fmt.Sprint(got["proposal_id"]))
			prop, _ = decodeProposal(raw)
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if prop.ID == "" {
		t.Fatal("worker never proposed")
	}
	if fmt.Sprint(prop.Answer) == "cannot_answer" {
		t.Fatalf("wasted cannot_answer after inline admit: %#v", prop)
	}
}

func TestAutoAdvanceFalseLeavesCaseForAPI(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	attach(f, d.ID)
	off := false
	c, err := f.AdmitCase(engine.AdmitOptions{DomainID: d.ID, ItemID: "parcel-1", AutoAdvance: &off})
	if err != nil {
		t.Fatal(err)
	}
	pool := worker.New(f, 2)
	pool.Start(context.Background())
	t.Cleanup(pool.Stop)
	time.Sleep(150 * time.Millisecond)
	rows, _ := f.Store.All("proposal")
	if len(rows) != 0 {
		t.Fatalf("workers proposed while auto_advance was false: %#v", rows)
	}
	if _, err := f.Observe(c.ID, nil); err != nil {
		t.Fatal(err)
	}
	prop, err := f.Propose(c.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(prop.Answer) == "cannot_answer" {
		t.Fatalf("manual propose failed: %#v", prop)
	}
}

func TestActivationBlockedUnlessForced(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	lesson, _ := f.CaptureLesson(d.ID, "Hold incomplete parcels", "owner", "", map[string]any{"kind": "all"}, "")
	_, _ = f.PrepareActivation(lesson.ID, owner().ID, model.LessonJudgment)
	raw, _ := f.Store.Get("lesson", lesson.ID)
	raw["evidence"] = map[string]any{"verdict": "inconclusive", "configuration_id": d.CurrentConfigurationID}
	_ = f.Store.Put("lesson", lesson.ID, raw)
	_, _ = f.PreviewActivation(lesson.ID, map[string]any{}, map[string][]any{}, map[string][]float64{"z": {1, 1, 1, 1, 1}}, map[string][]float64{"z": {1, 1, 1, 1, 1}}, map[string][]float64{"z": {1, 1, 1, 1, 1}}, map[string][]float64{"z": {1, 1, 1, 1, 1}})
	if _, err := f.ActivateLesson(lesson.ID, owner().ID, nil); err == nil || !errs.IsConflict(err) {
		t.Fatalf("inconclusive activation should conflict, got %v", err)
	}
	if _, err := f.ActivateLessonForce(lesson.ID, owner().ID, nil, true); err != nil {
		t.Fatal(err)
	}
}

func TestActivationBlockedOnJudgeReject(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	lesson, _ := f.CaptureLesson(d.ID, "Reject this lesson", "owner", "", map[string]any{"kind": "all"}, "")
	_, _ = f.PrepareActivation(lesson.ID, owner().ID, model.LessonJudgment)
	raw, _ := f.Store.Get("lesson", lesson.ID)
	raw["evidence"] = map[string]any{
		"verdict": "supports", "configuration_id": d.CurrentConfigurationID,
		"judge_notes": map[string]any{"verdict": "reject"},
	}
	_ = f.Store.Put("lesson", lesson.ID, raw)
	_, _ = f.PreviewActivation(lesson.ID, map[string]any{}, map[string][]any{}, map[string][]float64{"z": {1}}, map[string][]float64{"z": {1}}, map[string][]float64{"z": {1}}, map[string][]float64{"z": {1}})
	if _, err := f.ActivateLesson(lesson.ID, owner().ID, nil); err == nil || !errs.IsConflict(err) {
		t.Fatalf("reject verdict should conflict, got %v", err)
	}
}

func TestPassingAssessmentActivates(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	lesson, _ := f.CaptureLesson(d.ID, "Passing lesson", "owner", "", map[string]any{"kind": "all"}, "")
	_, _ = f.PrepareActivation(lesson.ID, owner().ID, model.LessonJudgment)
	baseline, candidate := map[string][]float64{}, map[string][]float64{}
	for _, id := range []string{"other-1", "other-2", "other-3", "other-4", "other-5", "other-6"} {
		baseline[id] = []float64{0, 0, 0, 0, 0}
		candidate[id] = []float64{1, 1, 1, 1, 1}
	}
	result, err := f.AssessLesson(lesson.ID, baseline, candidate, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result["verdict"] != "supports" {
		t.Fatalf("assess=%#v", result)
	}
	_, _ = f.PreviewActivation(lesson.ID, map[string]any{}, map[string][]any{}, map[string][]float64{"other-1": {0, 0, 0, 0, 0}}, map[string][]float64{"other-1": {1, 1, 1, 1, 1}}, map[string][]float64{"other-1": {0, 0, 0, 0, 0}}, map[string][]float64{"other-1": {0, 0, 0, 0, 0}})
	if _, err := f.ActivateLesson(lesson.ID, owner().ID, nil); err != nil {
		t.Fatal(err)
	}
}

func TestAskedQuestionRoundTripAndDomainFeedback(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	attach(f, d.ID)
	c, _ := f.Admit(d.ID, "parcel-1", nil, "")
	fb, err := f.RecordFeedback(owner().ID, "Keep incomplete parcels or mark them complete", map[string]any{}, c.ID, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if fb.Outcome == nil || *fb.Outcome != model.FeedbackAsked {
		t.Fatalf("expected asked, got %#v", fb)
	}
	qid, _ := fb.LookingAt["question_id"].(string)
	if qid == "" {
		t.Fatal("missing question id")
	}
	answered, err := f.AnswerQuestion(qid, owner().ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if answered.Outcome == nil || *answered.Outcome != model.FeedbackHeld {
		t.Fatalf("answer did not resume capture: %#v", answered)
	}
	lessons, _ := f.Store.All("lesson")
	if len(lessons) == 0 {
		t.Fatal("expected a captured lesson")
	}

	domainFB, err := f.RecordFeedback(owner().ID, "Always keep incomplete parcels incomplete", map[string]any{"domain_id": d.ID}, "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if domainFB.Outcome != nil && domainFB.OutcomeReason == "no domain context for a lesson" {
		t.Fatalf("domain feedback held without case: %#v", domainFB)
	}
	if domainFB.Outcome == nil || (*domainFB.Outcome != model.FeedbackHeld && *domainFB.Outcome != model.FeedbackAsked) {
		t.Fatalf("domain feedback=%#v", domainFB)
	}
}

func TestHeldOutAssessmentUsesRecentCases(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	attach(f, d.ID)
	c, _ := f.Admit(d.ID, "parcel-1", nil, "")
	_, _ = f.Observe(c.ID, nil)
	prop, _ := f.Propose(c.ID, "")
	_, _ = f.Check(prop.ID, nil)
	_, _ = f.Decide(prop.ID, owner().ID, "accept", "ok", "")
	lesson, _ := f.CaptureLesson(d.ID, "Held out check", "owner", "", map[string]any{"kind": "all"}, "")
	lesson.Effect = map[string]any{"answer": "incomplete"}
	_ = f.Store.Put("lesson", lesson.ID, lesson)
	_, _ = f.PrepareActivation(lesson.ID, owner().ID, model.LessonJudgment)
	result, err := f.AssessLessonHeldOut(lesson.ID, nil, nil, nil, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if result["held_out"] != true {
		t.Fatalf("held_out missing: %#v", result)
	}
}

func TestExplicitZeroReviewRate(t *testing.T) {
	f := openFactory(t)
	d, _, err := f.Define(engine.DefineInput{
		Goal: "rate", Authorities: map[string][]string{"owner": {"decide"}}, People: []model.Person{owner()},
		AllowedAnswers: []string{"complete"}, CaseDefinition: "parcel", SpendingLimit: 10, HMax: 0.05, ExpertTimeLimit: 20,
		RandomReviewRate: engine.Float64Ptr(0),
	})
	if err != nil {
		t.Fatal(err)
	}
	if d.RandomReviewRate != 0 {
		t.Fatalf("explicit 0 became %v", d.RandomReviewRate)
	}
	omitted, _, err := f.Define(engine.DefineInput{
		Goal: "rate2", Authorities: map[string][]string{"owner": {"decide"}}, People: []model.Person{owner()},
		AllowedAnswers: []string{"complete"}, CaseDefinition: "parcel", SpendingLimit: 10, HMax: 0.05, ExpertTimeLimit: 20,
		DomainID: "rate-default",
	})
	if err != nil {
		t.Fatal(err)
	}
	if omitted.RandomReviewRate != 0.2 {
		t.Fatalf("omitted rate=%v", omitted.RandomReviewRate)
	}
}

func TestTokenUsageTotals(t *testing.T) {
	f := openFactory(t)
	_ = f.Store.AppendEvent(f.Clock.NowISO(), "model_call", map[string]any{
		"role": "worker", "prompt_tokens": 11, "completion_tokens": 7, "reasoning_tokens": 3, "total_tokens": 18,
	})
	got := f.TokenUsage()
	if got["prompt_tokens"] != 11 || got["completion_tokens"] != 7 || got["reasoning_tokens"] != 3 || got["total_tokens"] != 18 || got["calls"] != 1 {
		t.Fatalf("%#v", got)
	}
}

func decodeProposal(raw map[string]any) (model.Proposal, error) {
	return model.Proposal{
		ID: fmt.Sprint(raw["id"]), Answer: raw["answer"], CaseID: fmt.Sprint(raw["case_id"]),
	}, nil
}
