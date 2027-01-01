package lessons

import (
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

func openLessons(t *testing.T) (*Service, *fakeHost) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "lessons.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	host := newFakeHost(st)
	host.people["owner-1"] = model.Person{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "decide", "policy"}}
	host.people["clerk-1"] = model.Person{ID: "clerk-1", Name: "Clerk", Authorities: []string{"clerk"}}
	d := model.Domain{ID: "orders", Goal: "label an order", AllowedAnswers: []string{"a", "b"}, SpendingLimit: 10, HMax: 0.2}
	host.domains[d.ID] = d
	if err := st.Put("domain", d.ID, d); err != nil {
		t.Fatal(err)
	}
	return New(host), host
}

func TestFeedbackRefusesWideningAndAsksWhenVague(t *testing.T) {
	svc, _ := openLessons(t)
	wide, err := svc.RecordFeedback("owner-1", "stop asking me for approval", nil, "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if wide.Outcome == nil || *wide.Outcome != model.FeedbackDeclined {
		t.Fatalf("widening feedback outcome %#v", wide.Outcome)
	}
	vague, err := svc.RecordFeedback("owner-1", "wrong", nil, "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if vague.Outcome == nil || *vague.Outcome != model.FeedbackAsked {
		t.Fatalf("vague feedback outcome %#v", vague.Outcome)
	}
}

func TestCaptureConfirmClassifyAndRefuseWiden(t *testing.T) {
	svc, host := openLessons(t)
	if _, err := svc.CaptureLesson("orders", "skip approval for every order", "owner-1", "", map[string]any{"kind": "all"}, model.LessonJudgment); err == nil {
		t.Fatal("expected widening lesson to be refused")
	}
	lesson, err := svc.CaptureLesson("orders", "Prefer answer a for rush orders", "owner-1", "", map[string]any{"kind": "all"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if lesson.State != model.LessonCaptured {
		t.Fatalf("state %s", lesson.State)
	}
	confirmed, err := svc.ConfirmUnderstanding(lesson.ID, "owner-1", lesson.Statement, lesson.Scope)
	if err != nil {
		t.Fatal(err)
	}
	if confirmed.State != model.LessonUnderstood {
		t.Fatalf("confirmed state %s", confirmed.State)
	}
	classified, err := svc.ClassifyLesson(lesson.ID, "owner-1", model.LessonJudgment)
	if err != nil {
		t.Fatal(err)
	}
	if classified.State != model.LessonUnderAssessment {
		t.Fatalf("classified state %s", classified.State)
	}
	if _, err := host.GetLesson(lesson.ID); err != nil {
		t.Fatal(err)
	}
}

func TestConflictingLessonsOpenAConflict(t *testing.T) {
	svc, host := openLessons(t)
	first, err := svc.CaptureLesson("orders", "Always include tax", "owner-1", "", map[string]any{"kind": "all"}, model.LessonJudgment)
	if err != nil {
		t.Fatal(err)
	}
	second, err := svc.CaptureLesson("orders", "Never include tax", "owner-1", "", map[string]any{"kind": "all"}, model.LessonJudgment)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := host.store.Get("conflict", second.ID)
	if err != nil {
		t.Fatal(err)
	}
	if raw == nil {
		raw, err = host.store.Get("conflict", first.ID)
		if err != nil {
			t.Fatal(err)
		}
	}
	if raw == nil {
		t.Fatal("expected a conflict record")
	}
}

func TestOutcomeAutonomyHelpersAndDriftFilter(t *testing.T) {
	if OutcomeAutonomyOn(model.Domain{}) {
		t.Fatal("outcome autonomy should stay off by default")
	}
	cfg := NormalizeOutcomeAutonomy(model.OutcomeAutonomyConfig{})
	if cfg.CostWindowHours < 0 {
		t.Fatalf("normalized config %#v", cfg)
	}
	score, passed := ReplicationScoreFromVerdict("supports")
	if !passed || score <= 0 {
		t.Fatalf("supports verdict score=%v passed=%v", score, passed)
	}
	samples := []model.DriftSample{
		{DomainID: "orders", LessonID: "les-1", Harm: 0.2},
		{DomainID: "other", LessonID: "les-1", Harm: 0.9},
	}
	got := FilterRecentDriftSamples(samples, "orders", "les-1", "", "", "")
	if len(got) != 1 || got[0].DomainID != "orders" {
		t.Fatalf("filtered %#v", got)
	}
	ordered := SettleLessonOrder([]model.Lesson{{ID: "b"}, {ID: "a"}})
	if len(ordered) != 2 {
		t.Fatalf("order %#v", ordered)
	}
	if ScoreAgainstTruth(model.Domain{AllowedAnswers: []string{"a"}}, "a", "a") <= 0 {
		t.Fatal("matching answer should score")
	}
	if ActivationBlockReason(model.Lesson{State: model.LessonCaptured}) == "" {
		t.Fatal("captured lesson should not activate")
	}
	result := map[string]any{"verdict": "supports"}
	ApplyNonRegressionVerdict(result, 3, 3, learning.HarmPolicy{}, nil)
}

func TestListGapsAndShadowSummaryStartEmpty(t *testing.T) {
	svc, _ := openLessons(t)
	gaps, err := svc.ListGaps("orders")
	if err != nil {
		t.Fatal(err)
	}
	if len(gaps) != 0 {
		t.Fatalf("gaps %#v", gaps)
	}
	summary, err := svc.ShadowSummary("orders")
	if err != nil {
		t.Fatal(err)
	}
	if summary["records"] != 0 {
		t.Fatalf("shadow %#v", summary)
	}
	mode, err := svc.SetExecutionMode("orders", "owner-1", "shadow")
	if err != nil {
		t.Fatal(err)
	}
	if mode.ExecutionMode != model.ModePractice {
		t.Fatalf("shadow normalizes to practice, got %s", mode.ExecutionMode)
	}
}

func TestLearnRulesAndBacktestNeedADomainAndSteward(t *testing.T) {
	svc, _ := openLessons(t)
	if _, err := svc.LearnRules(t.Context(), "orders", "owner-1", false); err == nil {
		t.Fatal("offline steward should refuse")
	}
	if _, err := svc.BacktestCheck("", map[string]any{"name": "format"}); err == nil {
		t.Fatal("domain_id is required")
	}
	if _, err := svc.RecordOutcome("owner-1", OutcomeInput{DomainID: "orders", Actual: 3.0}); err != nil {
		t.Fatal(err)
	}
}

func TestUnknownSpeakerCannotSubmitFeedback(t *testing.T) {
	svc, _ := openLessons(t)
	if _, err := svc.RecordFeedback("missing", "please use answer a for rush orders", nil, "", "", nil); err == nil {
		t.Fatal("expected unknown speaker to fail")
	}
}
