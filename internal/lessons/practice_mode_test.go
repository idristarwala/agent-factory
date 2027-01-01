package lessons_test

import (
	"os"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/target"
)

func TestPracticeModeRecordsShadowWithoutSending(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	attach(f, d.ID)
	if d.ExecutionMode != "" && d.ExecutionMode != model.ModeLive {
		t.Fatalf("default execution mode=%s", d.ExecutionMode)
	}
	updated, err := f.SetExecutionMode(d.ID, owner().ID, "practice")
	if err != nil {
		t.Fatal(err)
	}
	if updated.ExecutionMode != model.ModePractice {
		t.Fatalf("mode=%s", updated.ExecutionMode)
	}
	fake := target.NewFake()
	fake.State = map[string]any{"weight": 2}
	f.RegisterTarget("fake", fake)
	c, err := f.Admit(d.ID, "parcel-1", nil, "")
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
	if _, err := f.Decide(prop.ID, owner().ID, "accept", "", ""); err != nil {
		t.Fatal(err)
	}
	action, preview, err := f.Preview(c.ID, "fake", map[string]any{"mark": "complete"}, map[string]any{"weight": 2}, model.RestoredExactly, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if preview.Warning == "" {
		t.Fatal("practice preview should warn that execute will not send")
	}
	if _, err := f.Authorize(preview.ID, owner().ID, 1, "", ""); err != nil {
		t.Fatal(err)
	}
	receipt, err := f.Execute(action.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !receipt.Shadow || receipt.Payload["mark"] != "complete" {
		t.Fatalf("receipt=%#v", receipt)
	}
	if fake.EffectCount() != 0 {
		t.Fatalf("practice mode sent %d effects", fake.EffectCount())
	}
	saved, err := f.Store.Get("action", action.ID)
	if err != nil {
		t.Fatal(err)
	}
	if saved["state"] != string(model.ActionShadowed) || saved["shadow"] != true {
		t.Fatalf("action=%#v", saved)
	}
	records, err := f.ListShadowRecords(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) < 2 {
		t.Fatalf("expected proposal and delivery shadow records, got %#v", records)
	}
	var delivery model.ShadowRecord
	for _, rec := range records {
		if rec.Kind == "delivery" {
			delivery = rec
		}
	}
	if delivery.ID == "" || delivery.Payload["mark"] != "complete" {
		t.Fatalf("delivery=%#v", delivery)
	}
	compared, err := f.RecordShadowOutcome(delivery.ID, "", owner().ID, map[string]any{"mark": "complete"})
	if err != nil {
		t.Fatal(err)
	}
	if !compared.Compared || !compared.Agreement {
		t.Fatalf("comparison=%#v", compared)
	}
	summary, err := f.ShadowSummary(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if summary["compared"].(int) < 1 || summary["agreement_rate"].(float64) <= 0 {
		t.Fatalf("summary=%#v", summary)
	}
}

func TestPracticeModeToggleRequiresPolicyAuthority(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	if err := f.RegisterPerson(model.Person{ID: "clerk-1", Name: "Clerk", Authorities: []string{"clerk"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.SetExecutionMode(d.ID, "clerk-1", "practice"); err == nil {
		t.Fatal("clerk should not toggle practice mode")
	}
	if _, err := f.SetExecutionMode(d.ID, owner().ID, "shadow"); err != nil {
		t.Fatal(err)
	}
	got, err := f.ListDomains()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range got {
		if item.ID == d.ID && item.ExecutionMode == model.ModePractice {
			found = true
		}
	}
	if !found {
		t.Fatalf("shadow alias should store practice: %#v", got)
	}
}

func TestLiveModeStillSends(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	attach(f, d.ID)
	fake := target.NewFake()
	fake.State = map[string]any{"weight": 2}
	f.RegisterTarget("fake", fake)
	c, err := f.Admit(d.ID, "parcel-1", nil, "")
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
	if _, err := f.Decide(prop.ID, owner().ID, "accept", "", ""); err != nil {
		t.Fatal(err)
	}
	action, preview, err := f.Preview(c.ID, "fake", map[string]any{"mark": "complete"}, map[string]any{"weight": 2}, model.RestoredExactly, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Authorize(preview.ID, owner().ID, 1, "", ""); err != nil {
		t.Fatal(err)
	}
	receipt, err := f.Execute(action.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if receipt.Shadow {
		t.Fatal("live mode receipt should not be shadow")
	}
	if fake.EffectCount() != 1 {
		t.Fatalf("live effects=%d", fake.EffectCount())
	}
}

func TestPostgresPracticeModeShadow(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	f, err := engine.Open(dsn, offline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	d := define(t, f)
	attach(f, d.ID)
	if _, err := f.SetExecutionMode(d.ID, owner().ID, "practice"); err != nil {
		t.Fatal(err)
	}
	fake := target.NewFake()
	fake.State = map[string]any{"weight": 2}
	f.RegisterTarget("fake", fake)
	item := "parcel-shadow-" + d.ID
	srcPut := true
	_ = srcPut
	c, err := f.Admit(d.ID, item, nil, "")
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
	if _, err := f.Decide(prop.ID, owner().ID, "accept", "", ""); err != nil {
		t.Fatal(err)
	}
	action, preview, err := f.Preview(c.ID, "fake", map[string]any{"mark": "complete"}, nil, model.RestoredExactly, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Authorize(preview.ID, owner().ID, 1, "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Execute(action.ID, nil); err != nil {
		t.Fatal(err)
	}
	if fake.EffectCount() != 0 {
		t.Fatalf("postgres practice sent %d", fake.EffectCount())
	}
}
