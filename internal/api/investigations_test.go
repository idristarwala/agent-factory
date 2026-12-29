package api_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
)

func TestInvestigationAPIRequiresAuthAndReturnsPatterns(t *testing.T) {
	f, srv, token := startAPI(t, "investigations.db")
	d, _, err := f.Define(engine.DefineInput{
		Goal: "Decide whether a synthetic parcel record is complete", Examples: []map[string]any{{"id": "parcel-1"}},
		Authorities: map[string][]string{"owner": {"decide", "act", "policy"}}, People: []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner"}}},
		AllowedAnswers: []string{"complete", "incomplete"}, AllowedActions: []string{"mark_complete"},
		CaseDefinition: "parcel", Risk: "low", SpendingLimit: 50, HMax: 0.05, ExpertTimeLimit: 20,
		Sources: []map[string]any{{"name": "weight"}}, Checks: []map[string]any{{"name": "format"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{
		"domain_id": d.ID, "question": "which supplier delays?", "wait": true,
		"measures": []string{"delay_days"}, "group_by": []string{"supplier"},
		"records": []map[string]any{
			{"id": "1", "supplier": "acme", "delay_days": 1.0},
			{"id": "2", "supplier": "acme", "delay_days": 1.0},
			{"id": "3", "supplier": "acme", "delay_days": 2.0},
			{"id": "4", "supplier": "delayco", "delay_days": 9.0},
			{"id": "5", "supplier": "delayco", "delay_days": 10.0},
			{"id": "6", "supplier": "delayco", "delay_days": 11.0},
			{"id": "7", "supplier": "delayco", "delay_days": 9.0},
			{"id": "8", "supplier": "acme", "delay_days": 1.0},
		},
	})
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/investigations", bytes.NewReader(body))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status=%d", resp.StatusCode)
	}
	req, _ = http.NewRequest(http.MethodPost, srv.URL+"/api/v1/investigations", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("start status=%d", resp.StatusCode)
	}
	var run map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&run); err != nil {
		t.Fatal(err)
	}
	id, _ := run["id"].(string)
	if id == "" {
		t.Fatalf("missing id: %#v", run)
	}
	req, _ = http.NewRequest(http.MethodGet, srv.URL+"/api/investigations/"+id+"/results", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("results status=%d", resp.StatusCode)
	}
}
