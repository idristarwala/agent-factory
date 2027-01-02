package api_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/target"
	publictarget "github.com/idristarwala/agent-factory/pkg/target"
)

func TestHTTPExecuteMissingTargetKeepsApproval(t *testing.T) {
	f, srv, token := startAPI(t, "wave5-missing-target.db")
	dir := writeActionDomain(t)
	_ = post(t, token, srv.URL+"/api/domains/load", map[string]any{
		"path": dir,
		"people": []map[string]any{
			{"id": "owner-1", "name": "Owner", "authorities": []string{"owner", "expert"}},
		},
	})
	fake := target.NewFake()
	fake.State = map[string]any{"weight": 2}
	f.RegisterTarget("warehouse", fake)

	admitted := post(t, token, srv.URL+"/api/admit", map[string]any{
		"domain_id": "parcel-check", "item_id": "parcel-1", "auto_advance": false,
		"evidence": []map[string]any{
			{"name": "weight", "status": "present", "value": 2, "source": "scale", "sensitivity": "internal"},
		},
	})
	caseID := admitted["id"].(string)
	proposed := post(t, token, srv.URL+"/api/propose", map[string]any{"case_id": caseID})
	proposalID := proposed["id"].(string)
	postAny(t, token, srv.URL+"/api/check", map[string]any{"proposal_id": proposalID})
	_ = post(t, token, srv.URL+"/api/decide", map[string]any{"proposal_id": proposalID, "verdict": "accept", "comment": "ok"})

	previewed := post(t, token, srv.URL+"/api/preview", map[string]any{
		"case_id": caseID, "target": "warehouse",
		"content": map[string]any{"mark": "complete"}, "relied_on": map[string]any{"weight": 2},
		"reversibility": "restored_exactly",
	})
	action := previewed["action"].(map[string]any)
	preview := previewed["preview"].(map[string]any)
	authz := post(t, token, srv.URL+"/api/authorize", map[string]any{"preview_id": preview["id"]})

	f.UnregisterTarget("warehouse")
	code, body := postStatus(t, token, srv.URL+"/api/execute", map[string]any{"action_id": action["id"]})
	if code < 400 {
		t.Fatalf("missing target execute -> %d %#v", code, body)
	}
	if body["error"] != "no action target is configured for warehouse; the approval was not used" {
		t.Fatalf("error=%v", body["error"])
	}
	raw, err := f.Store.Get("authorization", authz["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if raw["used"] == true {
		t.Fatal("HTTP execute consumed approval when the target was missing")
	}

	f.RegisterTarget("warehouse", fake)
	receipt := post(t, token, srv.URL+"/api/execute", map[string]any{"action_id": action["id"]})
	if receipt["outcome"] != string(model.ReceiptConfirmed) {
		t.Fatalf("retry receipt=%#v", receipt)
	}
}

func TestHTTPDomainActionTargetsAreRefused(t *testing.T) {
	_, srv, token := startAPI(t, "wave5-http-targets.db")
	code, body := postStatus(t, token, srv.URL+"/api/domains/load", map[string]any{
		"skill": "# Skill\nAnswer complete or incomplete.",
		"domain": map[string]any{
			"id": "no-http-targets", "goal": "Check a parcel", "case_definition": "parcel",
			"allowed_answers": []string{"complete", "incomplete"}, "allowed_actions": []string{"mark_complete"},
			"authorities":    map[string]any{"owner": []string{"decide", "act"}},
			"spending_limit": 10, "h_max": 0.1, "expert_time_limit": 5,
			"action_targets": []map[string]any{{"name": "warehouse", "kind": "http", "url": "http://127.0.0.1:9/apply"}},
		},
		"people": []map[string]any{{"id": "owner-1", "name": "Owner", "authorities": []string{"owner"}}},
	})
	if code < 400 {
		t.Fatalf("HTTP action_targets should be refused, got %d %#v", code, body)
	}
}

func TestConfiguredWebhookTargetThroughAPI(t *testing.T) {
	webhook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/state" {
			_ = json.NewEncoder(w).Encode(map[string]any{"weight": 2})
			return
		}
		raw, _ := io.ReadAll(r.Body)
		var payload map[string]any
		_ = json.Unmarshal(raw, &payload)
		if payload["content"] == nil {
			t.Errorf("webhook missing content: %s", raw)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"applied": true, "proof": "webhook applied"})
	}))
	defer webhook.Close()

	f, srv, token := startAPI(t, "wave5-webhook.db")
	dir := writeActionDomain(t)
	_ = post(t, token, srv.URL+"/api/domains/load", map[string]any{
		"path": dir,
		"people": []map[string]any{
			{"id": "owner-1", "name": "Owner", "authorities": []string{"owner", "expert"}},
		},
	})
	t.Setenv("AGENT_FACTORY_EGRESS_ALLOWLIST", "127.0.0.1,localhost,::1")
	httpTarget, err := publictarget.NewHTTP(publictarget.HTTPConfig{
		Name: "warehouse", URL: webhook.URL + "/apply", StateURL: webhook.URL + "/state",
	})
	if err != nil {
		t.Fatal(err)
	}
	f.RegisterTarget("warehouse", httpTarget)

	admitted := post(t, token, srv.URL+"/api/admit", map[string]any{
		"domain_id": "parcel-check", "item_id": "parcel-1", "auto_advance": false,
		"evidence": []map[string]any{
			{"name": "weight", "status": "present", "value": 2, "source": "scale", "sensitivity": "internal"},
		},
	})
	proposed := post(t, token, srv.URL+"/api/propose", map[string]any{"case_id": admitted["id"]})
	postAny(t, token, srv.URL+"/api/check", map[string]any{"proposal_id": proposed["id"]})
	_ = post(t, token, srv.URL+"/api/decide", map[string]any{"proposal_id": proposed["id"], "verdict": "accept"})
	previewed := post(t, token, srv.URL+"/api/preview", map[string]any{
		"case_id": admitted["id"], "target": "warehouse",
		"content": map[string]any{"mark": "complete"}, "relied_on": map[string]any{"weight": 2},
		"reversibility": "restored_exactly",
	})
	preview := previewed["preview"].(map[string]any)
	action := previewed["action"].(map[string]any)
	_ = post(t, token, srv.URL+"/api/authorize", map[string]any{"preview_id": preview["id"]})
	receipt := post(t, token, srv.URL+"/api/execute", map[string]any{"action_id": action["id"]})
	if receipt["outcome"] != "confirmed" {
		t.Fatalf("receipt=%#v", receipt)
	}
}

func writeActionDomain(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "domain.yaml"), []byte(`id: parcel-check
version: "1"
goal: Decide whether a synthetic parcel record is complete
case_definition: parcel
allowed_answers: [complete, incomplete, cannot_answer]
allowed_actions: [mark_complete]
authorities:
  expert: [decide, act]
  owner: [decide, act, policy]
risk: low
spending_limit: 50
h_max: 0.05
expert_time_limit: 20
cannot_answer_score: 0
person_must_decide_score: 1
sources:
  - name: weight
checks:
  - name: format
  - name: allowed
  - name: citations
`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("# Parcel check\nAnswer complete when weight is present.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "schema.json"), []byte(`{"type":"object"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "policies.yaml"), []byte("h_max: 0.05\noffline_rules:\n  - when: default\n    answer: complete\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}
