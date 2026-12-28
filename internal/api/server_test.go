package api_test

import (
	"bytes"
	"encoding/json"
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
	f, err := engine.Open(filepath.Join(t.TempDir(), "api.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	srv := httptest.NewServer(api.New(f, nil).Handler())
	t.Cleanup(srv.Close)

	dir := writeDomain(t)
	loaded := post(t, srv.URL+"/api/domains/load", map[string]any{
		"path": dir,
		"people": []map[string]any{
			{"id": "owner-1", "name": "Owner", "authorities": []string{"owner", "expert"}},
		},
	})
	domain := loaded["domain"].(map[string]any)
	domainID := domain["id"].(string)

	admitted := post(t, srv.URL+"/api/admit", map[string]any{"domain_id": domainID, "item_id": "cluster-1"})
	caseID := admitted["id"].(string)

	observed := post(t, srv.URL+"/api/observe", map[string]any{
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

	proposed := post(t, srv.URL+"/api/propose", map[string]any{"case_id": caseID})
	proposalID := proposed["id"].(string)
	postAny(t, srv.URL+"/api/check", map[string]any{"proposal_id": proposalID})

	fb := post(t, srv.URL+"/api/feedback", map[string]any{
		"speaker_id": "owner-1", "words": "Failed barcode and missing specs must stay unanswered",
		"case_id": caseID, "proposal_id": proposalID, "looking_at": map[string]any{"proposal_id": proposalID},
	})
	if fb["outcome"] != "held" && fb["outcome"] != "asked" {
		t.Fatalf("feedback=%#v", fb)
	}
	lessons := get(t, srv.URL+"/api/lessons")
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

	_ = post(t, srv.URL+"/api/lessons/confirm-understanding", map[string]any{
		"lesson_id": lessonID, "actor_id": "owner-1", "statement": statement, "scope": scope,
	})
	_ = post(t, srv.URL+"/api/lessons/classify", map[string]any{
		"lesson_id": lessonID, "actor_id": "owner-1", "kind": "judgment",
	})
	_ = post(t, srv.URL+"/api/lessons/prepare-activation", map[string]any{
		"lesson_id": lessonID, "actor_id": "owner-1", "kind": "judgment",
	})
	assessed := post(t, srv.URL+"/api/lessons/assess", map[string]any{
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
	_ = post(t, srv.URL+"/api/lessons/preview-activation", map[string]any{
		"lesson_id": lessonID, "settled": map[string]any{}, "candidate_runs": map[string]any{},
		"baseline":  map[string]any{"other-1": []float64{0, 0, 0, 0, 0}},
		"candidate": map[string]any{"other-1": []float64{1, 1, 1, 1, 1}},
	})
	activated := post(t, srv.URL+"/api/lessons/activate", map[string]any{
		"lesson_id": lessonID, "actor_id": "owner-1",
	})
	if activated["id"] == nil {
		t.Fatalf("activate=%#v", activated)
	}

	inline := post(t, srv.URL+"/api/domains/load", map[string]any{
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
	f, err := engine.Open(filepath.Join(t.TempDir(), "api-v030.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	srv := httptest.NewServer(api.New(f, nil).Handler())
	t.Cleanup(srv.Close)

	dir := writeDomain(t)
	loaded := post(t, srv.URL+"/api/domains/load", map[string]any{
		"path": dir,
		"people": []map[string]any{
			{"id": "owner-1", "name": "Owner", "authorities": []string{"owner", "expert"}},
		},
	})
	domainID := loaded["domain"].(map[string]any)["id"].(string)
	admitted := post(t, srv.URL+"/api/cases", map[string]any{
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
	_ = post(t, srv.URL+"/api/lessons/preview-activation", map[string]any{
		"lesson_id": lesson.ID, "settled": map[string]any{}, "candidate_runs": map[string]any{},
		"baseline":  map[string]any{"other-1": []float64{1, 1, 1, 1, 1}},
		"candidate": map[string]any{"other-1": []float64{1, 1, 1, 1, 1}},
	})
	code, body := postStatus(t, srv.URL+"/api/lessons/activate", map[string]any{"lesson_id": lesson.ID, "actor_id": "owner-1"})
	if code != 409 {
		t.Fatalf("expected 409, got %d %#v", code, body)
	}
	forced := post(t, srv.URL+"/api/lessons/activate", map[string]any{"lesson_id": lesson.ID, "actor_id": "owner-1", "force": true})
	if forced["id"] == nil {
		t.Fatalf("force activate=%#v", forced)
	}

	fb := post(t, srv.URL+"/api/feedback", map[string]any{
		"speaker_id": "owner-1", "words": "Always keep failed barcodes unanswered",
		"domain_id": domainID,
	})
	if fb["outcome_reason"] == "no domain context for a lesson" {
		t.Fatalf("domain feedback=%#v", fb)
	}

	asked := post(t, srv.URL+"/api/feedback", map[string]any{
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
	answered := post(t, srv.URL+"/api/questions/"+qid+"/answer", map[string]any{"actor_id": "owner-1", "choice": 1})
	if answered["outcome"] != "held" {
		t.Fatalf("answer=%#v", answered)
	}

	status := get(t, srv.URL+"/api/status").(map[string]any)
	if status["token_usage"] == nil {
		t.Fatalf("status missing token_usage: %#v", status)
	}
	metrics := get(t, srv.URL+"/api/metrics").(map[string]any)
	if metrics["token_usage"] == nil {
		t.Fatalf("metrics missing token_usage: %#v", metrics)
	}
}

func postStatus(t *testing.T, url string, body map[string]any) (int, map[string]any) {
	t.Helper()
	raw, _ := json.Marshal(body)
	resp, err := http.Post(url, "application/json", bytes.NewReader(raw))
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

func post(t *testing.T, url string, body map[string]any) map[string]any {
	t.Helper()
	raw, _ := json.Marshal(body)
	resp, err := http.Post(url, "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode >= 300 {
		t.Fatalf("%s -> %d %#v", url, resp.StatusCode, out)
	}
	return out
}

func postAny(t *testing.T, url string, body map[string]any) any {
	t.Helper()
	raw, _ := json.Marshal(body)
	resp, err := http.Post(url, "application/json", bytes.NewReader(raw))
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

func get(t *testing.T, url string) any {
	t.Helper()
	resp, err := http.Get(url)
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
