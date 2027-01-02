package store_test

import (
	"math"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/store"
)

func openHolds(t *testing.T, dsn string) *store.Store {
	t.Helper()
	st, err := store.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func wantBudget(t *testing.T, st *store.Store, domain string, reserved, committed float64) {
	t.Helper()
	got, err := st.BudgetSnapshot(domain, 10)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(got["reserved"]-reserved) > 1e-9 || math.Abs(got["committed"]-committed) > 1e-9 {
		t.Fatalf("budget %v, want reserved %v committed %v", got, reserved, committed)
	}
}

func hold(t *testing.T, st *store.Store, domain string, amount float64) string {
	t.Helper()
	id, err := st.ReserveBudget(domain, amount, 10)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// A process stops during a call. Nobody settles its hold, so after a while the
// next process does, and does it once.
func TestAHoldOfAStoppedProcessIsBooked(t *testing.T) {
	for _, dsn := range backends(t) {
		domain := ids.New("budget")
		stopped := openHolds(t, dsn)
		hold(t, stopped, domain, 4)
		_ = stopped.Close()
		next := openHolds(t, dsn)
		if _, err := next.SettleAbandonedHolds(time.Now()); err != nil {
			t.Fatal(err)
		}
		wantBudget(t, next, domain, 4, 0)
		later := time.Now().Add(time.Hour)
		for range 2 {
			if _, err := next.SettleAbandonedHolds(later); err != nil {
				t.Fatal(err)
			}
			wantBudget(t, next, domain, 0, 4)
		}
	}
}

// Holds are larger than what calls cost, so the domain gets back what no call of
// this kind has cost so far.
func TestAnAbandonedHoldCostsWhatTheDearestCallDid(t *testing.T) {
	for _, dsn := range backends(t) {
		domain := ids.New("budget")
		stopped := openHolds(t, dsn)
		for _, cost := range []float64{0.5, 0.25} {
			if err := stopped.SettleBudget(hold(t, stopped, domain, 4), &cost); err != nil {
				t.Fatal(err)
			}
		}
		hold(t, stopped, domain, 4)
		_ = stopped.Close()
		next := openHolds(t, dsn)
		if _, err := next.SettleAbandonedHolds(time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		wantBudget(t, next, domain, 0, 1.25)
	}
}

// The owner was only asleep. Its own figure replaces the booked one.
func TestAnOwnerThatComesBackCorrectsTheBooking(t *testing.T) {
	for _, dsn := range backends(t) {
		domain := ids.New("budget")
		asleep, other := openHolds(t, dsn), openHolds(t, dsn)
		paid, free := hold(t, asleep, domain, 4), hold(t, asleep, domain, 3)
		if _, err := other.SettleAbandonedHolds(time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		wantBudget(t, other, domain, 0, 7)
		cost := 1.5
		if err := asleep.SettleBudget(paid, &cost); err != nil {
			t.Fatal(err)
		}
		if err := asleep.ReleaseBudget(free); err != nil {
			t.Fatal(err)
		}
		wantBudget(t, other, domain, 0, 1.5)
		if err := asleep.SettleBudget(paid, &cost); err == nil {
			t.Fatal("a hold was settled twice")
		}
	}
}

// A process never books its own holds, however long a call takes.
func TestARunningProcessKeepsItsHolds(t *testing.T) {
	for _, dsn := range backends(t) {
		domain := ids.New("budget")
		st := openHolds(t, dsn)
		hold(t, st, domain, 4)
		if _, err := st.SettleAbandonedHolds(time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		wantBudget(t, st, domain, 4, 0)
	}
}
