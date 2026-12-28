package engine_test

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/model"
)

func TestGuestDefinePersistsZeroRoleChanges(t *testing.T) {
	f := openFactory(t)
	_ = define(t, f)
	guest := model.Person{ID: "guest-1", Name: "Guest", Authorities: []string{"guest"}}
	if err := f.RegisterPerson(guest); err != nil {
		t.Fatal(err)
	}
	_, _, err := f.Define(engine.DefineInput{
		CallerID: "guest-1", Goal: "take over",
		Authorities:    map[string][]string{"owner": {"decide", "act", "policy"}},
		People:         []model.Person{{ID: "guest-1", Name: "Guest", Authorities: []string{"owner"}}},
		AllowedAnswers: []string{"complete"}, CaseDefinition: "parcel",
		SpendingLimit: 10, HMax: 0.05, ExpertTimeLimit: 20,
	})
	if err == nil || !errs.IsRefused(err) {
		t.Fatalf("expected refusal, got %v", err)
	}
	person, err := f.Store.Get("person", "guest-1")
	if err != nil || person == nil {
		t.Fatal(err)
	}
	auths, _ := person["authorities"].([]any)
	for _, item := range auths {
		if item == "owner" {
			t.Fatalf("guest gained owner: %#v", person)
		}
	}
}

func TestFeedbackUsesSpeakerAuthority(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	clerk := model.Person{ID: "clerk-1", Name: "Clerk", Authorities: []string{"clerk"}}
	if err := f.RegisterPerson(clerk); err != nil {
		t.Fatal(err)
	}
	fb, err := f.RecordFeedback(clerk.ID, "Different widths are different products", map[string]any{"domain_id": d.ID}, "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if fb.SpeakerID != clerk.ID {
		t.Fatalf("speaker=%s", fb.SpeakerID)
	}
	rows, _ := f.Store.All("lesson")
	if fb.Outcome != nil && *fb.Outcome == model.FeedbackAsked {
		return
	}
	if len(rows) == 0 {
		t.Fatal("expected a lesson from clerk feedback")
	}
	if rows[0]["authority"] != "clerk" {
		t.Fatalf("authority=%#v", rows[0]["authority"])
	}
}

func TestUnknownSpeakerFeedbackIsRefused(t *testing.T) {
	f := openFactory(t)
	define(t, f)
	_, err := f.RecordFeedback("nobody", "Different widths are different products", map[string]any{}, "", "", nil)
	if err == nil || !errs.IsRefused(err) {
		t.Fatalf("expected refusal, got %v", err)
	}
	rows, _ := f.Store.All("feedback")
	if len(rows) != 0 {
		t.Fatalf("unknown speaker persisted feedback: %#v", rows)
	}
}

func TestSpeakerWithoutAuthorityCannotSubmitFeedback(t *testing.T) {
	f := openFactory(t)
	define(t, f)
	_ = f.RegisterPerson(model.Person{ID: "mute-1", Name: "Mute"})
	_, err := f.RecordFeedback("mute-1", "Different widths are different products", map[string]any{}, "", "", nil)
	if err == nil || !errs.IsRefused(err) {
		t.Fatalf("expected refusal, got %v", err)
	}
}
