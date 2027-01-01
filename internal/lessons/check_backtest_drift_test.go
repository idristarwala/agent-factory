package lessons_test

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func TestCheckBacktestReportsPrecisionRecallAndFlips(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	attach(f, d.ID)
	for i := 0; i < 3; i++ {
		_, prop := proposeChecked(t, f, d, "bt-accept-"+string(rune('a'+i)))
		if _, err := f.Decide(prop.ID, owner().ID, "accept", "ok", ""); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 2; i++ {
		_, prop := proposeChecked(t, f, d, "bt-reject-"+string(rune('a'+i)))
		if _, err := f.Decide(prop.ID, owner().ID, "reject", "no", ""); err != nil {
			t.Fatal(err)
		}
	}

	strict := map[string]any{
		"id": "must_be_incomplete", "action": "block", "message": "answer must be incomplete",
		"assert": map[string]any{"field": "answer", "op": "eq", "value": "incomplete"},
	}
	fp, err := f.BacktestCheck(d.ID, strict)
	if err != nil {
		t.Fatal(err)
	}
	if fp.Accepted != 3 || fp.Rejected != 2 {
		t.Fatalf("unexpected cohort %#v", fp)
	}
	if fp.FalsePositives != 3 || fp.FalsePositiveRate != 1 {
		t.Fatalf("expected accepted cases to flip as false positives: %#v", fp)
	}
	if fp.TruePositives != 2 || fp.Recall != 1 {
		t.Fatalf("rejected cases should be true positives: %#v", fp)
	}
	if fp.Precision != 2.0/5.0 {
		t.Fatalf("precision=%v report=%#v", fp.Precision, fp)
	}
	if len(fp.FalsePositiveFlips) != 3 {
		t.Fatalf("fp flips=%d", len(fp.FalsePositiveFlips))
	}

	lenient := map[string]any{
		"id": "answer_present", "action": "retry", "message": "answer required",
		"assert": map[string]any{"field": "answer", "op": "present"},
	}
	fn, err := f.BacktestCheck(d.ID, lenient)
	if err != nil {
		t.Fatal(err)
	}
	if fn.FalseNegatives != 2 || fn.FalseNegativeRate != 1 {
		t.Fatalf("lenient check should miss rejected cases: %#v", fn)
	}
	if fn.FalsePositives != 0 || fn.Precision != 0 {
		t.Fatalf("lenient check should not block accepted cases: %#v", fn)
	}
	if len(fn.FalseNegativeFlips) != 2 {
		t.Fatalf("fn flips=%d", len(fn.FalseNegativeFlips))
	}
}

func TestConfirmCheckDraftBacktestsBeforeActivation(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	attach(f, d.ID)
	for i := 0; i < 2; i++ {
		_, prop := proposeChecked(t, f, d, "confirm-bt-"+string(rune('a'+i)))
		if _, err := f.Decide(prop.ID, owner().ID, "accept", "ok", ""); err != nil {
			t.Fatal(err)
		}
	}
	_, prop := proposeChecked(t, f, d, "confirm-bt-reject")
	if _, err := f.Decide(prop.ID, owner().ID, "reject", "no", ""); err != nil {
		t.Fatal(err)
	}
	gaps, err := f.MineGaps(d.ID, "24h")
	if err != nil || len(gaps) == 0 {
		_, reject := proposeChecked(t, f, d, "confirm-bt-reject-2")
		if _, err := f.Decide(reject.ID, owner().ID, "reject", "no", ""); err != nil {
			t.Fatal(err)
		}
		gaps, err = f.MineGaps(d.ID, "24h")
	}
	if err != nil || len(gaps) == 0 {
		t.Fatalf("gaps=%v err=%v", gaps, err)
	}
	drafted, err := f.DraftFromGap(gaps[0].ID, owner().ID, "check")
	if err != nil {
		t.Fatal(err)
	}
	draft := drafted["check_draft"].(model.CheckDraft)
	before, _ := f.Store.Get("domain", d.ID)
	cfgID := fmt.Sprint(before["current_configuration_id"])
	report, err := f.BacktestCheckDraft(draft.ID)
	if err != nil {
		t.Fatal(err)
	}
	if report.Cases == 0 {
		t.Fatalf("expected historical cases in backtest %#v", report)
	}
	afterPreview, _ := f.Store.Get("domain", d.ID)
	if fmt.Sprint(afterPreview["current_configuration_id"]) != cfgID {
		t.Fatal("backtest must not activate the check")
	}
	if _, err := f.ConfirmCheckDraft(draft.ID, owner().ID); err != nil {
		t.Fatal(err)
	}
	raw, _ := f.Store.Get("check_draft", draft.ID)
	if raw["backtest"] == nil {
		t.Fatalf("confirm must persist the backtest: %#v", raw)
	}
	if fmt.Sprint(raw["state"]) != "confirmed" {
		t.Fatalf("state=%v", raw["state"])
	}
}

func TestLeaveOneOutDriftIsolatesCoActiveLesson(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	attach(f, d.ID)
	healthy := activateParcelLesson(t, f, d, "Keep complete parcels complete", model.LessonJudgment)
	dRaw, _ := f.Store.Get("domain", d.ID)
	d.CurrentConfigurationID = fmt.Sprint(dRaw["current_configuration_id"])
	for i := 0; i < 5; i++ {
		_, prop := proposeChecked(t, f, d, "loo-ok-"+string(rune('a'+i)))
		if len(prop.LessonIDs) == 0 {
			t.Fatal("healthy lesson did not fire")
		}
		if _, err := f.Decide(prop.ID, owner().ID, "accept", "ok", ""); err != nil {
			t.Fatal(err)
		}
	}
	bad := model.Lesson{
		ID: "lesson-loo-bad", DomainID: d.ID, Statement: "Treat every parcel as needing a second look",
		State: model.LessonActive, Kind: model.LessonJudgment, Scope: map[string]any{"kind": "all"},
	}
	if err := f.Store.Put("lesson", bad.ID, bad); err != nil {
		t.Fatal(err)
	}
	cfgRaw, _ := f.Store.Get("configuration", d.CurrentConfigurationID)
	rawCfg, _ := json.Marshal(cfgRaw)
	var cfg model.Configuration
	if err := json.Unmarshal(rawCfg, &cfg); err != nil {
		t.Fatal(err)
	}
	cfg.ActiveLessonIDs = append(cfg.ActiveLessonIDs, bad.ID)
	if err := f.Store.Put("configuration", cfg.ID, cfg); err != nil {
		t.Fatal(err)
	}
	d.CurrentConfigurationID = cfg.ID
	if err := f.Store.Put("domain", d.ID, d); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		_, prop := proposeChecked(t, f, d, "loo-bad-"+string(rune('a'+i)))
		prop.LessonIDs = []string{healthy.ID, bad.ID}
		if err := f.Store.Put("proposal", prop.ID, prop); err != nil {
			t.Fatal(err)
		}
		if _, err := f.Decide(prop.ID, owner().ID, "reject", "wrong", ""); err != nil {
			t.Fatal(err)
		}
	}
	healthyRaw, _ := f.Store.Get("lesson", healthy.ID)
	badRaw, _ := f.Store.Get("lesson", bad.ID)
	if fmt.Sprint(healthyRaw["state"]) != string(model.LessonActive) {
		t.Fatalf("healthy co-active lesson was paused: %#v", healthyRaw)
	}
	if fmt.Sprint(badRaw["state"]) != string(model.LessonPaused) {
		t.Fatalf("bad lesson should trip the leave-one-out breaker: %#v", badRaw)
	}
	attrs, err := f.LeaveOneOutDrift(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	var healthyAttr, badAttr *model.DriftAttribution
	for i := range attrs {
		if attrs[i].SubjectID == healthy.ID {
			healthyAttr = &attrs[i]
		}
		if attrs[i].SubjectID == bad.ID {
			badAttr = &attrs[i]
		}
	}
	if healthyAttr == nil {
		t.Fatalf("missing healthy attribution %#v", attrs)
	}
	if healthyAttr.MarginalHarm > d.HMax {
		t.Fatalf("healthy lesson still carries co-active harm: %#v", healthyAttr)
	}
	if badAttr != nil && badAttr.RawHarm <= d.HMax && fmt.Sprint(badRaw["state"]) != string(model.LessonPaused) {
		t.Fatalf("bad lesson attribution %#v", badAttr)
	}
}

func hasLessonID(ids []string, want string) bool {
	for _, id := range ids {
		if id == want {
			return true
		}
	}
	return false
}

func TestLeaveOneOutAttributesChecksAndRules(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	attach(f, d.ID)
	_, prop := proposeChecked(t, f, d, "loo-check-a")
	if _, err := f.Decide(prop.ID, owner().ID, "reject", "no", ""); err != nil {
		t.Fatal(err)
	}
	attrs, err := f.LeaveOneOutDrift(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	foundCheck := false
	for _, attr := range attrs {
		if attr.SubjectKind == "check" {
			foundCheck = true
		}
	}
	if !foundCheck {
		t.Fatalf("expected check attribution %#v", attrs)
	}
}
