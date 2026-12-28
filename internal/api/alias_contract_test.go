package api_test

import (
	"encoding/json"
	"net/http"
	"reflect"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func TestDocumentedHTTPAliasesShareContracts(t *testing.T) {
	f, srv, token := startAPI(t, "aliases.db")
	dir := writeDomain(t)
	loaded := post(t, token, srv.URL+"/api/domains/load", map[string]any{
		"path": dir,
		"people": []map[string]any{
			{"id": "owner-1", "name": "Owner", "authorities": []string{"owner", "expert"}},
		},
	})
	domainID := loaded["domain"].(map[string]any)["id"].(string)

	t.Run("admit and cases post open the same case shape", func(t *testing.T) {
		admit := post(t, token, srv.URL+"/api/admit", map[string]any{
			"domain_id": domainID, "item_id": "alias-admit", "auto_advance": false,
		})
		viaCases := post(t, token, srv.URL+"/api/cases", map[string]any{
			"domain_id": domainID, "item_id": "alias-cases", "auto_advance": false,
		})
		viaV1 := post(t, token, srv.URL+"/api/v1/cases", map[string]any{
			"domain_id": domainID, "item_id": "alias-v1-cases", "auto_advance": false,
		})
		for _, row := range []map[string]any{admit, viaCases, viaV1} {
			if row["id"] == nil || row["domain_id"] != domainID {
				t.Fatalf("admit alias case=%#v", row)
			}
		}
		if admit["kind"] != viaCases["kind"] || viaCases["kind"] != viaV1["kind"] {
			t.Fatalf("kind mismatch admit=%v cases=%v v1=%v", admit["kind"], viaCases["kind"], viaV1["kind"])
		}
	})

	t.Run("status and metrics return the same authenticated payload", func(t *testing.T) {
		status := get(t, token, srv.URL+"/api/status")
		metrics := get(t, token, srv.URL+"/api/metrics")
		v1 := get(t, token, srv.URL+"/api/v1/status")
		if !reflect.DeepEqual(status, metrics) {
			t.Fatalf("status=%#v metrics=%#v", status, metrics)
		}
		if !reflect.DeepEqual(status, v1) {
			t.Fatalf("status=%#v v1=%#v", status, v1)
		}
	})

	t.Run("actions and deliveries list the same records", func(t *testing.T) {
		actions := get(t, token, srv.URL+"/api/actions")
		deliveries := get(t, token, srv.URL+"/api/deliveries")
		v1 := get(t, token, srv.URL+"/api/v1/deliveries")
		if !reflect.DeepEqual(actions, deliveries) {
			t.Fatalf("actions=%#v deliveries=%#v", actions, deliveries)
		}
		if !reflect.DeepEqual(actions, v1) {
			t.Fatalf("actions=%#v v1 deliveries=%#v", actions, v1)
		}
	})

	t.Run("define and domains load are related but not interchangeable", func(t *testing.T) {
		code, body := postStatus(t, token, srv.URL+"/api/define", map[string]any{"path": dir})
		if code < 300 {
			t.Fatalf("define must not accept a folder path: %d %#v", code, body)
		}
		defined := post(t, token, srv.URL+"/api/define", map[string]any{
			"DomainID": "alias-define", "Goal": "Decide catalog cleanup", "CaseDefinition": "cluster",
			"AllowedAnswers": []string{"normalize", "merge", "split", "cannot_answer"},
			"SpendingLimit":  50, "HMax": 0.1, "ExpertTimeLimit": 20,
			"Authorities": map[string]any{"owner": []string{"decide", "act", "policy"}},
			"People":      []map[string]any{{"id": "owner-1", "name": "Owner", "authorities": []string{"owner"}}},
			"Skill":       "# Catalog cleanup\nIf barcode failed, answer cannot_answer.\n",
		})
		if defined["domain"].(map[string]any)["id"] != "alias-define" {
			t.Fatalf("define=%#v", defined)
		}
		inline := post(t, token, srv.URL+"/api/v1/domains/load", map[string]any{
			"domain": map[string]any{
				"id": "alias-load-inline", "goal": "Decide catalog cleanup", "case_definition": "cluster",
				"allowed_answers": []string{"normalize", "merge", "split", "cannot_answer"},
				"allowed_actions": []string{}, "authorities": map[string]any{"owner": []string{"decide"}},
				"spending_limit": 50, "h_max": 0.1, "expert_time_limit": 20,
			},
			"skill":  "# Catalog cleanup\nIf barcode failed, answer cannot_answer.\n",
			"people": []map[string]any{{"id": "owner-1", "name": "Owner", "authorities": []string{"owner"}}},
		})
		if inline["domain"].(map[string]any)["id"] != "alias-load-inline" {
			t.Fatalf("inline load=%#v", inline)
		}
	})

	t.Run("feedback and corrections both apply an authorized correction", func(t *testing.T) {
		admit := func(item string) (string, string) {
			admitted := post(t, token, srv.URL+"/api/admit", map[string]any{
				"domain_id": domainID, "item_id": item, "auto_advance": false,
				"evidence": []map[string]any{
					{"name": "title", "status": "present", "value": "shoe", "source": "feed", "sensitivity": "internal"},
				},
			})
			caseID := admitted["id"].(string)
			proposed := post(t, token, srv.URL+"/api/propose", map[string]any{"case_id": caseID})
			proposalID := proposed["id"].(string)
			postAny(t, token, srv.URL+"/api/check", map[string]any{"proposal_id": proposalID})
			return caseID, proposalID
		}

		caseA, propA := admit("alias-feedback")
		fb := post(t, token, srv.URL+"/api/feedback", map[string]any{
			"words": "These listings are different products", "case_id": caseA, "proposal_id": propA,
			"correction": "split",
		})
		if fb["id"] == nil {
			t.Fatalf("feedback correction=%#v", fb)
		}

		code, body := postStatus(t, token, srv.URL+"/api/corrections", map[string]any{
			"case_id": caseA, "proposal_id": propA, "words": "missing correction",
		})
		if code < 300 {
			t.Fatalf("corrections without correction should refuse: %d %#v", code, body)
		}

		caseB, propB := admit("alias-corrections")
		corr := post(t, token, srv.URL+"/api/v1/corrections", map[string]any{
			"case_id": caseB, "proposal_id": propB, "correction": "split",
			"words": "These listings are different products",
		})
		if corr["id"] == nil {
			t.Fatalf("corrections=%#v", corr)
		}
	})

	t.Run("feedback confirm and lessons confirm-understanding share a handler", func(t *testing.T) {
		capture := func(statement string) model.Lesson {
			lesson, err := f.CaptureLesson(domainID, statement, "owner", "", map[string]any{"kind": "field", "field": "barcode"}, model.LessonJudgment)
			if err != nil {
				t.Fatal(err)
			}
			return lesson
		}
		first := capture("Failed barcode must stay unanswered")
		second := capture("Missing specs must stay unanswered")
		viaLessons := post(t, token, srv.URL+"/api/lessons/confirm-understanding", map[string]any{
			"lesson_id": first.ID, "statement": first.Statement, "scope": first.Scope,
		})
		viaFeedback := post(t, token, srv.URL+"/api/v1/feedback/confirm", map[string]any{
			"lesson_id": second.ID, "statement": second.Statement, "scope": second.Scope,
		})
		if viaLessons["id"] != first.ID || viaFeedback["id"] != second.ID {
			t.Fatalf("confirm aliases lessons=%#v feedback=%#v", viaLessons, viaFeedback)
		}
		if viaLessons["state"] != viaFeedback["state"] {
			t.Fatalf("confirm state mismatch %#v %#v", viaLessons["state"], viaFeedback["state"])
		}
	})

	t.Run("pins list through canonical and v1 routes", func(t *testing.T) {
		canonical := get(t, token, srv.URL+"/api/pins")
		v1 := get(t, token, srv.URL+"/api/v1/pins")
		if !reflect.DeepEqual(canonical, v1) {
			raw, _ := json.Marshal([]any{canonical, v1})
			t.Fatalf("pins alias mismatch %s", raw)
		}
	})

	t.Run("pin release aliases settle the same pin", func(t *testing.T) {
		created := post(t, token, srv.URL+"/api/pins", map[string]any{
			"domain_id": domainID, "subject_id": "alias-pin", "field": "answer",
			"value": "split", "reason": "human pin",
		})
		pinID, _ := created["id"].(string)
		if pinID == "" {
			t.Fatalf("pin=%#v", created)
		}
		released := post(t, token, srv.URL+"/api/v1/pins/"+pinID+"/release", map[string]any{"reason": "done"})
		if released["id"] != pinID {
			t.Fatalf("release alias=%#v", released)
		}
	})

	t.Run("specialists baseline and gate share a handler", func(t *testing.T) {
		code, body := postStatus(t, token, srv.URL+"/api/specialists/gate", map[string]any{
			"domain_id": domainID, "scores": map[string]any{"exact": 1},
		})
		if code < 300 {
			t.Fatalf("gate alias should reject caller-supplied scores: %d %#v", code, body)
		}
		code, body = postStatus(t, token, srv.URL+"/api/v1/specialists/baseline", map[string]any{
			"domain_id": domainID, "baseline": map[string]any{"exact": 1},
		})
		if code < 300 {
			t.Fatalf("baseline should reject caller-supplied scores: %d %#v", code, body)
		}
	})

	t.Run("actions verify rewrites to deliveries", func(t *testing.T) {
		code, body := postStatus(t, token, srv.URL+"/api/actions/missing-action/verify", map[string]any{})
		deliveryCode, deliveryBody := postStatus(t, token, srv.URL+"/api/deliveries/missing-action/verify", map[string]any{})
		if code != deliveryCode {
			t.Fatalf("verify alias status %d vs %d bodies %#v %#v", code, deliveryCode, body, deliveryBody)
		}
	})
}

func TestV1RewriteRequiresAuthLikeCanonicalRoutes(t *testing.T) {
	_, srv, _ := startAPI(t, "aliases-auth.db")
	resp, err := http.Get(srv.URL + "/api/v1/status")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated /api/v1/status -> %d", resp.StatusCode)
	}
}
