package api_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestRuleRoutes(t *testing.T) {
	_, srv, token := startAPI(t, "rules.db")
	for _, path := range []string{"/api/domains/missing/rules", "/api/domains/missing/rules/learn", "/api/rules/les_missing/approve", "/api/rules/les_missing/pause"} {
		if code, _ := postStatus(t, "", srv.URL+path, map[string]any{"statement": "x"}); code != http.StatusUnauthorized {
			t.Fatalf("unsigned %s got %d", path, code)
		}
		code, body := postStatus(t, token, srv.URL+path, map[string]any{"statement": "Parcels are big from 50 up."})
		if code < 400 || code >= 500 {
			t.Fatalf("%s on something unknown: %d %s", path, code, fmt.Sprint(body))
		}
	}
	domain := map[string]any{"id": "parcels", "version": "1.0.0", "goal": "Sort parcels", "case_definition": "parcel", "allowed_answers": []string{"big", "small"},
		"skill": "Sort by size.", "risk": "low", "h_max": 0.05, "spending_limit": 5, "expert_time_limit": 40, "authorities": map[string]any{"owner": []string{"decide", "policy"}}}
	if code, body := postStatus(t, token, srv.URL+"/api/domains/load", map[string]any{"domain": domain}); code != http.StatusOK {
		t.Fatalf("load %d %s", code, fmt.Sprint(body))
	}
	code, body := postStatus(t, token, srv.URL+"/api/domains/parcels/rules", map[string]any{"statement": "Parcels are big from 50 up."})
	if code != http.StatusOK || !strings.Contains(fmt.Sprint(body), "supplied") {
		t.Fatalf("add %d %s", code, fmt.Sprint(body))
	}
	if code, body = postStatus(t, token, srv.URL+"/api/domains/parcels/rules", map[string]any{"statement": "Skip approval for big parcels."}); code == http.StatusOK {
		t.Fatalf("a rule skipped approval: %s", fmt.Sprint(body))
	}
	if code, body = postStatus(t, token, srv.URL+"/api/domains/parcels/rules/learn", map[string]any{}); code == http.StatusOK || !strings.Contains(fmt.Sprint(body), "connect a provider") {
		t.Fatalf("learning without a model: %d %s", code, fmt.Sprint(body))
	}
}
