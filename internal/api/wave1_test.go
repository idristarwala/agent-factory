package api_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/api"
	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/source"
)

func TestHTTPPartialFieldDecision(t *testing.T) {
	f, err := engine.Open(filepath.Join(t.TempDir(), "api.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	min := 0.0
	d, _, err := f.Define(engine.DefineInput{
		Goal: "Correct catalog fields", CaseDefinition: "sku",
		Authorities: map[string][]string{"owner": {"decide", "act", "policy"}},
		People:      []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner"}}},
		AnswerFields: []model.AnswerField{
			{Name: "sale_price", Type: "number", Required: true, Min: &min},
			{Name: "category", Type: "enum", Required: true, Enum: []string{"shoes", "apparel"}},
		},
		AllowedActions: []string{"update_price"}, Risk: "low", SpendingLimit: 20, HMax: 0.05, ExpertTimeLimit: 10,
		RandomReviewRate: engine.Float64Ptr(-1),
		OfflineRules:     []map[string]any{{"when": "default", "fields": map[string]any{"sale_price": 10.0, "category": "shoes"}}},
		Checks: []map[string]any{
			{"name": "format"}, {"name": "allowed"}, {"name": "citations"},
			{"id": "price_positive", "action": "block", "message": "sale_price must be above zero",
				"assert": map[string]any{"field": "sale_price", "op": "gt", "value": 0}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	src := source.NewMemory()
	src.Put("sku-http", source.Lookup{Name: "status", Status: model.EvidencePresent, Value: "ok", Sensitivity: model.SensitivityInternal})
	f.RegisterSource(d.ID, src)
	c, err := f.Admit(d.ID, "sku-http", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Observe(c.ID, nil); err != nil {
		t.Fatal(err)
	}
	prop, err := f.Propose(c.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Check(prop.ID, nil); err != nil {
		t.Fatal(err)
	}
	token, err := f.IssueToken("owner-1")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(api.New(f, nil).Handler())
	t.Cleanup(srv.Close)
	body, _ := json.Marshal(map[string]any{
		"proposal_id": prop.ID,
		"verdict":     "accept",
		"comment":     "partial review",
		"field_decisions": []map[string]any{
			{"field": "sale_price", "verdict": "corrected", "corrected_value": 8.0, "rationale": "too high"},
			{"field": "category", "verdict": "accepted", "rationale": "ok"},
		},
	})
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/decide", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	var dec map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&dec); err != nil {
		t.Fatal(err)
	}
	if dec["verdict"] != "accept" {
		t.Fatalf("decision=%#v", dec)
	}
	fields, _ := dec["field_decisions"].([]any)
	if len(fields) != 2 {
		t.Fatalf("field_decisions=%#v", dec["field_decisions"])
	}
}
