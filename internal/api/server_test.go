package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/api"
	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestDeclarativeDomainLifecycleOverHTTP(t *testing.T) {
	f, srv, token := startAPI(t, "api.db")

	dir := writeDomain(t)
	loaded := post(t, token, srv.URL+"/api/domains/load", map[string]any{
		"path": dir,
		"people": []map[string]any{
			{"id": "owner-1", "name": "Owner", "authorities": []string{"owner", "expert"}},
		},
	})
	domain := loaded["domain"].(map[string]any)
	domainID := domain["id"].(string)

	admitted := post(t, token, srv.URL+"/api/admit", map[string]any{"domain_id": domainID, "item_id": "cluster-1"})
	caseID := admitted["id"].(string)

	observed := post(t, token, srv.URL+"/api/observe", map[string]any{
		"case_id": caseID,
		"evidence": []map[string]any{
			{"name": "barcode", "status": "failed", "source": "scanner", "sensitivity": "internal"},
			{"name": "specs", "status": "absent", "source": "catalog", "sensitivity": "internal"},
			{"name": "supplier", "status": "unknown", "source": "erp", "sensitivity": "internal"},
			{"name": "title", "status": "present", "value": "running shoe", "source": "feed", "sensitivity": "internal"},
		},
	})
	snapID := observed["id"].(string)
	facts, err := f.SnapshotFacts(snapID)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]model.EvidenceStatus{}
	for _, fact := range facts {
		got[fact.Name] = fact.Status
		if fact.Status != model.EvidencePresent && fact.Value != nil {
			t.Fatalf("%s invented a value", fact.Name)
		}
	}
	if got["barcode"] != model.EvidenceFailed || got["specs"] != model.EvidenceAbsent || got["supplier"] != model.EvidenceUnknown || got["title"] != model.EvidencePresent {
		t.Fatalf("states collapsed: %#v", got)
	}

	proposed := post(t, token, srv.URL+"/api/propose", map[string]any{"case_id": caseID})
	proposalID := proposed["id"].(string)
	postAny(t, token, srv.URL+"/api/check", map[string]any{"proposal_id": proposalID})

	fb := post(t, token, srv.URL+"/api/feedback", map[string]any{
		"speaker_id": "owner-1", "words": "Failed barcode and missing specs must stay unanswered",
		"case_id": caseID, "proposal_id": proposalID, "looking_at": map[string]any{"proposal_id": proposalID},
	})
	if fb["outcome"] != "held" && fb["outcome"] != "asked" {
		t.Fatalf("feedback=%#v", fb)
	}
	lessons := get(t, token, srv.URL+"/api/lessons")
	rows, _ := lessons.([]any)
	if len(rows) == 0 {
		// Interpret may ask a clarifying question for ambiguous readings; capture explicitly.
		lesson, err := f.CaptureLesson(domainID, "Failed barcode and missing specs must stay unanswered", "owner", "", map[string]any{"kind": "field", "field": "barcode", "equals": nil}, model.LessonJudgment)
		if err != nil {
			t.Fatal(err)
		}
		rows = []any{map[string]any{"id": lesson.ID, "statement": lesson.Statement, "scope": lesson.Scope}}
	}
	lesson := rows[0].(map[string]any)
	lessonID := lesson["id"].(string)
	statement, _ := lesson["statement"].(string)
	scope, _ := lesson["scope"].(map[string]any)
	if scope == nil {
		scope = map[string]any{"kind": "field", "field": "barcode"}
	}

	_ = post(t, token, srv.URL+"/api/lessons/confirm-understanding", map[string]any{
		"lesson_id": lessonID, "actor_id": "owner-1", "statement": statement, "scope": scope,
	})
	_ = post(t, token, srv.URL+"/api/lessons/classify", map[string]any{
		"lesson_id": lessonID, "actor_id": "owner-1", "kind": "judgment",
	})
	_ = post(t, token, srv.URL+"/api/lessons/prepare-activation", map[string]any{
		"lesson_id": lessonID, "actor_id": "owner-1", "kind": "judgment",
	})
	assessed := post(t, token, srv.URL+"/api/lessons/assess", map[string]any{
		"lesson_id": lessonID,
		"baseline": map[string]any{
			"other-1": []float64{0, 0, 0, 0, 0}, "other-2": []float64{0, 0, 0, 0, 0},
			"other-3": []float64{0, 0, 0, 0, 0}, "other-4": []float64{0, 0, 0, 0, 0},
			"other-5": []float64{0, 0, 0, 0, 0}, "other-6": []float64{0, 0, 0, 0, 0},
		},
		"candidate": map[string]any{
			"other-1": []float64{1, 1, 1, 1, 1}, "other-2": []float64{1, 1, 1, 1, 1},
			"other-3": []float64{1, 1, 1, 1, 1}, "other-4": []float64{1, 1, 1, 1, 1},
			"other-5": []float64{1, 1, 1, 1, 1}, "other-6": []float64{1, 1, 1, 1, 1},
		},
	})
	if assessed["verdict"] == nil {
		t.Fatalf("assess=%#v", assessed)
	}
	_ = post(t, token, srv.URL+"/api/lessons/preview-activation", map[string]any{
		"lesson_id": lessonID, "settled": map[string]any{}, "candidate_runs": map[string]any{},
		"baseline":  map[string]any{"other-1": []float64{0, 0, 0, 0, 0}},
		"candidate": map[string]any{"other-1": []float64{1, 1, 1, 1, 1}},
	})
	activated := post(t, token, srv.URL+"/api/lessons/activate", map[string]any{
		"lesson_id": lessonID, "actor_id": "owner-1",
	})
	if activated["id"] == nil {
		t.Fatalf("activate=%#v", activated)
	}

	inline := post(t, token, srv.URL+"/api/domains/load", map[string]any{
		"skill": "# Catalog\nAnswer from evidence.",
		"domain": map[string]any{
			"id": "inline-catalog", "goal": "Normalize a catalog cluster", "case_definition": "cluster",
			"allowed_answers": []string{"normalize", "cannot_answer"}, "allowed_actions": []string{},
			"authorities":    map[string]any{"owner": []string{"decide", "act", "policy"}},
			"spending_limit": 20, "h_max": 0.1, "expert_time_limit": 10,
			"sources": []map[string]any{{"name": "title"}},
		},
		"people": []map[string]any{{"id": "owner-1", "name": "Owner", "authorities": []string{"owner"}}},
	})
	if inline["domain"].(map[string]any)["id"] != "inline-catalog" {
		t.Fatalf("inline=%#v", inline)
	}
}

func TestAdmitCasesInlineEvidenceAndActivationConflict(t *testing.T) {
	f, srv, token := startAPI(t, "api-v030.db")

	dir := writeDomain(t)
	loaded := post(t, token, srv.URL+"/api/domains/load", map[string]any{
		"path": dir,
		"people": []map[string]any{
			{"id": "owner-1", "name": "Owner", "authorities": []string{"owner", "expert"}},
		},
	})
	domainID := loaded["domain"].(map[string]any)["id"].(string)
	admitted := post(t, token, srv.URL+"/api/cases", map[string]any{
		"domain_id": domainID, "item_id": "cluster-inline",
		"auto_advance": false,
		"evidence": []map[string]any{
			{"name": "title", "status": "present", "value": "running shoe", "source": "feed", "sensitivity": "internal"},
		},
	})
	if admitted["snapshot_id"] == nil || admitted["snapshot_id"] == "" {
		t.Fatalf("inline admit missing snapshot: %#v", admitted)
	}

	lesson, err := f.CaptureLesson(domainID, "Hold incomplete clusters", "owner", "", map[string]any{"kind": "all"}, model.LessonJudgment)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.PrepareActivation(lesson.ID, "owner-1", model.LessonJudgment)
	raw, _ := f.Store.Get("lesson", lesson.ID)
	raw["evidence"] = map[string]any{"verdict": "failed", "configuration_id": loaded["domain"].(map[string]any)["current_configuration_id"]}
	_ = f.Store.Put("lesson", lesson.ID, raw)
	_ = post(t, token, srv.URL+"/api/lessons/preview-activation", map[string]any{
		"lesson_id": lesson.ID, "settled": map[string]any{}, "candidate_runs": map[string]any{},
		"baseline":  map[string]any{"other-1": []float64{1, 1, 1, 1, 1}},
		"candidate": map[string]any{"other-1": []float64{1, 1, 1, 1, 1}},
	})
	code, body := postStatus(t, token, srv.URL+"/api/lessons/activate", map[string]any{"lesson_id": lesson.ID, "actor_id": "owner-1"})
	if code != 409 {
		t.Fatalf("expected 409, got %d %#v", code, body)
	}
	forced := post(t, token, srv.URL+"/api/lessons/activate", map[string]any{"lesson_id": lesson.ID, "actor_id": "owner-1", "force": true})
	if forced["id"] == nil {
		t.Fatalf("force activate=%#v", forced)
	}

	fb := post(t, token, srv.URL+"/api/feedback", map[string]any{
		"speaker_id": "owner-1", "words": "Always keep failed barcodes unanswered",
		"domain_id": domainID,
	})
	if fb["outcome_reason"] == "no domain context for a lesson" {
		t.Fatalf("domain feedback=%#v", fb)
	}

	asked := post(t, token, srv.URL+"/api/feedback", map[string]any{
		"speaker_id": "owner-1", "words": "Merge the cluster or split the cluster",
		"domain_id": domainID, "case_id": admitted["id"],
	})
	if asked["outcome"] != "asked" {
		t.Fatalf("expected asked, got %#v", asked)
	}
	looking, _ := asked["looking_at"].(map[string]any)
	qid, _ := looking["question_id"].(string)
	if qid == "" {
		t.Fatalf("missing question id: %#v", asked)
	}
	answered := post(t, token, srv.URL+"/api/questions/"+qid+"/answer", map[string]any{"actor_id": "owner-1", "choice": 1})
	if answered["outcome"] != "held" {
		t.Fatalf("answer=%#v", answered)
	}

	status := get(t, token, srv.URL+"/api/status").(map[string]any)
	if status["token_usage"] == nil {
		t.Fatalf("status missing token_usage: %#v", status)
	}
	metrics := get(t, token, srv.URL+"/api/metrics").(map[string]any)
	if metrics["token_usage"] == nil {
		t.Fatalf("metrics missing token_usage: %#v", metrics)
	}
}

func TestHTTPNestedScopeAndHonestLessonIDs(t *testing.T) {
	f, srv, token := startAPI(t, "api-nested.db")

	dir := writeDomain(t)
	loaded := post(t, token, srv.URL+"/api/domains/load", map[string]any{
		"path": dir,
		"people": []map[string]any{
			{"id": "owner-1", "name": "Owner", "authorities": []string{"owner", "expert"}},
		},
	})
	domainID := loaded["domain"].(map[string]any)["id"].(string)
	configID := loaded["domain"].(map[string]any)["current_configuration_id"].(string)

	matched, err := f.CaptureLesson(domainID, "Empty brands stay unanswered", "owner", "", map[string]any{"kind": "condition", "field": "brands", "when": "empty"}, model.LessonJudgment)
	if err != nil {
		t.Fatal(err)
	}
	matched.State = model.LessonActive
	_ = f.Store.Put("lesson", matched.ID, matched)
	skipped, err := f.CaptureLesson(domainID, "Only unmatched titles", "owner", "", map[string]any{"kind": "field_equals", "field": "title", "equals": "never"}, model.LessonJudgment)
	if err != nil {
		t.Fatal(err)
	}
	skipped.State = model.LessonActive
	_ = f.Store.Put("lesson", skipped.ID, skipped)
	cfg, _ := f.Store.Get("configuration", configID)
	cfg["active_lesson_ids"] = []any{matched.ID, skipped.ID}
	_ = f.Store.Put("configuration", configID, cfg)

	admitted := post(t, token, srv.URL+"/api/cases", map[string]any{
		"domain_id": domainID, "item_id": "cluster-nested", "auto_advance": false,
		"input": map[string]any{"sku": "A1"},
		"evidence": []map[string]any{
			{"name": "barcode", "status": "present", "value": "123", "source": "scanner", "sensitivity": "internal"},
			{"name": "product_record", "status": "present", "value": map[string]any{"brands": "", "title": "oat milk"}, "source": "feed", "sensitivity": "internal"},
		},
	})
	proposed := post(t, token, srv.URL+"/api/propose", map[string]any{"case_id": admitted["id"]})
	ids, _ := proposed["lesson_ids"].([]any)
	if len(ids) != 1 || fmt.Sprint(ids[0]) != matched.ID {
		t.Fatalf("honest lesson_ids=%#v want [%s]", proposed["lesson_ids"], matched.ID)
	}

	other := post(t, token, srv.URL+"/api/cases", map[string]any{
		"domain_id": domainID, "item_id": "cluster-full", "auto_advance": false,
		"evidence": []map[string]any{
			{"name": "barcode", "status": "present", "value": "123", "source": "scanner", "sensitivity": "internal"},
			{"name": "product_record", "status": "present", "value": map[string]any{"brands": "Acme", "title": "oat milk"}, "source": "feed", "sensitivity": "internal"},
		},
	})
	none := post(t, token, srv.URL+"/api/propose", map[string]any{"case_id": other["id"]})
	empty, _ := none["lesson_ids"].([]any)
	if none["lesson_ids"] == nil || len(empty) != 0 {
		t.Fatalf("expected empty lesson_ids, got %#v", none["lesson_ids"])
	}
}

func TestHTTPNonRegressionActivationAndBlocks(t *testing.T) {
	f, srv, token := startAPI(t, "api-v040.db")
	judge := &assessJudge{verdict: "supports"}
	f.Roles.Judge = judge

	dir := writeDomain(t)
	loaded := post(t, token, srv.URL+"/api/domains/load", map[string]any{
		"path": dir,
		"people": []map[string]any{
			{"id": "owner-1", "name": "Owner", "authorities": []string{"owner", "expert"}},
		},
	})
	domainID := loaded["domain"].(map[string]any)["id"].(string)
	configID := loaded["domain"].(map[string]any)["current_configuration_id"]

	origin := settleHTTPCase(t, token, srv.URL, domainID, "cluster-origin")
	held := []string{
		settleHTTPCase(t, token, srv.URL, domainID, "cluster-h1"),
		settleHTTPCase(t, token, srv.URL, domainID, "cluster-h2"),
		settleHTTPCase(t, token, srv.URL, domainID, "cluster-h3"),
	}

	lesson, err := f.CaptureLesson(domainID, "Keep normalized clusters normalized", "owner", "", map[string]any{"kind": "all"}, model.LessonJudgment)
	if err != nil {
		t.Fatal(err)
	}
	lesson.Effect = map[string]any{"answer": "normalize"}
	lesson.OriginCaseID = origin
	_ = f.Store.Put("lesson", lesson.ID, lesson)
	_ = post(t, token, srv.URL+"/api/lessons/prepare-activation", map[string]any{
		"lesson_id": lesson.ID, "actor_id": "owner-1", "kind": "judgment",
	})
	assessed := post(t, token, srv.URL+"/api/lessons/assess", map[string]any{
		"lesson_id": lesson.ID, "held_out": true,
	})
	if assessed["verdict"] != "passed_no_regressions" {
		t.Fatalf("non-regression assess=%#v held=%v", assessed, held)
	}
	_ = post(t, token, srv.URL+"/api/lessons/preview-activation", map[string]any{
		"lesson_id": lesson.ID, "settled": map[string]any{}, "candidate_runs": map[string]any{},
		"baseline":  map[string]any{held[0]: []float64{1, 1, 1, 1, 1}},
		"candidate": map[string]any{held[0]: []float64{1, 1, 1, 1, 1}},
	})
	activated := post(t, token, srv.URL+"/api/lessons/activate", map[string]any{"lesson_id": lesson.ID, "actor_id": "owner-1"})
	if activated["id"] == nil {
		t.Fatalf("clean activation=%#v", activated)
	}
	if _, err := f.PauseLesson(lesson.ID, "owner-1"); err != nil {
		t.Fatal(err)
	}

	regress, _ := f.CaptureLesson(domainID, "Flip normalized clusters", "owner", "", map[string]any{"kind": "all"}, model.LessonJudgment)
	regress.Effect = map[string]any{"answer": "split"}
	regress.OriginCaseID = origin
	_ = f.Store.Put("lesson", regress.ID, regress)
	_ = post(t, token, srv.URL+"/api/lessons/prepare-activation", map[string]any{
		"lesson_id": regress.ID, "actor_id": "owner-1", "kind": "judgment",
	})
	failed := post(t, token, srv.URL+"/api/lessons/assess", map[string]any{"lesson_id": regress.ID, "held_out": true})
	if failed["verdict"] != "failed" {
		t.Fatalf("regression assess=%#v", failed)
	}
	_ = post(t, token, srv.URL+"/api/lessons/preview-activation", map[string]any{
		"lesson_id": regress.ID, "settled": map[string]any{}, "candidate_runs": map[string]any{},
		"baseline":  map[string]any{held[0]: []float64{1, 1, 1, 1, 1}},
		"candidate": map[string]any{held[0]: []float64{1, 1, 1, 1, 1}},
	})
	code, body := postStatus(t, token, srv.URL+"/api/lessons/activate", map[string]any{"lesson_id": regress.ID, "actor_id": "owner-1"})
	if code != 409 {
		t.Fatalf("regression activate=%d %#v", code, body)
	}
	if _, err := f.WithdrawLesson(regress.ID, "owner-1"); err != nil {
		t.Fatal(err)
	}

	rejectLesson, _ := f.CaptureLesson(domainID, "Rejected guardrail", "owner", "", map[string]any{"kind": "all"}, model.LessonJudgment)
	rejectLesson.Effect = map[string]any{"answer": "normalize"}
	rejectLesson.OriginCaseID = origin
	_ = f.Store.Put("lesson", rejectLesson.ID, rejectLesson)
	_ = post(t, token, srv.URL+"/api/lessons/prepare-activation", map[string]any{
		"lesson_id": rejectLesson.ID, "actor_id": "owner-1", "kind": "judgment",
	})
	judge.verdict = "reject"
	rejected := post(t, token, srv.URL+"/api/lessons/assess", map[string]any{"lesson_id": rejectLesson.ID, "held_out": true})
	if rejected["verdict"] == "passed_no_regressions" {
		t.Fatalf("reject judge still passed: %#v", rejected)
	}
	_ = post(t, token, srv.URL+"/api/lessons/preview-activation", map[string]any{
		"lesson_id": rejectLesson.ID, "settled": map[string]any{}, "candidate_runs": map[string]any{},
		"baseline":  map[string]any{held[0]: []float64{1, 1, 1, 1, 1}},
		"candidate": map[string]any{held[0]: []float64{1, 1, 1, 1, 1}},
	})
	code, body = postStatus(t, token, srv.URL+"/api/lessons/activate", map[string]any{"lesson_id": rejectLesson.ID, "actor_id": "owner-1"})
	if code != 409 {
		t.Fatalf("reject activate=%d %#v", code, body)
	}

	judge.verdict = "needs_revision"
	revise, _ := f.CaptureLesson(domainID, "Needs revision guardrail", "owner", "", map[string]any{"kind": "all"}, model.LessonJudgment)
	revise.Effect = map[string]any{"answer": "normalize"}
	revise.OriginCaseID = origin
	_ = f.Store.Put("lesson", revise.ID, revise)
	_ = post(t, token, srv.URL+"/api/lessons/prepare-activation", map[string]any{
		"lesson_id": revise.ID, "actor_id": "owner-1", "kind": "judgment",
	})
	_ = post(t, token, srv.URL+"/api/lessons/assess", map[string]any{"lesson_id": revise.ID, "held_out": true})
	_ = post(t, token, srv.URL+"/api/lessons/preview-activation", map[string]any{
		"lesson_id": revise.ID, "settled": map[string]any{}, "candidate_runs": map[string]any{},
		"baseline":  map[string]any{held[0]: []float64{1, 1, 1, 1, 1}},
		"candidate": map[string]any{held[0]: []float64{1, 1, 1, 1, 1}},
	})
	code, body = postStatus(t, token, srv.URL+"/api/lessons/activate", map[string]any{"lesson_id": revise.ID, "actor_id": "owner-1"})
	if code != 409 {
		t.Fatalf("needs_revision activate=%d %#v", code, body)
	}

	cold, _ := f.CaptureLesson(domainID, "Cold start lesson", "owner", "", map[string]any{"kind": "all"}, model.LessonJudgment)
	cold.OriginCaseID = origin
	cold.Evidence = map[string]any{"configuration_id": configID}
	_ = f.Store.Put("lesson", cold.ID, cold)
	_ = post(t, token, srv.URL+"/api/lessons/prepare-activation", map[string]any{
		"lesson_id": cold.ID, "actor_id": "owner-1", "kind": "judgment",
	})
	judge.verdict = "supports"
	coldAssess := post(t, token, srv.URL+"/api/lessons/assess", map[string]any{
		"lesson_id": cold.ID, "held_out": true, "held_out_case_ids": []string{"case_missing"},
	})
	if coldAssess["verdict"] != "inconclusive" {
		t.Fatalf("cold start=%#v", coldAssess)
	}
	_ = post(t, token, srv.URL+"/api/lessons/preview-activation", map[string]any{
		"lesson_id": cold.ID, "settled": map[string]any{}, "candidate_runs": map[string]any{},
		"baseline":  map[string]any{"other-1": []float64{1, 1, 1, 1, 1}},
		"candidate": map[string]any{"other-1": []float64{1, 1, 1, 1, 1}},
	})
	code, body = postStatus(t, token, srv.URL+"/api/lessons/activate", map[string]any{"lesson_id": cold.ID, "actor_id": "owner-1"})
	if code != 409 {
		t.Fatalf("cold start activate=%d %#v", code, body)
	}

	proposed := post(t, token, srv.URL+"/api/cases", map[string]any{
		"domain_id": domainID, "item_id": "cluster-proposed", "auto_advance": false,
		"evidence": []map[string]any{
			{"name": "barcode", "status": "present", "value": "123", "source": "scanner", "sensitivity": "internal"},
			{"name": "title", "status": "present", "value": "oat milk", "source": "feed", "sensitivity": "internal"},
		},
	})
	proposedID := proposed["id"].(string)
	proposedProp := post(t, token, srv.URL+"/api/propose", map[string]any{"case_id": proposedID})
	_ = postAny(t, token, srv.URL+"/api/check", map[string]any{"proposal_id": proposedProp["id"]})
	explicitLesson, _ := f.CaptureLesson(domainID, "Explicit held-out guardrail", "owner", "", map[string]any{"kind": "all"}, model.LessonJudgment)
	explicitLesson.Effect = map[string]any{"answer": "normalize"}
	explicitLesson.OriginCaseID = origin
	_ = f.Store.Put("lesson", explicitLesson.ID, explicitLesson)
	_ = post(t, token, srv.URL+"/api/lessons/prepare-activation", map[string]any{
		"lesson_id": explicitLesson.ID, "actor_id": "owner-1", "kind": "judgment",
	})
	explicit := post(t, token, srv.URL+"/api/lessons/assess", map[string]any{
		"lesson_id": explicitLesson.ID, "held_out_case_ids": []string{proposedID}, "include_proposed": true,
	})
	if explicit["verdict"] != "passed_no_regressions" {
		t.Fatalf("explicit proposed held-out=%#v", explicit)
	}
}

func settleHTTPCase(t *testing.T, token, base, domainID, itemID string) string {
	t.Helper()
	admitted := post(t, token, base+"/api/cases", map[string]any{
		"domain_id": domainID, "item_id": itemID, "auto_advance": false,
		"evidence": []map[string]any{
			{"name": "barcode", "status": "present", "value": "123", "source": "scanner", "sensitivity": "internal"},
			{"name": "title", "status": "present", "value": "oat milk", "source": "feed", "sensitivity": "internal"},
		},
	})
	caseID := admitted["id"].(string)
	proposed := post(t, token, base+"/api/propose", map[string]any{"case_id": caseID})
	_ = postAny(t, token, base+"/api/check", map[string]any{"proposal_id": proposed["id"]})
	_ = post(t, token, base+"/api/decide", map[string]any{
		"proposal_id": proposed["id"], "actor_id": "owner-1", "verdict": "accept", "comment": "ok",
	})
	return caseID
}

type assessJudge struct{ verdict string }

func (j *assessJudge) Name() string { return "judge-live" }

func (j *assessJudge) Complete(_ context.Context, req providers.Request) (providers.Response, error) {
	if req.Purpose == "assess" {
		parsed := map[string]any{"verdict": j.verdict, "notes": "scripted"}
		return providers.Response{Text: fmt.Sprint(parsed), Parsed: parsed}, nil
	}
	parsed := map[string]any{"answer": "normalize", "reasons": []any{"scripted"}, "doubt": 0.1, "cited_evidence": []any{}}
	return providers.Response{Text: fmt.Sprint(parsed), Parsed: parsed}, nil
}

func startAPI(t *testing.T, dbName string) (*engine.Factory, *httptest.Server, string) {
	t.Helper()
	f, err := engine.Open(filepath.Join(t.TempDir(), dbName), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	token, _, err := f.BootstrapAuth()
	if err != nil {
		t.Fatal(err)
	}
	if token == "" {
		t.Fatal("expected bootstrap token")
	}
	srv := httptest.NewServer(api.New(f, nil).Handler())
	t.Cleanup(srv.Close)
	return f, srv, token
}

func postStatus(t *testing.T, token, url string, body map[string]any) (int, map[string]any) {
	t.Helper()
	raw, _ := json.Marshal(body)
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func writeDomain(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	mustWrite(t, filepath.Join(dir, "domain.yaml"), `id: catalog-cleanup
version: "1"
goal: Decide how to clean a retail catalog cluster
case_definition: cluster
allowed_answers: [normalize, merge, split, cannot_answer]
allowed_actions: []
authorities:
  expert: [decide, act]
  owner: [decide, act, policy]
risk: medium
spending_limit: 50
h_max: 0.1
expert_time_limit: 20
cannot_answer_score: 0
person_must_decide_score: 1
sources:
  - name: barcode
  - name: specs
  - name: supplier
  - name: title
checks:
  - name: format
  - name: allowed
  - name: citations
`)
	mustWrite(t, filepath.Join(dir, "SKILL.md"), "# Catalog cleanup\nIf barcode failed or specs are missing, answer cannot_answer.\n")
	mustWrite(t, filepath.Join(dir, "schema.json"), `{"type":"object"}`)
	mustWrite(t, filepath.Join(dir, "policies.yaml"), `h_max: 0.1
offline_rules:
  - when: missing
    field: barcode
    answer: cannot_answer
  - when: default
    answer: normalize
`)
	return dir
}

func mustWrite(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func post(t *testing.T, token, url string, body map[string]any) map[string]any {
	t.Helper()
	code, out := postStatus(t, token, url, body)
	if code >= 300 {
		t.Fatalf("%s -> %d %#v", url, code, out)
	}
	return out
}

func postAny(t *testing.T, token, url string, body map[string]any) any {
	t.Helper()
	raw, _ := json.Marshal(body)
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode >= 300 {
		t.Fatalf("%s -> %d %#v", url, resp.StatusCode, out)
	}
	return out
}

func get(t *testing.T, token, url string) any {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out
}
