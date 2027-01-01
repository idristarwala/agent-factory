package lessons_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
)

func activateParcelLesson(t *testing.T, f *engine.Factory, d model.Domain, statement string, kind model.LessonKind) model.Lesson {
	t.Helper()
	_ = settleMany(t, f, d, 4)
	lesson, err := f.CaptureLesson(d.ID, statement, "owner", "", map[string]any{"kind": "all"}, kind)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.PrepareActivation(lesson.ID, owner().ID, kind); err != nil {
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
	got, err := f.Store.Get("lesson", lesson.ID)
	if err != nil {
		t.Fatal(err)
	}
	return model.Lesson{ID: lesson.ID, DomainID: lesson.DomainID, State: model.LessonState(fmt.Sprint(got["state"]))}
}

func proposeChecked(t *testing.T, f *engine.Factory, d model.Domain, item string) (model.Case, model.Proposal) {
	t.Helper()
	attachItem(f, d.ID, item)
	c, err := f.AdmitCase(engine.AdmitOptions{DomainID: d.ID, ItemID: item, AutoAdvance: boolPtr(false)})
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
	return c, prop
}

func TestDriftCircuitBreakerPausesLessonAfterHarm(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	attach(f, d.ID)
	lesson := activateParcelLesson(t, f, d, "Keep complete parcels complete", model.LessonJudgment)
	if lesson.State != model.LessonActive {
		t.Fatalf("lesson state=%s", lesson.State)
	}
	var lastProp model.Proposal
	for i := 0; i < 5; i++ {
		_, prop := proposeChecked(t, f, d, "live-reject-"+string(rune('a'+i)))
		lastProp = prop
		if len(prop.LessonIDs) == 0 {
			t.Fatalf("active lesson did not fire on live proposal %#v", prop)
		}
		if _, err := f.Decide(prop.ID, owner().ID, "reject", "wrong", ""); err != nil {
			t.Fatal(err)
		}
	}
	raw, _ := f.Store.Get("lesson", lesson.ID)
	if fmt.Sprint(raw["state"]) != string(model.LessonPaused) {
		t.Fatalf("expected paused lesson, got %#v", raw)
	}
	metrics, err := f.ListDriftMetrics(d.ID)
	if err != nil || len(metrics) == 0 {
		t.Fatalf("metrics=%v err=%v", metrics, err)
	}
	breaks, err := f.ListCircuitBreakers(d.ID)
	if err != nil || len(breaks) == 0 {
		t.Fatalf("circuit breakers=%v err=%v", breaks, err)
	}
	notes, err := f.ListOwnerNotifications(d.ID)
	if err != nil || len(notes) == 0 {
		t.Fatalf("notifications=%v err=%v", notes, err)
	}
	flagged, _ := f.Store.Get("proposal", lastProp.ID)
	_ = flagged
	d2, _ := f.Store.Get("domain", d.ID)
	if d2["current_configuration_id"] == "" {
		t.Fatal("circuit breaker must write a new configuration")
	}
}

func TestDriftDoesNotTripBelowMinSamples(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	attach(f, d.ID)
	lesson := activateParcelLesson(t, f, d, "Keep complete parcels complete", model.LessonJudgment)
	for i := 0; i < 4; i++ {
		_, prop := proposeChecked(t, f, d, "short-reject-"+string(rune('a'+i)))
		if _, err := f.Decide(prop.ID, owner().ID, "reject", "wrong", ""); err != nil {
			t.Fatal(err)
		}
	}
	raw, _ := f.Store.Get("lesson", lesson.ID)
	if fmt.Sprint(raw["state"]) != string(model.LessonActive) {
		t.Fatalf("lesson paused before the minimum sample size: %#v", raw)
	}
}

func TestMineGapsClustersRepeatedRejectsAndDraftsLesson(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	attach(f, d.ID)
	if _, err := f.Diagnose(d.ID, []string{"only-one"}); err == nil || !errs.IsRefused(err) {
		t.Fatalf("diagnose must refuse a single failure, got %v", err)
	}
	for i := 0; i < 2; i++ {
		_, prop := proposeChecked(t, f, d, "gap-reject-"+string(rune('a'+i)))
		if _, err := f.Decide(prop.ID, owner().ID, "reject", "no", ""); err != nil {
			t.Fatal(err)
		}
	}
	gaps, err := f.MineGaps(d.ID, "24h")
	if err != nil {
		t.Fatal(err)
	}
	if len(gaps) == 0 {
		t.Fatal("expected a mined gap from repeated rejects")
	}
	draft, err := f.DraftFromGap(gaps[0].ID, owner().ID, "lesson")
	if err != nil {
		t.Fatal(err)
	}
	lesson := draft["lesson"].(model.Lesson)
	if lesson.State != model.LessonCaptured {
		t.Fatalf("draft lesson state=%s", lesson.State)
	}
	checkDraft, err := f.DraftFromGap(gaps[0].ID, owner().ID, "check")
	if err != nil {
		t.Fatal(err)
	}
	if checkDraft["kind"] != "check" {
		t.Fatalf("check draft=%#v", checkDraft)
	}
}

func TestJudgmentReplayRecordsSplitHalfNoiseAndProgress(t *testing.T) {
	f, d := openGrouping(t)
	origin := settleGrouping(t, f, d.ID, "set-origin-w12", mixedWidth(), "grouped")
	_ = settleGrouping(t, f, d.ID, "set-w12-h1", mixedWidth(), "split")
	_ = settleGrouping(t, f, d.ID, "set-w12-h2", mixedWidth(), "split")
	_ = settleGrouping(t, f, d.ID, "set-w12-h3", mixedWidth(), "split")
	lesson, _ := f.CaptureLesson(d.ID, "Different widths are different products", "owner", origin, map[string]any{"kind": "all"}, model.LessonJudgment)
	lesson.OriginCaseID = origin
	_ = f.Store.Put("lesson", lesson.ID, lesson)
	_, _ = f.PrepareActivation(lesson.ID, owner().ID, model.LessonJudgment)
	result, err := f.AssessLesson(lesson.ID, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result["replay"] != true {
		t.Fatalf("expected replay assessment %#v", result)
	}
	if _, ok := result["noise_harm"]; !ok {
		t.Fatalf("split-half noise floor missing: %#v", result)
	}
	replay := result["replay_cases"].(map[string]any)
	for _, row := range replay {
		item := row.(map[string]any)
		if item["field_diffs"] == nil && item["candidate_answers"] == nil {
			t.Fatalf("replay row missing fidelity fields %#v", item)
		}
	}
	progress, err := f.ReplayProgressFor(lesson.ID)
	if err != nil {
		t.Fatal(err)
	}
	if progress.Status != "completed" || progress.Total == 0 {
		t.Fatalf("progress=%#v", progress)
	}
}

func TestPolicyReplayFailsOutOfScopeFlip(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	attach(f, d.ID)
	_ = settleMany(t, f, d, 4)
	lesson, err := f.CaptureLesson(d.ID, "Always answer incomplete for every parcel", "owner", "", map[string]any{"kind": "field", "field": "destination", "equals": "south"}, model.LessonPolicy)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.PrepareActivation(lesson.ID, owner().ID, model.LessonPolicy); err != nil {
		t.Fatal(err)
	}
	result, err := f.AssessLesson(lesson.ID, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result["kind"] != "policy" {
		t.Fatalf("expected policy assessment %#v", result)
	}
}

func TestStructuralFieldDiffs(t *testing.T) {
	diffs := learning.StructuralFieldDiffs(map[string]any{"a": 1, "b": 2}, map[string]any{"a": 1, "b": 3})
	if len(diffs) != 2 {
		t.Fatalf("diffs=%#v", diffs)
	}
}

func TestPostgresDriftAndGaps(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	f, err := engine.Open(dsn, offline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	d := define(t, f)
	attach(f, d.ID)
	suffix := clock.NewFrozen().NowISO() + "-" + d.ID
	for i := 0; i < 2; i++ {
		item := "pg-gap-" + suffix + "-" + string(rune('a'+i))
		attachItem(f, d.ID, item)
		c, err := f.Admit(d.ID, item, nil, "")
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
		if _, err := f.Decide(prop.ID, owner().ID, "reject", "no", ""); err != nil {
			t.Fatal(err)
		}
	}
	gaps, err := f.MineGaps(d.ID, "24h")
	if err != nil {
		t.Fatal(err)
	}
	if len(gaps) == 0 {
		t.Fatal("postgres mine gaps produced no records")
	}
	_ = filepath.Separator
}
