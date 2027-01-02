package store

import (
	"path/filepath"
	"testing"
	"time"
)

// Other processes leave a hold alone while its owner renews it, and the next
// reservation of the domain books it once the owner has stopped.
func TestRenewedHoldsAreNotAbandoned(t *testing.T) {
	path := filepath.Join(t.TempDir(), "holds.db")
	owner, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	other, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	id, err := owner.ReserveBudget("d", 4, 10)
	if err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Hour)
	if err := owner.renewOwnHolds(later); err != nil {
		t.Fatal(err)
	}
	if n, err := other.SettleAbandonedHolds(later.Add(time.Minute)); err != nil || n != 0 {
		t.Fatalf("settled %d %v", n, err)
	}
	if err := owner.renewOwnHolds(time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := other.ReserveBudget("d", 6, 10); err != nil {
		t.Fatal(err)
	}
	var status string
	if err := other.db.QueryRow(`SELECT status FROM reservations WHERE id = ?`, id).Scan(&status); err != nil || status != "abandoned" {
		t.Fatalf("status %q %v", status, err)
	}
}

// A hold made by an older version has no time. It gets one at the next start and
// is booked only if nobody settles it after that.
func TestHoldsFromAnOlderVersionGetTime(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "old.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.BudgetSnapshot("d", 10); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`UPDATE budget SET reserved = 4 WHERE domain_id = 'd'`,
		`INSERT INTO reservations(id, domain_id, amount, status, tenant_id) VALUES ('old', 'd', 4, 'reserved', '')`,
	} {
		if _, err := st.db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	if _, err := st.ReserveBudget("d", 1, 10); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		at   time.Time
		want int
	}{{now, 0}, {now.Add(time.Minute), 0}, {now.Add(time.Hour), 1}} {
		if n, err := st.SettleAbandonedHolds(step.at); err != nil || n != step.want {
			t.Fatalf("at %v settled %d %v, want %d", step.at, n, err, step.want)
		}
	}
}

func TestRenewalRestsWhenNoHoldIsOpen(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "rest.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	id, err := st.ReserveBudget("d", 1, 10)
	if err != nil {
		t.Fatal(err)
	}
	if st.holds.restIfIdle() {
		t.Fatal("renewal stopped while a hold is open")
	}
	if err := st.ReleaseBudget(id); err != nil {
		t.Fatal(err)
	}
	st.holds.mu.Lock()
	open := len(st.holds.open)
	st.holds.mu.Unlock()
	if open != 0 {
		t.Fatalf("%d holds still renewed", open)
	}
}
