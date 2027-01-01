package api_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func TestHTTPCorrectionRecordsHumanAnswerAndEnforcesRole(t *testing.T) {
	f, srv, token := startAPI(t, "wave3-correct.db")
	dir := writeDomain(t)
	_ = post(t, token, srv.URL+"/api/domains/load", map[string]any{
		"path": dir,
		"people": []map[string]any{
			{"id": "owner-1", "name": "Owner", "authorities": []string{"owner", "expert"}},
			{"id": "clerk-1", "name": "Clerk", "authorities": []string{"clerk"}},
		},
	})
	if err := f.RegisterPerson(model.Person{ID: "clerk-1", Name: "Clerk", Authorities: []string{"clerk"}}); err != nil {
		t.Fatal(err)
	}
	clerkToken, err := f.IssueToken("clerk-1")
	if err != nil {
		t.Fatal(err)
	}

	admitted := post(t, token, srv.URL+"/api/admit", map[string]any{
		"domain_id": "catalog-cleanup", "item_id": "cluster-correct", "auto_advance": false,
		"evidence": []map[string]any{
			{"name": "barcode", "status": "present", "value": "123", "source": "scanner", "sensitivity": "internal"},
			{"name": "title", "status": "present", "value": "oat milk", "source": "feed", "sensitivity": "internal"},
		},
	})
	caseID := admitted["id"].(string)
	proposed := post(t, token, srv.URL+"/api/propose", map[string]any{"case_id": caseID})
	if fmt.Sprint(proposed["answer"]) != "normalize" {
		t.Fatalf("model answer=%v", proposed["answer"])
	}
	_ = postAny(t, token, srv.URL+"/api/check", map[string]any{"proposal_id": proposed["id"]})
	_ = post(t, token, srv.URL+"/api/decide", map[string]any{
		"proposal_id": proposed["id"], "verdict": "accept", "comment": "ok",
	})

	code, _ := postStatus(t, "", srv.URL+"/api/feedback", map[string]any{
		"words": "This cluster should be split", "case_id": caseID, "proposal_id": proposed["id"], "correction": "split",
	})
	if code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated correction -> %d", code)
	}

	held := post(t, clerkToken, srv.URL+"/api/feedback", map[string]any{
		"words": "This cluster should be split", "case_id": caseID, "proposal_id": proposed["id"], "correction": "split",
	})
	if held["outcome"] == "applied" {
		t.Fatalf("clerk correction was applied: %#v", held)
	}
	got, _ := f.Store.Get("case", caseID)
	dec, _ := f.Store.Get("decision", fmt.Sprint(got["decision_id"]))
	if fmt.Sprint(dec["confirmed_answer"]) != "normalize" {
		t.Fatalf("clerk changed the accepted answer: %#v", dec)
	}

	fb := post(t, token, srv.URL+"/api/feedback", map[string]any{
		"words": "This cluster should be split", "case_id": caseID, "proposal_id": proposed["id"], "correction": "split",
	})
	if fb["outcome"] != "applied" {
		t.Fatalf("authorized correction=%#v", fb)
	}
	got, _ = f.Store.Get("case", caseID)
	decID := fmt.Sprint(got["decision_id"])
	dec, _ = f.Store.Get("decision", decID)
	if fmt.Sprint(dec["confirmed_answer"]) != "split" {
		t.Fatalf("HTTP correction accepted answer=%v want split", dec["confirmed_answer"])
	}
	if fmt.Sprint(dec["actor_id"]) != "owner-1" {
		t.Fatalf("correction actor=%v", dec["actor_id"])
	}
}

func TestHTTPDecideRejectsUnknownVerdict(t *testing.T) {
	_, srv, token := startAPI(t, "wave3-verdict.db")
	dir := writeDomain(t)
	_ = post(t, token, srv.URL+"/api/domains/load", map[string]any{
		"path": dir,
		"people": []map[string]any{
			{"id": "owner-1", "name": "Owner", "authorities": []string{"owner", "expert"}},
		},
	})
	admitted := post(t, token, srv.URL+"/api/admit", map[string]any{
		"domain_id": "catalog-cleanup", "item_id": "cluster-verdict", "auto_advance": false,
		"evidence": []map[string]any{
			{"name": "title", "status": "present", "value": "oat milk", "source": "feed", "sensitivity": "internal"},
		},
	})
	proposed := post(t, token, srv.URL+"/api/propose", map[string]any{"case_id": admitted["id"]})
	_ = postAny(t, token, srv.URL+"/api/check", map[string]any{"proposal_id": proposed["id"]})
	code, body := postStatus(t, token, srv.URL+"/api/decide", map[string]any{
		"proposal_id": proposed["id"], "verdict": "banana", "comment": "nope",
	})
	if code < 400 {
		t.Fatalf("banana verdict accepted: %d %#v", code, body)
	}
}
