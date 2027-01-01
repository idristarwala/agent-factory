package actions_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/target"
)

func propertyDSN(t *testing.T, name string) string {
	t.Helper()
	if dsn := strings.TrimSpace(os.Getenv("DATABASE_URL")); dsn != "" {
		return dsn
	}
	return filepath.Join(t.TempDir(), name)
}

func readyAction(t *testing.T, f *engine.Factory, fake *target.Fake) (model.Action, model.Preview) {
	t.Helper()
	d := define(t, f)
	attach(f, d.ID)
	c, _ := f.Admit(d.ID, "parcel-1", nil, "")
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
	if _, err := f.Decide(prop.ID, owner().ID, "accept", "ok", ""); err != nil {
		t.Fatal(err)
	}
	if fake == nil {
		fake = target.NewFake()
	}
	fake.State = map[string]any{"weight": 2}
	f.RegisterTarget("fake", fake)
	action, preview, err := f.Preview(c.ID, "fake", map[string]any{"mark": "complete"}, map[string]any{"weight": 2}, model.RestoredExactly, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	return action, preview
}

func TestP01NoAuthorization(t *testing.T) {
	f := openFactory(t)
	fake := target.NewFake()
	action, _ := readyAction(t, f, fake)
	if _, err := f.Execute(action.ID, nil); err == nil {
		t.Fatal("expected refusal")
	}
	if fake.Effects != 0 {
		t.Fatal("effect without authorization")
	}
}

func TestP02FieldChangesAfterApproval(t *testing.T) {
	f := openFactory(t)
	action, preview := readyAction(t, f, nil)
	if _, err := f.Authorize(preview.ID, owner().ID, 1, "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Execute(action.ID, map[string]any{"mark": "changed"}); err == nil {
		t.Fatal("changed content should refuse")
	}
}

func TestP03SameApprovalTwice(t *testing.T) {
	db := propertyDSN(t, "p3.db")
	setup, err := engine.Open(db, offline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	_ = setup.RegisterPerson(owner())
	fake := target.NewFake()
	action, preview := readyAction(t, setup, fake)
	if _, err := setup.Authorize(preview.ID, owner().ID, 1, "", ""); err != nil {
		t.Fatal(err)
	}
	_ = setup.Close()
	var wg sync.WaitGroup
	var mu sync.Mutex
	var failures []string
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			local, err := engine.Open(db, offline(), clock.NewFrozen())
			if err != nil {
				mu.Lock()
				failures = append(failures, "open: "+err.Error())
				mu.Unlock()
				return
			}
			defer local.Close()
			local.RegisterTarget("fake", fake)
			if _, err := local.Execute(action.ID, nil); err != nil && !strings.Contains(err.Error(), "already used") && !strings.Contains(err.Error(), "void") {
				mu.Lock()
				failures = append(failures, "execute: "+err.Error())
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if fake.EffectCount() != 1 {
		t.Fatalf("effects=%d failures=%v", fake.EffectCount(), failures)
	}
}

func TestP04RestartAroundSending(t *testing.T) {
	f := openFactory(t)
	fake := target.NewFake()
	action, preview := readyAction(t, f, fake)
	_, _ = f.Authorize(preview.ID, owner().ID, 1, "", "")
	stored, _ := f.Store.Get("action", action.ID)
	stored["state"] = "sent"
	_ = f.Store.Put("action", action.ID, stored)
	_ = f.Recover()
	raw, _ := f.Store.Get("action", action.ID)
	if raw["state"] != "unknown" || fake.Effects != 0 {
		t.Fatalf("restart %#v effects=%d", raw["state"], fake.Effects)
	}
}

func TestP05LostReply(t *testing.T) {
	f := openFactory(t)
	fake := target.NewFake()
	action, preview := readyAction(t, f, fake)
	_, _ = f.Authorize(preview.ID, owner().ID, 1, "", "")
	fake.LoseNextReply = true
	receipt, err := f.Execute(action.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if receipt.Outcome != model.ReceiptUnknown {
		t.Fatalf("outcome %s", receipt.Outcome)
	}
	settled, err := f.Settle(action.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if settled.Outcome != model.ReceiptConfirmed || fake.Effects != 1 {
		t.Fatalf("settle %#v effects=%d", settled, fake.Effects)
	}
}

func TestP06NotFoundThenLate(t *testing.T) {
	f := openFactory(t)
	clk := clock.NewFrozen()
	_ = f.Close()
	var err error
	f, err = engine.Open(filepath.Join(t.TempDir(), "p6.db"), offline(), clk)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	fake := target.NewFake()
	fake.Caps = target.Capabilities{RemembersKey: false, CanLookup: true, ConditionalOnFacts: true, LongestDelaySeconds: 5}
	fake.DelayApply = true
	action, preview := readyAction(t, f, fake)
	_, _ = f.Authorize(preview.ID, owner().ID, 1, "", "")
	_, _ = f.Execute(action.ID, nil)
	if _, err := f.Settle(action.ID, nil); err == nil {
		t.Fatal("settle too early")
	}
	clk.Advance(6e9)
	fake.Advance(6)
	if _, err := f.Settle(action.ID, nil); err != nil {
		t.Fatal(err)
	}
	if fake.Effects != 1 {
		t.Fatalf("effects=%d", fake.Effects)
	}
}

func TestP07ReliedOnFactChanges(t *testing.T) {
	f := openFactory(t)
	fake := target.NewFake()
	action, preview := readyAction(t, f, fake)
	_, _ = f.Authorize(preview.ID, owner().ID, 1, "", "")
	fake.State["weight"] = 9
	if _, err := f.Execute(action.ID, nil); err == nil {
		t.Fatal("expected refusal")
	}
	if fake.Effects != 0 {
		t.Fatal("effect after fact change")
	}
}

func TestActionsRequireMatchingAcceptedDecision(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	attach(f, d.ID)
	c, err := f.Admit(d.ID, "parcel-1", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	fake := target.NewFake()
	fake.State = map[string]any{"weight": 2}
	f.RegisterTarget("fake", fake)

	if _, _, err := f.Preview(c.ID, "fake", map[string]any{"mark": "complete"}, map[string]any{"weight": 2}, model.RestoredExactly, nil, ""); err == nil {
		t.Fatal("preview succeeded with no accepted decision")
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
	if _, err := f.Decide(prop.ID, owner().ID, "accept", "ok", ""); err != nil {
		t.Fatal(err)
	}

	if _, _, err := f.Preview(c.ID, "fake", map[string]any{"mark": "incomplete"}, map[string]any{"weight": 2}, model.RestoredExactly, nil, ""); err == nil {
		t.Fatal("preview succeeded for an action that does not match the accepted decision")
	}

	_, preview, err := f.Preview(c.ID, "fake", map[string]any{"mark": "complete"}, map[string]any{"weight": 2}, model.RestoredExactly, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.ContradictWithEvidence(c.ID, "decision is no longer current"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Authorize(preview.ID, owner().ID, 1, "", ""); err == nil {
		t.Fatal("authorize succeeded after the accepted decision was reopened")
	}

	if _, err := f.Observe(c.ID, nil); err != nil {
		t.Fatal(err)
	}
	prop, err = f.Propose(c.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Check(prop.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Decide(prop.ID, owner().ID, "accept", "ok", ""); err != nil {
		t.Fatal(err)
	}
	action, preview, err := f.Preview(c.ID, "fake", map[string]any{"mark": "complete"}, map[string]any{"weight": 2}, model.RestoredExactly, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Authorize(preview.ID, owner().ID, 1, "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ContradictWithEvidence(c.ID, "reopened before send"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Execute(action.ID, nil); err == nil {
		t.Fatal("execute succeeded without a current accepted decision")
	}
	if fake.Effects != 0 {
		t.Fatalf("action was sent without a current accepted decision, effects=%d", fake.Effects)
	}
}

func TestDispatchedActionBecomesUnknownAndIsNotResent(t *testing.T) {
	f := openFactory(t)
	fake := target.NewFake()
	action, preview := readyAction(t, f, fake)
	if _, err := f.Authorize(preview.ID, owner().ID, 1, "", ""); err != nil {
		t.Fatal(err)
	}
	f.SaveHook = func(kind, id string) error {
		if kind == "receipt" {
			return fmt.Errorf("receipt write failed")
		}
		return nil
	}
	receipt, err := f.Execute(action.ID, nil)
	if err == nil && receipt.Outcome != model.ReceiptUnknown {
		t.Fatalf("execute silently succeeded after receipt save failed: %#v", receipt)
	}
	if fake.Effects != 1 {
		t.Fatalf("expected the target to have been dispatched once, effects=%d", fake.Effects)
	}
	f.SaveHook = nil
	if err := f.Recover(); err != nil {
		t.Fatal(err)
	}
	raw, _ := f.Store.Get("action", action.ID)
	if fmt.Sprint(raw["state"]) != string(model.ActionUnknown) {
		t.Fatalf("recovered action state=%v, want unknown", raw["state"])
	}
	if _, err := f.Execute(action.ID, nil); err == nil {
		t.Fatal("recovery resent an unproven sent action")
	}
	if fake.Effects != 1 {
		t.Fatalf("recovery resent the action, effects=%d", fake.Effects)
	}
}

func TestAuthorizeRefusesActorWithoutActAuthority(t *testing.T) {
	f := openFactory(t)
	if err := f.RegisterPerson(model.Person{ID: "guest-1", Name: "Guest", Authorities: []string{"guest"}}); err != nil {
		t.Fatal(err)
	}
	_, preview := readyAction(t, f, nil)
	if _, err := f.Authorize(preview.ID, "guest-1", 1, "", ""); err == nil {
		t.Fatal("guest authorized an action")
	}
}
