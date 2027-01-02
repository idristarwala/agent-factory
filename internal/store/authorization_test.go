package store_test

import (
	"database/sql"
	"fmt"
	"slices"
	"sync"
	"testing"

	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

const farFuture = "2999-01-01T00:00:00.000000000Z"

func approvedAction(t *testing.T, st *store.Store) (model.Action, model.Authorization) {
	t.Helper()
	action := model.Action{ID: ids.New("act"), State: model.ActionAuthorized, AuthorizationID: ids.New("auth")}
	auth := model.Authorization{ID: action.AuthorizationID, ActionID: action.ID, ContentHash: "h", Status: "authorized", ExpiresAt: farFuture}
	if err := st.Put("action", action.ID, action); err != nil {
		t.Fatal(err)
	}
	if err := st.Put("authorization", auth.ID, auth); err != nil {
		t.Fatal(err)
	}
	return action, auth
}

func useAuthorization(t *testing.T, st *store.Store, auth model.Authorization) {
	t.Helper()
	if err := st.Tx(func(tx *sql.Tx) error {
		_, err := st.UseAuthorization(tx, auth.ID, auth.ContentHash, "2026-01-01T00:00:00.000000000Z")
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestUsedAuthorizationStaysUsed(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		_, auth := approvedAction(t, st)
		useAuthorization(t, st, auth)
		// Someone signs the approval that they read before it was used.
		signed, err := st.UpdateAuthorization(auth.ID, func(_ *sql.Tx, fresh *model.Authorization) error {
			fresh.SecondActorID = "second"
			return nil
		})
		if err != nil || !signed.Used || signed.SecondActorID != "second" {
			t.Fatalf("signed=%+v err=%v", signed, err)
		}
		if _, err := st.UpdateAuthorization("missing", nil); err == nil {
			t.Fatal("a missing approval was changed")
		}
		if _, err := st.VoidUnsentAction("missing", ""); err == nil {
			t.Fatal("a missing action was withdrawn")
		}
		_ = st.Close()
	}
}

func TestVoidingAnActionWithdrawsItsApproval(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		action, auth := approvedAction(t, st)
		if voided, err := st.VoidUnsentAction(action.ID, "changed"); err != nil || !voided {
			t.Fatalf("voided=%v err=%v", voided, err)
		}
		if err := st.Tx(func(tx *sql.Tx) error {
			_, err := st.UseAuthorization(tx, auth.ID, "h", "2026-01-01T00:00:00.000000000Z")
			return err
		}); err == nil {
			t.Fatal("a withdrawn approval was used")
		}
		_ = st.Close()
	}
}

func TestInterruptActionKeepsARecordedResult(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		for state, want := range map[model.ActionState]model.ActionState{
			model.ActionSent: model.ActionUnknown, model.ActionConfirmed: model.ActionConfirmed,
		} {
			id, receipt := ids.New("act"), ids.New("rcp")
			if err := st.Put("action", id, model.Action{ID: id, State: state}); err != nil {
				t.Fatal(err)
			}
			if err := st.InterruptAction(id, model.Receipt{ID: receipt, ActionID: id}); err != nil {
				t.Fatal(err)
			}
			action, _ := st.Get("action", id)
			saved, _ := st.Get("receipt", receipt)
			if action["state"] != string(want) || (saved != nil) != (state == model.ActionSent) {
				t.Fatalf("from %s: action=%v receipt=%v", state, action, saved)
			}
		}
		_ = st.Close()
	}
}

// Processes add one rule each to the configuration in force, all at once. Every
// rule whose activation was reported is in force at the end, and the versions
// form one chain.
func TestConcurrentActivationsKeepEachOther(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		domain := model.Domain{ID: ids.New("dom"), CurrentConfigurationID: ids.New("cfg")}
		if err := st.PutInForce(domain, model.Configuration{ID: domain.CurrentConfigurationID, DomainID: domain.ID, Version: 1}); err != nil {
			t.Fatal(err)
		}
		if err := st.PutInForce(domain, model.Configuration{ID: "other"}); err == nil {
			t.Fatal("the domain did not point at the configuration")
		}
		activate := func(own *store.Store, lesson model.Lesson) error {
			raw, err := own.Get("domain", domain.ID)
			if err != nil {
				return err
			}
			d, err := store.Decode[model.Domain](raw)
			if err != nil {
				return err
			}
			if raw, err = own.Get("configuration", d.CurrentConfigurationID); err != nil {
				return err
			}
			current, err := store.Decode[model.Configuration](raw)
			if err != nil {
				return err
			}
			next := model.Configuration{
				ID: ids.New("cfg"), DomainID: d.ID, Version: current.Version + 1, ParentID: current.ID,
				ActiveLessonIDs: append(slices.Clone(current.ActiveLessonIDs), lesson.ID),
			}
			d.CurrentConfigurationID = next.ID
			return own.ActivateConfiguration(d, lesson, next)
		}
		const writers, each = 4, 3
		var mu sync.Mutex
		var active, failures []string
		var wg sync.WaitGroup
		for w := 0; w < writers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				own, err := store.Open(dsn)
				if err != nil {
					mu.Lock()
					failures = append(failures, err.Error())
					mu.Unlock()
					return
				}
				defer own.Close()
				for i := 0; i < each; i++ {
					lesson := model.Lesson{ID: fmt.Sprintf("%s-%d-%d", domain.ID, w, i), DomainID: domain.ID, State: model.LessonActive}
					err := activate(own, lesson)
					for errs.IsConflict(err) {
						err = activate(own, lesson)
					}
					mu.Lock()
					if err != nil {
						failures = append(failures, err.Error())
					} else {
						active = append(active, lesson.ID)
					}
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		raw, err := st.Get("domain", domain.ID)
		if err != nil {
			t.Fatal(err)
		}
		raw, err = st.Get("configuration", fmt.Sprint(raw["current_configuration_id"]))
		if err != nil {
			t.Fatal(err)
		}
		final, err := store.Decode[model.Configuration](raw)
		_ = st.Close()
		if err != nil {
			t.Fatal(err)
		}
		slices.Sort(active)
		slices.Sort(final.ActiveLessonIDs)
		if len(failures) > 0 || len(active) != writers*each || final.Version != writers*each+1 || !slices.Equal(active, final.ActiveLessonIDs) {
			t.Fatalf("version %d\nreported %v\nin force %v\nfailures %v", final.Version, active, final.ActiveLessonIDs, failures)
		}
	}
}
