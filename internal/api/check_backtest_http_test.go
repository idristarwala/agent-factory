package api_test

import (
	"testing"
)

func TestCheckBacktestAndDriftAttributionHTTP(t *testing.T) {
	_, srv, token := startAPI(t, "wave-v110.db")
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
			"domain_id": domainID, "item_id": "bt-" + string(rune('a'+i)), "auto_advance": false,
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
		verdict := "accept"
		if i == 1 {
			verdict = "reject"
		}
		_ = post(t, token, srv.URL+"/api/decide", map[string]any{"proposal_id": prop["id"], "verdict": verdict})
	}
	report := post(t, token, srv.URL+"/api/checks/backtest", map[string]any{
		"domain_id": domainID,
		"check": map[string]any{
			"id": "title_present", "action": "block", "message": "title required",
			"assert": map[string]any{"field": "evidence.title", "op": "present"},
		},
	})
	if report["cases"] == nil {
		t.Fatalf("backtest missing cases: %#v", report)
	}
	if _, ok := report["precision"]; !ok {
		t.Fatalf("backtest missing precision: %#v", report)
	}
	attrs := get(t, token, srv.URL+"/api/drift/attribution?domain_id="+domainID)
	if attrs == nil {
		t.Fatal("attribution missing")
	}
}
