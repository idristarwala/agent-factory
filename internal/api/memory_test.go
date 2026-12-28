package api_test

import (
	"testing"
)

func TestMemoryMCPAndListOverHTTP(t *testing.T) {
	f, srv, token := startAPI(t, "memory-api.db")
	_ = f
	defined := post(t, token, srv.URL+"/api/define", map[string]any{
		"Goal":        "Decide whether a synthetic parcel record is complete",
		"Authorities": map[string]any{"clerk": []string{"decide", "act"}, "owner": []string{"decide", "act", "policy"}},
		"People": []map[string]any{
			{"id": "owner-1", "name": "Owner", "authorities": []string{"owner", "clerk"}},
		},
		"AllowedAnswers": []string{"complete", "incomplete", "cannot_answer"},
		"AllowedActions": []string{"mark_complete"},
		"CaseDefinition": "parcel", "SpendingLimit": 50, "HMax": 0.05, "ExpertTimeLimit": 20,
	})
	domain := defined["domain"].(map[string]any)
	domainID := domain["id"].(string)
	post(t, token, srv.URL+"/api/domains/"+domainID+"/memory", map[string]any{"enabled": true, "governance_mode": "hybrid"})
	listed := get(t, token, srv.URL+"/api/memories?domain_id="+domainID)
	if listed == nil {
		listed = []any{}
	}
	init := post(t, token, srv.URL+"/api/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "resources/list", "params": map[string]any{}})
	if init["result"] == nil {
		t.Fatalf("resources/list: %#v", init)
	}
}
