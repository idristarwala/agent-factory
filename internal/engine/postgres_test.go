package engine_test

import (
	"os"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/target"
)

func TestPostgresCoreAndProperties(t *testing.T) {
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
	suffix := clock.NewFrozen().NowISO() + "-" + d.ID
	c, err := f.Admit(d.ID, "parcel-pg-"+suffix, nil, "")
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
	fake := target.NewFake()
	fake.State = map[string]any{"weight": 2}
	f.RegisterTarget("fake", fake)
	c2, _ := f.Admit(d.ID, "parcel-pg-2-"+suffix, nil, "")
	if _, err := f.Observe(c2.ID, nil); err != nil {
		t.Fatal(err)
	}
	prop2, err := f.Propose(c2.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Check(prop2.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Decide(prop2.ID, owner().ID, "accept", "", ""); err != nil {
		t.Fatal(err)
	}
	action, preview, err := f.Preview(c2.ID, "fake", map[string]any{"mark": "complete"}, map[string]any{"weight": 2}, model.RestoredExactly, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Execute(action.ID, nil); err == nil {
		t.Fatal("execute without authorization")
	}
	if _, err := f.Authorize(preview.ID, owner().ID, 1, "", ""); err != nil {
		t.Fatal(err)
	}
	receipt, err := f.Execute(action.ID, nil)
	if err != nil || receipt.Outcome != model.ReceiptConfirmed || fake.Effects != 1 {
		t.Fatalf("execute %#v %v effects=%d", receipt, err, fake.Effects)
	}
	if _, err := f.Execute(action.ID, nil); err == nil {
		t.Fatal("authorization reused")
	}
	counts := f.CaseCounts(d.ID)
	if counts["holds"] != 1 {
		t.Fatalf("counts %#v", counts)
	}
}
