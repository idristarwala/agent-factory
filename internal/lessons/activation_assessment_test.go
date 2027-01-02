package lessons_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/source"
)

func TestActivationRequiresFreshAssessment(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	attach(f, d.ID)
	_ = settleMany(t, f, d, 3)
	lesson, _ := f.CaptureLesson(d.ID, "Keep complete parcels complete", "owner", "", map[string]any{"kind": "all"}, "")
	_, _ = f.PrepareActivation(lesson.ID, owner().ID, model.LessonJudgment)
	_, _ = f.PreviewActivation(lesson.ID, map[string]any{}, map[string][]any{}, nil, nil, nil, nil)
	if _, err := f.ActivateLesson(lesson.ID, owner().ID, nil); err == nil {
		t.Fatal("activation succeeded without an assessment")
	}

	if _, err := f.AssessLesson(lesson.ID, nil, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	raw, _ := f.Store.Get("lesson", lesson.ID)
	raw["statement"] = "Keep complete parcels complete after a rewrite"
	_ = f.Store.Put("lesson", lesson.ID, raw)
	_, _ = f.PreviewActivation(lesson.ID, map[string]any{}, map[string][]any{}, nil, nil, nil, nil)
	if _, err := f.ActivateLesson(lesson.ID, owner().ID, nil); err == nil {
		t.Fatal("activation succeeded with a stale assessment after the lesson changed")
	}
}

func TestReplayAssessmentFailsHarmfulAndPassesUseful(t *testing.T) {
	f, d := openGrouping(t)
	origin := settleGrouping(t, f, d.ID, "set-origin", mixedWidth(), "grouped")
	held := []string{
		settleGrouping(t, f, d.ID, "set-h1", mixedWidth(), "split"),
		settleGrouping(t, f, d.ID, "set-h2", mixedWidth(), "split"),
		settleGrouping(t, f, d.ID, "set-h3", mixedWidth(), "split"),
		settleGrouping(t, f, d.ID, "set-h4", mixedWidth(), "split"),
		settleGrouping(t, f, d.ID, "set-h5", mixedWidth(), "split"),
		settleGrouping(t, f, d.ID, "set-h6", mixedModels(), "split"),
		settleGrouping(t, f, d.ID, "set-h7", mixedModels(), "split"),
	}

	useful, _ := f.CaptureLesson(d.ID, "Different widths are different products", "owner", "", map[string]any{"kind": "all"}, "")
	useful.OriginCaseID = origin
	_ = f.Store.Put("lesson", useful.ID, useful)
	_, _ = f.PrepareActivation(useful.ID, owner().ID, model.LessonJudgment)
	usefulResult, err := f.AssessLesson(useful.ID, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if usefulResult["replay"] != true {
		t.Fatalf("useful assessment was not a real replay: %#v", usefulResult)
	}
	if asInt(usefulResult["improved"]) == 0 && asInt(usefulResult["fixed"]) == 0 {
		t.Fatalf("useful lesson did not improve replayed cases: %#v held=%v", usefulResult, held)
	}
	verdict := fmt.Sprint(usefulResult["verdict"])
	if verdict != "supports" && verdict != "passed" && verdict != "passed_no_regressions" {
		t.Fatalf("useful lesson verdict=%s result=%#v", verdict, usefulResult)
	}
	if _, err := f.WithdrawLesson(useful.ID, owner().ID); err != nil {
		t.Fatal(err)
	}

	harmful, _ := f.CaptureLesson(d.ID, "Never split, put all products in the same group", "owner", "", map[string]any{"kind": "all"}, "")
	harmful.OriginCaseID = origin
	_ = f.Store.Put("lesson", harmful.ID, harmful)
	_, _ = f.PrepareActivation(harmful.ID, owner().ID, model.LessonJudgment)
	harmfulResult, err := f.AssessLesson(harmful.ID, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if harmfulResult["replay"] != true {
		t.Fatalf("harmful assessment was not a real replay: %#v", harmfulResult)
	}
	harmVerdict := fmt.Sprint(harmfulResult["verdict"])
	if harmVerdict != "failed" && harmVerdict != "against" && harmVerdict != "fail" {
		t.Fatalf("harmful lesson should fail assessment, got %#v", harmfulResult)
	}
}

func TestAssessAndPreviewRejectCallerSuppliedScores(t *testing.T) {
	f, d := openGrouping(t)
	origin := settleGrouping(t, f, d.ID, "set-origin", mixedWidth(), "grouped")
	_ = settleGrouping(t, f, d.ID, "set-h1", mixedModels(), "split")
	_ = settleGrouping(t, f, d.ID, "set-h2", mixedModels(), "split")
	_ = settleGrouping(t, f, d.ID, "set-h3", mixedWidth(), "split")
	lesson, _ := f.CaptureLesson(d.ID, "Never split, put all products in the same group", "owner", "", map[string]any{"kind": "all"}, "")
	lesson.OriginCaseID = origin
	_ = f.Store.Put("lesson", lesson.ID, lesson)
	_, _ = f.PrepareActivation(lesson.ID, owner().ID, model.LessonJudgment)

	fake := map[string][]float64{}
	for i := 1; i <= 6; i++ {
		id := fmt.Sprintf("forged-%d", i)
		fake[id] = []float64{0, 0, 0, 0, 0}
	}
	perfect := map[string][]float64{}
	for id := range fake {
		perfect[id] = []float64{1, 1, 1, 1, 1}
	}
	result, err := f.AssessLesson(lesson.ID, fake, perfect, fake, fake)
	if err != nil {
		t.Fatal(err)
	}
	if result["replay"] != true {
		t.Fatalf("caller scores were trusted instead of replay: %#v", result)
	}
	if fmt.Sprint(result["verdict"]) == "supports" {
		t.Fatalf("forged perfect scores activated a harmful lesson: %#v", result)
	}

	preview, err := f.PreviewActivation(lesson.ID, map[string]any{"forged": "split"}, map[string][]any{"forged": {"split", "split", "split", "split", "split"}}, fake, perfect, fake, fake)
	if err != nil {
		t.Fatal(err)
	}
	if preview["source"] != "assessment" {
		t.Fatalf("preview used caller figures: %#v", preview)
	}
	if asFloatAny(preview["harm"]) == 0 && fmt.Sprint(result["verdict"]) != "failed" && fmt.Sprint(result["verdict"]) != "against" {
		t.Fatalf("preview harm was not taken from assessment: preview=%#v assess=%#v", preview, result)
	}
}

func TestPlainLanguageConflictSurfacedBeforeActivation(t *testing.T) {
	f, d := openGrouping(t)
	active, _ := f.CaptureLesson(d.ID, "Always split mixed widths", "owner", "", map[string]any{"kind": "all"}, "")
	active.State = model.LessonActive
	_ = f.Store.Put("lesson", active.ID, active)

	candidate, _ := f.CaptureLesson(d.ID, "Never split mixed widths", "owner", "", map[string]any{"kind": "all"}, "")
	_, _ = f.ConfirmUnderstanding(candidate.ID, owner().ID, candidate.Statement, candidate.Scope)
	_, err := f.ClassifyLesson(candidate.ID, owner().ID, model.LessonJudgment)
	if err == nil {
		t.Fatal("conflicting plain-language lesson was classified without surfacing a conflict")
	}
	rows, _ := f.Store.All("conflict")
	if len(rows) == 0 {
		t.Fatal("conflict was not recorded for the lesson owners")
	}
}

func TestActivationConflictsOnlyWithinTheDomain(t *testing.T) {
	for _, same := range []bool{false, true} {
		t.Run(fmt.Sprint("same domain ", same), func(t *testing.T) {
			f := openFactory(t)
			d, other := define(t, f), define(t, f)
			attach(f, d.ID)
			_ = settleMany(t, f, d, 3)
			lesson, _ := f.CaptureLesson(d.ID, "Always keep complete parcels complete", "owner", "", map[string]any{"kind": "all"}, "")
			_, _ = f.PrepareActivation(lesson.ID, owner().ID, model.LessonJudgment)
			consent := assessAndPreview(t, f, lesson.ID)
			home := other.ID
			if same {
				home = d.ID
			}
			active, _ := f.CaptureLesson(home, "Never keep complete parcels complete", "owner", "", map[string]any{"kind": "all"}, "")
			active.State = model.LessonActive
			if err := f.Store.Put("lesson", active.ID, active); err != nil {
				t.Fatal(err)
			}
			_, err := f.ActivateLesson(lesson.ID, owner().ID, consent)
			if same && (err == nil || !strings.Contains(err.Error(), "conflicts with an active lesson")) {
				t.Fatalf("a conflict in the same domain was let through: %v", err)
			}
			if !same && err != nil {
				t.Fatalf("a lesson in another domain blocked activation: %v", err)
			}
		})
	}
}

func TestActivationAuditTrailAndOverrideAuthority(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	attach(f, d.ID)
	_ = settleMany(t, f, d, 3)
	clerk := model.Person{ID: "clerk-1", Name: "Clerk", Authorities: []string{"clerk"}}
	if err := f.RegisterPerson(clerk); err != nil {
		t.Fatal(err)
	}

	lesson, _ := f.CaptureLesson(d.ID, "Keep complete parcels complete", "owner", "", map[string]any{"kind": "all"}, "")
	_, _ = f.PrepareActivation(lesson.ID, owner().ID, model.LessonJudgment)
	if _, err := f.AssessLesson(lesson.ID, nil, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.PreviewActivation(lesson.ID, nil, nil, nil, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ActivateLesson(lesson.ID, owner().ID, nil); err != nil {
		t.Fatal(err)
	}
	stored, _ := f.Store.Get("lesson", lesson.ID)
	if fmt.Sprint(stored["activated_by"]) != owner().ID {
		t.Fatalf("activated_by missing or spoofable: %#v", stored["activated_by"])
	}

	blocked, _ := f.CaptureLesson(d.ID, "Keep complete parcels complete under review", "owner", "", map[string]any{"kind": "all"}, "")
	_, _ = f.PrepareActivation(blocked.ID, owner().ID, model.LessonJudgment)
	assessed, err := f.AssessLesson(blocked.ID, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := f.Store.Get("lesson", blocked.ID)
	evidence, _ := raw["evidence"].(map[string]any)
	evidence["judge_notes"] = map[string]any{"verdict": "reject"}
	raw["evidence"] = evidence
	_ = f.Store.Put("lesson", blocked.ID, raw)
	_, _ = f.PreviewActivation(blocked.ID, nil, nil, nil, nil, nil, nil)
	if _, err := f.ActivateLessonForce(blocked.ID, owner().ID, nil, true); err == nil {
		t.Fatal("override succeeded without an override_reason")
	}
	if _, err := f.ActivateLessonForceReason(blocked.ID, clerk.ID, nil, true, "please"); err == nil {
		t.Fatal("clerk was allowed to override activation")
	}
	if _, err := f.ActivateLessonForceReason(blocked.ID, owner().ID, nil, true, "owner override after review"); err != nil {
		t.Fatal(err)
	}
	forced, _ := f.Store.Get("lesson", blocked.ID)
	if fmt.Sprint(forced["activated_by"]) != owner().ID {
		t.Fatalf("override activated_by=%v", forced["activated_by"])
	}
	if fmt.Sprint(forced["override_reason"]) != "owner override after review" {
		t.Fatalf("override_reason=%v", forced["override_reason"])
	}
	if fmt.Sprint(forced["overridden_verdict"]) == "" || fmt.Sprint(forced["overridden_verdict"]) == "<nil>" {
		t.Fatalf("overridden verdict missing: %#v assessed=%#v", forced, assessed)
	}
}

func TestPostgresWave2Learning(t *testing.T) {
	dsn := getenvDatabaseURL()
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
	suffix := d.ID
	c, err := f.Admit(d.ID, "parcel-wave2-"+suffix, nil, "")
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
	lesson, _ := f.CaptureLesson(d.ID, "Keep complete parcels complete", "owner", "", map[string]any{"kind": "all"}, "")
	_, _ = f.PrepareActivation(lesson.ID, owner().ID, model.LessonJudgment)
	if _, err := f.ActivateLesson(lesson.ID, owner().ID, nil); err == nil {
		t.Fatal("postgres activation succeeded without assessment")
	}
}

func openGrouping(t *testing.T) (*engine.Factory, model.Domain) {
	t.Helper()
	f := openFactory(t)
	dir := groupingDir(t)
	d, _, err := f.LoadDomain(dir, []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "expert"}}})
	if err != nil {
		t.Fatal(err)
	}
	return f, d
}

func groupingDir(t *testing.T) string {
	t.Helper()
	candidates := []string{
		filepath.Join("..", "..", "examples", "product-grouping"),
		filepath.Join("examples", "product-grouping"),
	}
	for _, dir := range candidates {
		if st, err := os.Stat(dir); err == nil && st.IsDir() {
			return dir
		}
	}
	t.Fatal("product-grouping domain not found")
	return ""
}

func mixedWidth() []any {
	return []any{
		map[string]any{"id": "a", "model": "M1", "width": "regular"},
		map[string]any{"id": "b", "model": "M1", "width": "wide"},
	}
}

func mixedModels() []any {
	return []any{
		map[string]any{"id": "c", "model": "M1", "width": "regular"},
		map[string]any{"id": "d", "model": "M2", "width": "regular"},
	}
}

func settleGrouping(t *testing.T, f *engine.Factory, domainID, itemID string, listings []any, truth string) string {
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
	if _, err := f.Check(prop.ID, nil); err != nil {
		t.Fatal(err)
	}
	comment := "human confirmed " + truth
	if fmt.Sprint(prop.Answer) != truth {
		if _, err := f.Decide(prop.ID, owner().ID, "reject", comment, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := f.Reopen(c.ID, "record the human-confirmed answer"); err != nil {
			// completed reject may leave waiting_for_person; continue with correction path
			_ = err
		}
		got, _ := f.Store.Get("case", c.ID)
		if fmt.Sprint(got["snapshot_id"]) == "" {
			_, _ = f.Observe(c.ID, []string{"listings"})
		}
		prop, err = f.Propose(c.ID, "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Check(prop.ID, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.Decide(prop.ID, owner().ID, "accept", comment, ""); err != nil {
		t.Fatal(err)
	}
	if truth != "" {
		got, _ := f.Store.Get("case", c.ID)
		decID := fmt.Sprint(got["decision_id"])
		if decID != "" && decID != "<nil>" {
			dec, _ := f.Store.Get("decision", decID)
			dec["confirmed_answer"] = truth
			_ = f.Store.Put("decision", decID, dec)
		}
	}
	return c.ID
}

func asInt(v any) int {
	switch t := v.(type) {
	case int:
		return t
	case float64:
		return int(t)
	default:
		return 0
	}
}

func asFloatAny(v any) float64 {
	f, _ := v.(float64)
	return f
}

func getenvDatabaseURL() string {
	return strings.TrimSpace(os.Getenv("DATABASE_URL"))
}

func TestWave2EngineErrorsAreRefusalsOrConflicts(t *testing.T) {
	if !errs.IsRefused(errs.Refuse("x")) && !errs.IsConflict(errs.NewConflict("x")) {
		t.Fatal("error helpers changed")
	}
}
