package api_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func TestPastAnswerRoutes(t *testing.T) {
	f, srv, token := startAPI(t, "answers.db")
	domain := map[string]any{"id": "parcels", "version": "1.0.0", "goal": "Sort parcels", "case_definition": "parcel", "allowed_answers": []string{"big", "small"},
		"skill": "Sort by size.", "risk": "low", "h_max": 0.05, "spending_limit": 5, "expert_time_limit": 40, "authorities": map[string]any{"owner": []string{"decide", "policy"}}}
	if code, body := postStatus(t, token, srv.URL+"/api/domains/load", map[string]any{"domain": domain}); code != http.StatusOK {
		t.Fatalf("load %d %s", code, fmt.Sprint(body))
	}
	design := map[string]any{"domain_id": "parcels", "practice": []map[string]any{{"id": "past-1", "expected": "small"}, {"id": "past-2", "expected": "big"}},
		"checks": []model.AnswerCheck{{CaseID: "past-1", Recorded: "big", Suggested: "small", Answer: "small", Status: model.AnswerCorrected}}}
	if err := f.Store.Put("swarm_design", "parcels", design); err != nil {
		t.Fatal(err)
	}
	if err := f.RegisterPerson(model.Person{ID: "expert-1", Name: "Expert", Authorities: []string{"expert"}}); err != nil {
		t.Fatal(err)
	}
	expert, err := f.IssueToken("expert-1")
	if err != nil {
		t.Fatal(err)
	}
	path, undo := srv.URL+"/api/domains/parcels/past-answers", map[string]any{"case_id": "past-1", "choice": "restore"}
	if code, _ := postStatus(t, "", path, undo); code != http.StatusUnauthorized {
		t.Fatalf("unsigned got %d", code)
	}
	if code, _ := postStatus(t, expert, path, undo); code != http.StatusForbidden {
		t.Fatalf("an expert got %d", code)
	}
	for _, bad := range []map[string]any{{"case_id": "past-9", "choice": "restore"}, {"case_id": "past-1", "choice": "drop"}, {"case_id": "past-1", "choice": "set", "answer": "huge"}} {
		if code, body := postStatus(t, token, path, bad); code < 400 || code >= 500 {
			t.Fatalf("%v: %d %s", bad, code, fmt.Sprint(body))
		}
	}
	code, body := postStatus(t, token, path, undo)
	if code != http.StatusOK || !strings.Contains(fmt.Sprint(body), "settled") {
		t.Fatalf("undo %d %s", code, fmt.Sprint(body))
	}
	checks, err := f.PastAnswers("parcels")
	if err != nil || len(checks) != 1 || checks[0].Answer != "big" || checks[0].DecidedBy == "" {
		t.Fatalf("%+v err %v", checks, err)
	}
}
