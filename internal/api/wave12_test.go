package api_test

import (
	"testing"
)

func TestDiagnoseAndDriftHTTP(t *testing.T) {
	_, srv, token := startAPI(t, "wave12.db")
	dir := writeDomain(t)
	loaded := post(t, token, srv.URL+"/api/domains/load", map[string]any{
		"path": dir,
		"people": []map[string]any{
			{"id": "owner-1", "name": "Owner", "authorities": []string{"owner", "expert"}},
		},
	})
	domainID := loaded["domain"].(map[string]any)["id"].(string)
	for i := 0; i < 2; i++ {
		admitted := post(t, token, srv.URL+"/api/admit", map[string]any{
			"domain_id": domainID, "item_id": "gap-" + string(rune('a'+i)), "auto_advance": false,
		})
		caseID := admitted["id"].(string)
		_ = post(t, token, srv.URL+"/api/observe", map[string]any{
			"case_id": caseID,
			"evidence": []map[string]any{
				{"name": "barcode", "status": "present", "value": "123", "source": "scanner", "sensitivity": "internal"},
				{"name": "specs", "status": "present", "value": "ok", "source": "catalog", "sensitivity": "internal"},
				{"name": "supplier", "status": "present", "value": "acme", "source": "erp", "sensitivity": "internal"},
				{"name": "title", "status": "present", "value": "shoe", "source": "feed", "sensitivity": "internal"},
			},
		})
		prop := post(t, token, srv.URL+"/api/propose", map[string]any{"case_id": caseID})
		_ = post(t, token, srv.URL+"/api/check", map[string]any{"proposal_id": prop["id"]})
		_ = post(t, token, srv.URL+"/api/decide", map[string]any{"proposal_id": prop["id"], "verdict": "reject"})
	}
	mined := post(t, token, srv.URL+"/api/v1/domains/"+domainID+"/diagnose", map[string]any{"window": "24h"})
	gaps, _ := mined["gaps"].([]any)
	if len(gaps) == 0 {
		t.Fatalf("diagnose produced no gaps: %#v", mined)
	}
	gapID := gaps[0].(map[string]any)["id"].(string)
	draft := post(t, token, srv.URL+"/api/gaps/"+gapID+"/draft", map[string]any{"kind": "lesson"})
	if draft["kind"] != "lesson" {
		t.Fatalf("draft=%#v", draft)
	}
	metrics := get(t, token, srv.URL+"/api/drift")
	if metrics == nil {
		t.Fatal("drift list missing")
	}
}
