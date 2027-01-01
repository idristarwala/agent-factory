package engine_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/engine"
)

func TestInvestigationRunDoesNotPersistPersonalData(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	email := "stored.person@example.com"
	run, err := f.StartInvestigation(engine.InvestigationRequest{
		DomainID: d.ID, Question: "what changed?", Wait: true,
		Records: []map[string]any{
			{"id": "r1", "store_id": "S1", "sales_qty": 3, "customer_email": email, "customer_name": "Ada Lovelace"},
			{"id": "r2", "store_id": "S2", "sales_qty": 1, "customer_email": email},
		},
		HoldoutRecords: []map[string]any{
			{"id": "h1", "store_id": "S1", "sales_qty": 2, "customer_email": email},
		},
		Measures: []string{"sales_qty"}, GroupBy: []string{"store_id"},
	})
	if err != nil {
		t.Fatal(err)
	}
	stored, err := f.GetInvestigation(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	blob, _ := json.Marshal(stored)
	text := string(blob)
	if strings.Contains(text, email) || strings.Contains(text, "Ada Lovelace") {
		t.Fatalf("investigation_run stored personal data: %s", text)
	}
	if !strings.Contains(text, "sales_qty") {
		t.Fatalf("analytical fields disappeared: %s", text)
	}
}
