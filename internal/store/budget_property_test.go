package store_test

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/store"
)

// fuzzDatabases returns the databases that fuzz inputs run on. Every input uses
// records of its own, so they share a database and only the first one creates it.
func fuzzDatabases(t testing.TB) []string {
	out := []string{filepath.Join(t.TempDir(), "fuzz.db")}
	if dsn := os.Getenv("DATABASE_URL"); dsn != "" {
		out = append(out, dsn)
	}
	return out
}

// budgetModel is the plainest correct budget: a list of reservations in cents.
type budgetModel struct {
	limit, committed int
	held             map[string]int
}

func (m *budgetModel) reserved() int {
	sum := 0
	for _, amount := range m.held {
		sum += amount
	}
	return sum
}

// FuzzBudget runs any sequence of reserve, settle, refund, limit change and
// crash against the store, and compares every step with the model. Each step is
// two bytes: what to do, and with how much.
func FuzzBudget(f *testing.F) {
	f.Add([]byte{0, 60, 0, 60, 1, 0, 0, 60})                // the second reservation does not fit
	f.Add([]byte{0, 100, 3, 0, 3, 0, 0, 100, 0, 1})         // a refund counts once
	f.Add([]byte{0, 50, 1, 0, 1, 0, 3, 0, 0, 50, 0, 1})     // settling twice, then a refund
	f.Add([]byte{0, 50, 2, 90, 0, 20, 0, 10})               // it cost more than was reserved
	f.Add([]byte{0, 50, 4, 20, 0, 1, 4, 51, 0, 1, 0, 1})    // the limit falls below what is held
	f.Add([]byte{0, 40, 5, 0, 0, 60, 0, 1, 1, 0, 5, 0})     // a crash keeps reservations held
	f.Add([]byte{0, 100, 4, 200, 0, 100, 2, 0, 1, 1, 5, 0}) // a top-up makes room
	f.Add([]byte{6, 99, 0, 2, 0, 1, 6, 5, 0, 1})            // spending that was never reserved
	databases := fuzzDatabases(f)
	f.Fuzz(func(t *testing.T, steps []byte) {
		if len(steps) > 80 {
			steps = steps[:80]
		}
		for _, dsn := range databases {
			checkBudget(t, dsn, steps)
		}
	})
}

func checkBudget(t *testing.T, dsn string, steps []byte) {
	t.Helper()
	st, err := store.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	domain := ids.New("budget")
	want := budgetModel{limit: 100, held: map[string]int{}}
	var all []string
	cents := func(v int) float64 { return float64(v) / 100 }
	for i := 0; i+1 < len(steps); i += 2 {
		op, n := steps[i]%7, int(steps[i+1])
		pick := ""
		if len(all) > 0 {
			pick = all[n%len(all)]
		}
		amount, open := want.held[pick]
		switch op {
		case 0:
			fits := want.reserved()+want.committed+n <= want.limit
			id, err := st.ReserveBudget(domain, cents(n), cents(want.limit))
			if fits != (err == nil) {
				t.Fatalf("step %d: reserve %d: fits=%v err=%v model=%+v", i/2, n, fits, err, want)
			}
			if err == nil {
				want.held[id] = n
				all = append(all, id)
			}
		case 1, 2:
			if pick == "" {
				continue
			}
			spent := amount
			var actual *float64
			if op == 2 {
				spent = n
				value := cents(n)
				actual = &value
			}
			if err := st.SettleBudget(pick, actual); open != (err == nil) {
				t.Fatalf("step %d: settle: open=%v err=%v", i/2, open, err)
			}
			if open {
				want.committed += spent
				delete(want.held, pick)
			}
		case 3:
			if pick == "" {
				continue
			}
			if err := st.ReleaseBudget(pick); open != (err == nil) {
				t.Fatalf("step %d: release: open=%v err=%v", i/2, open, err)
			}
			delete(want.held, pick)
		case 4:
			want.limit = n
			if err := st.UpdateBudgetLimit(domain, cents(n)); err != nil {
				t.Fatal(err)
			}
		case 5:
			if err := st.Close(); err != nil {
				t.Fatal(err)
			}
			if st, err = store.Open(dsn); err != nil {
				t.Fatal(err)
			}
		case 6:
			want.committed += n
			if err := st.RecordSpending(domain, cents(n), cents(want.limit)); err != nil {
				t.Fatal(err)
			}
		}
		got, err := st.BudgetSnapshot(domain, cents(want.limit))
		if err != nil {
			t.Fatal(err)
		}
		if math.Abs(got["reserved"]-cents(want.reserved())) > 1e-9 || math.Abs(got["committed"]-cents(want.committed)) > 1e-9 {
			t.Fatalf("step %d (op %d, %d): store=%v model=%+v", i/2, op, n, got, want)
		}
	}
}

// Many processes reserve, settle and refund at the same time. The money held and
// spent never passes the limit, and the totals match what each of them was told.
func TestBudgetNeverPassesTheLimitUnderConcurrency(t *testing.T) {
	for _, dsn := range backends(t) {
		domain := ids.New("budget")
		const limit = 10
		var mu sync.Mutex
		var spent, held float64
		var failures []string
		fail := func(format string, args ...any) {
			mu.Lock()
			defer mu.Unlock()
			failures = append(failures, fmt.Sprintf(format, args...))
		}
		var wg sync.WaitGroup
		for worker := 0; worker < 4; worker++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				st, err := store.Open(dsn)
				if err != nil {
					fail("open: %v", err)
					return
				}
				defer st.Close()
				for i := 0; i < 8; i++ {
					id, err := st.ReserveBudget(domain, 1, limit)
					if snap, snapErr := st.BudgetSnapshot(domain, limit); snapErr != nil || snap["used"] > limit {
						fail("used %v of %d (%v)", snap["used"], limit, snapErr)
					}
					if err != nil {
						continue
					}
					switch (worker + i) % 4 {
					case 0:
						err = st.SettleBudget(id, nil)
						mu.Lock()
						spent++
						mu.Unlock()
					case 1:
						mu.Lock()
						held++
						mu.Unlock()
					default:
						err = st.ReleaseBudget(id)
					}
					if err != nil {
						fail("finish: %v", err)
					}
				}
			}()
		}
		wg.Wait()
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		snap, err := st.BudgetSnapshot(domain, limit)
		_ = st.Close()
		if err != nil {
			t.Fatal(err)
		}
		if len(failures) > 0 || snap["committed"] != spent || snap["reserved"] != held {
			t.Fatalf("store=%v spent=%v held=%v failures=%v", snap, spent, held, failures)
		}
	}
}

// The same reservation is settled and refunded by several processes at once.
// Exactly one of them wins, so the money is never counted twice.
func TestReservationFinishesOnce(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		domain := ids.New("budget")
		id, err := st.ReserveBudget(domain, 3, 10)
		if err != nil {
			t.Fatal(err)
		}
		var mu sync.Mutex
		settled, released := 0, 0
		var wg sync.WaitGroup
		for worker := 0; worker < 6; worker++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				own, err := store.Open(dsn)
				if err != nil {
					return
				}
				defer own.Close()
				if worker%2 == 0 {
					err = own.SettleBudget(id, nil)
				} else {
					err = own.ReleaseBudget(id)
				}
				mu.Lock()
				defer mu.Unlock()
				if err == nil && worker%2 == 0 {
					settled++
				} else if err == nil {
					released++
				}
			}()
		}
		wg.Wait()
		snap, err := st.BudgetSnapshot(domain, 10)
		_ = st.Close()
		if err != nil {
			t.Fatal(err)
		}
		if settled+released != 1 || snap["reserved"] != 0 || snap["committed"] != float64(3*settled) {
			t.Fatalf("settled=%d released=%d store=%v", settled, released, snap)
		}
	}
}
