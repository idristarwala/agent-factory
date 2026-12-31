package store_test

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

func backends(t *testing.T) []string {
	t.Helper()
	out := []string{filepath.Join(t.TempDir(), "store.db")}
	if dsn := os.Getenv("DATABASE_URL"); dsn != "" {
		out = append(out, dsn)
	}
	return out
}

func TestSchemaVersionAndFieldDecisionRoundTrip(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		var version string
		if err := st.DB().QueryRow(`SELECT value FROM meta WHERE key = 'schema_version'`).Scan(&version); err != nil {
			t.Fatal(err)
		}
		if version != store.CurrentSchemaVersion {
			t.Fatalf("%s schema_version=%s", dsn, version)
		}
		id := "dec-fields-" + filepath.Base(dsn) + "-" + t.Name()
		body := map[string]any{
			"id": id, "proposal_id": "prop-1", "verdict": "accept",
			"confirmed_answer": map[string]any{"sale_price": 9.5},
			"field_decisions": []map[string]any{{
				"field": "sale_price", "verdict": "corrected", "corrected_value": 9.5,
				"reviewer_id": "owner-1", "rationale": "lower", "decided_at": "2026-01-01T00:00:00Z",
			}},
		}
		if err := st.Put("decision", id, body); err != nil {
			t.Fatal(err)
		}
		got, err := st.Get("decision", id)
		if err != nil {
			t.Fatal(err)
		}
		if got["confirmed_answer"] == nil || got["field_decisions"] == nil {
			t.Fatalf("%s missing structured decision fields: %#v", dsn, got)
		}
		_ = st.Close()
	}
}

func TestStoreRoundTripAndRestart(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		id := "c1-" + filepath.Base(dsn) + "-" + t.Name()
		if err := st.Put("case", id, map[string]any{"id": id, "condition": "in_progress"}); err != nil {
			t.Fatal(err)
		}
		_ = st.Close()
		st, err = store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		got, err := st.Get("case", id)
		if err != nil || got["id"] != id {
			t.Fatalf("%s restart %#v %v", dsn, got, err)
		}
		_ = st.Close()
	}
}

func TestBudgetNeverExceedsLimit(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		domainID := "dom-" + filepath.Base(dsn) + "-" + t.Name()
		var wg sync.WaitGroup
		for i := 0; i < 12; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, _ = st.ReserveBudget(domainID, 1, 5)
			}()
		}
		wg.Wait()
		snap, err := st.BudgetSnapshot(domainID, 5)
		if err != nil {
			t.Fatal(err)
		}
		if snap["used"] > 5 {
			t.Fatalf("%s used %v", dsn, snap["used"])
		}
		_ = st.Close()
	}
}

func TestSpendingIsRecordedPastTheLimit(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		domainID := "dom-" + filepath.Base(dsn) + "-" + t.Name()
		start, err := st.BudgetSnapshot(domainID, 5)
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := st.RecordSpending(domainID, 1, 5); err != nil {
					t.Errorf("%s: %v", dsn, err)
				}
			}()
		}
		wg.Wait()
		snap, err := st.BudgetSnapshot(domainID, 5)
		if err != nil || snap["committed"]-start["committed"] != 8 || snap["reserved"] != start["reserved"] {
			t.Fatalf("%s: %v, err %v", dsn, snap, err)
		}
		if _, err := st.ReserveBudget(domainID, 0, 5); err == nil {
			t.Fatalf("%s: more could be spent", dsn)
		}
		_ = st.Close()
	}
}

func TestClaimWorkDistinct(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.DB().Exec(`UPDATE work_queue SET status = 'done' WHERE status IN ('ready', 'leased')`); err != nil {
			t.Fatal(err)
		}
		prefix := fmt.Sprintf("work-%s-%s-%d-", filepath.Base(dsn), t.Name(), time.Now().UnixNano())
		for i := 0; i < 5; i++ {
			id := prefix + string(rune('a'+i))
			item := model.WorkItem{ID: id, CaseID: "c", Kind: "advance", Status: "ready", CreatedAt: "2026-01-01T00:00:00Z"}
			if err := st.Tx(func(tx *sql.Tx) error { return st.EnqueueWork(tx, item) }); err != nil {
				t.Fatal(err)
			}
		}
		seen := map[string]bool{}
		var mu sync.Mutex
		var wg sync.WaitGroup
		for i := 0; i < 5; i++ {
			wg.Add(1)
			go func(n int) {
				defer wg.Done()
				item, err := st.ClaimWork("w", "tok-"+string(rune('a'+n)), "2026-01-01T00:00:01Z", "2026-01-01T00:01:00Z")
				if err != nil || item == nil {
					return
				}
				mu.Lock()
				if seen[item.ID] {
					t.Errorf("job %s claimed twice", item.ID)
				}
				seen[item.ID] = true
				mu.Unlock()
			}(i)
		}
		wg.Wait()
		if len(seen) != 5 {
			t.Fatalf("%s claimed %d", dsn, len(seen))
		}
		_ = st.Close()
	}
}

func TestConcurrentSQLiteConnectionsRetryBusy(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "busy.db")
	setup, err := store.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	if err := setup.Put("case", "shared", map[string]any{"id": "shared", "n": 0}); err != nil {
		t.Fatal(err)
	}
	_ = setup.Close()

	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			st, err := store.Open(dsn)
			if err != nil {
				errs <- err
				return
			}
			defer st.Close()
			id := fmt.Sprintf("row-%d", i)
			if err := st.Put("case", id, map[string]any{"id": id, "n": i}); err != nil {
				errs <- err
				return
			}
			if _, err := st.Get("case", "shared"); err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
}

func TestCredentialsStoreHashesNotPlaintext(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		hash := "abc123hash"
		if err := st.PutCredential("owner-1", hash, "2026-01-01T00:00:00Z"); err != nil {
			t.Fatal(err)
		}
		got, err := st.ActorByTokenHash(hash)
		if err != nil || got != "owner-1" {
			t.Fatalf("%s lookup %#v %v", dsn, got, err)
		}
		plain, err := st.ActorByTokenHash("plaintext-token")
		if err != nil || plain != "" {
			t.Fatalf("%s plaintext leaked %#v %v", dsn, plain, err)
		}
		_ = st.Close()
	}
}
