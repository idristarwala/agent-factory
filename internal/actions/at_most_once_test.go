package actions_test

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/target"
)

// openActionFactory uses PostgreSQL when DATABASE_URL is set.
func openActionFactory(t *testing.T) *engine.Factory {
	t.Helper()
	f, err := engine.Open(propertyDSN(t, "actions.db"), offline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func TestAnActionIsAuthorizedOnce(t *testing.T) {
	for _, state := range []model.ActionState{
		model.ActionPendingSecondApproval, model.ActionAuthorized, model.ActionVoid, model.ActionSent, model.ActionConfirmed,
		model.ActionDidNotHappen, model.ActionUnknown, model.ActionUndone, model.ActionShadowed,
	} {
		t.Run(string(state), func(t *testing.T) {
			f := openFactory(t)
			fake := target.NewFake()
			action, preview := readyAction(t, f, fake)
			action.State = state
			if err := f.Store.Put("action", action.ID, action); err != nil {
				t.Fatal(err)
			}
			if _, err := f.Authorize(preview.ID, owner().ID, 1, "", ""); err == nil {
				t.Fatal("authorized again")
			}
			if _, err := f.Execute(action.ID, nil); err == nil || fake.EffectCount() != 0 {
				t.Fatalf("sent without an authorization: err=%v effects=%d", err, fake.EffectCount())
			}
		})
	}
}

func TestASentActionCannotBeAuthorizedAndSentAgain(t *testing.T) {
	f := openActionFactory(t)
	fake := target.NewFake()
	action, preview := readyAction(t, f, fake)
	if _, err := f.Authorize(preview.ID, owner().ID, 1, "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Execute(action.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Authorize(preview.ID, owner().ID, 1, "", ""); err == nil || !strings.Contains(err.Error(), "only a proposed action") {
		t.Fatalf("authorize after sending: %v", err)
	}
	if _, err := f.Execute(action.ID, nil); err == nil {
		t.Fatal("executed twice")
	}
	if fake.EffectCount() != 1 {
		t.Fatalf("effects = %d", fake.EffectCount())
	}
}

func TestConcurrentAuthorizeExecuteAndWithdrawSendAtMostOnce(t *testing.T) {
	f := openActionFactory(t)
	fake := target.NewFake()
	action, preview := readyAction(t, f, fake)
	var wg sync.WaitGroup
	var mu sync.Mutex
	authorized, withdrawn := 0, 0
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, authErr := f.Authorize(preview.ID, owner().ID, 1, "", "")
			_, _ = f.Execute(action.ID, nil)
			void := i%4 == 3 && f.WithdrawAction(action.ID)["void"] == true
			mu.Lock()
			defer mu.Unlock()
			if authErr == nil {
				authorized++
			}
			if void {
				withdrawn++
			}
		}()
	}
	wg.Wait()
	if authorized > 1 {
		t.Fatalf("authorized %d times", authorized)
	}
	if got := fake.EffectCount() + withdrawn; got != 1 {
		t.Fatalf("effects=%d withdrawn=%d, want exactly one of them", fake.EffectCount(), withdrawn)
	}
}

func TestPendingSecondApprovalCanBeWithdrawn(t *testing.T) {
	f := openActionFactory(t)
	fake := target.NewFake()
	action, preview := readyAction(t, f, fake)
	d, err := f.Store.Get("domain", action.DomainID)
	if err != nil {
		t.Fatal(err)
	}
	d["high_risk_requires_two_people"] = true
	if err := f.Store.Put("domain", action.DomainID, d); err != nil {
		t.Fatal(err)
	}
	action.Reversibility = model.Irreversible
	if err := f.Store.Put("action", action.ID, action); err != nil {
		t.Fatal(err)
	}
	auth, err := f.Authorize(preview.ID, owner().ID, 1, "", "")
	if err != nil || auth.Status != "pending_second_approval" {
		t.Fatalf("auth = %#v, %v", auth, err)
	}
	if out := f.WithdrawAction(action.ID); out["void"] != true {
		t.Fatalf("withdraw = %#v", out)
	}
	second := model.Person{ID: "second-1", Name: "Second", Authorities: []string{"clerk"}}
	if err := f.RegisterPerson(second); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Cosign(auth.ID, second.ID); err == nil {
		t.Fatal("a withdrawn action was cosigned")
	}
	if _, err := f.Execute(action.ID, nil); err == nil || fake.EffectCount() != 0 {
		t.Fatalf("a withdrawn action was sent: %v", err)
	}
}

func TestStandingPermissionLimitReadsTheWrittenAmount(t *testing.T) {
	for name, tc := range map[string]struct {
		amount any
		ok     bool
	}{
		"json number over": {json.Number("500"), false}, "currency over": {"$500", false}, "negative over": {-500, false},
		"unreadable": {"five hundred", false}, "currency under": {"$50.00", true}, "json number under": {json.Number("50"), true},
	} {
		t.Run(name, func(t *testing.T) {
			f := openFactory(t)
			fake := target.NewFake()
			action, preview := readyAction(t, f, fake)
			action.Content["amount"] = tc.amount
			if err := f.Store.Put("action", action.ID, action); err != nil {
				t.Fatal(err)
			}
			perm := model.StandingPermission{ID: ids.New("perm"), DomainID: action.DomainID, GrantorID: owner().ID, CaseKind: "*", Action: "act", ConfigurationMin: 1, ConfigurationMax: 99, MaxAmount: 100, Active: true}
			if err := f.Store.Put("permission", perm.ID, perm); err != nil {
				t.Fatal(err)
			}
			if _, err := f.Authorize(preview.ID, owner().ID, 1, perm.ID, ""); (err == nil) != tc.ok {
				t.Fatalf("authorize err = %v, want allowed=%v", err, tc.ok)
			}
		})
	}
}

