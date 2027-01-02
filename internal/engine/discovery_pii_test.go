package engine_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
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

func TestPausedInvestigationKeepsBusinessMeasures(t *testing.T) {
	engine.SetIntakeDefaultOffForTests(false)
	t.Cleanup(func() { engine.SetIntakeDefaultOffForTests(true) })
	records := mobileSessionRecords()
	plainFactory := openFactory(t)
	plainDomain := define(t, plainFactory)
	plain, err := plainFactory.StartInvestigation(engine.InvestigationRequest{
		DomainID: plainDomain.ID, Question: "what patterns explain mobile sessions across this dataset?",
		Records: records, Measures: []string{"mobile_sessions"}, GroupBy: []string{"store"}, Wait: true, Unattended: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	f := openIntakeFactory(t, "paused-pii.db")
	d := defineIntakeDomain(t, f, model.GovernanceHybrid, nil)
	paused, err := f.StartInvestigation(engine.InvestigationRequest{
		DomainID: d.ID, Question: "what patterns explain mobile sessions across this dataset?",
		Records: records, Measures: []string{"mobile_sessions"}, GroupBy: []string{"store"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if paused.IntakeStatus != model.IntakeStatusPending {
		t.Fatalf("expected intake pause: %#v", paused)
	}
	stored, err := f.GetInvestigation(paused.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.IntakeRecords) == 0 {
		t.Fatal("paused run lost intake records")
	}
	if stored.IntakeRecords[0]["mobile_sessions"] == "[redacted]" {
		t.Fatalf("paused records hid mobile_sessions: %#v", stored.IntakeRecords[0])
	}
	if _, err := f.ConfirmIntake(paused.IntakeID, engine.IntakeConfirmInput{ActorID: "owner-1"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 300 && paused.Status != model.InvestigationCompleted && paused.Status != model.InvestigationFailed; i++ {
		time.Sleep(10 * time.Millisecond)
		if paused, err = f.GetInvestigation(paused.ID); err != nil {
			t.Fatal(err)
		}
	}
	if paused.Status != model.InvestigationCompleted {
		t.Fatalf("paused status=%s err=%s", paused.Status, paused.Error)
	}
	if plain.NoPattern != paused.NoPattern || len(plain.Patterns) != len(paused.Patterns) {
		t.Fatalf("paused findings diverged: plain=%v/%d paused=%v/%d", plain.NoPattern, len(plain.Patterns), paused.NoPattern, len(paused.Patterns))
	}
	if plain.NoPattern || len(plain.Patterns) == 0 {
		t.Fatalf("expected a mobile_sessions pattern: %#v", plain)
	}
}

func mobileSessionRecords() []map[string]any {
	var out []map[string]any
	for i := 0; i < 48; i++ {
		store := "north"
		sessions := 8.0 + float64(i%3)
		if i%2 == 0 {
			store = "south"
			sessions = 40.0 + float64(i%3)
		}
		out = append(out, map[string]any{
			"id": fmt.Sprintf("m%d", i), "store": store, "mobile_sessions": sessions,
			"email_open_rate": 0.2, "phone_orders": 3, "email_sent": 8,
			"email_campaign": "spring", "phone_model": "pixel", "loyalty_tier": "gold",
			"street_count": 4, "customer_email": "pause.person@example.com",
		})
	}
	return out
}
