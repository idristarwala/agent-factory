package store_test

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"sync"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

func TestClaimWorkSucceedsAndCompletes(t *testing.T) {
	for _, dsn := range backends(t) {
		st, view := openTenantStore(t, dsn, "claim-complete")
		item := enqueueReady(t, view, "work-claim-"+filepath.Base(dsn)+"-"+t.Name())
		claimed, err := view.ClaimWork("worker-a", "fence-a", item.CreatedAt, "2099-01-01T00:00:00.000000000Z")
		if err != nil || claimed == nil || claimed.ID != item.ID {
			_ = st.Close()
			t.Fatalf("%s claim %#v %v", dsn, claimed, err)
		}
		ok, err := view.CompleteWork(claimed.ID, "fence-a", map[string]any{"ok": true})
		if err != nil || !ok {
			_ = st.Close()
			t.Fatalf("%s complete ok=%v err=%v", dsn, ok, err)
		}
		status, token := workRow(t, view, claimed.ID)
		_ = st.Close()
		if status != "done" || token != "fence-a" {
			t.Fatalf("%s after complete status=%s token=%s", dsn, status, token)
		}
	}
}

func TestHolderCanRenewFailAndDeadLetter(t *testing.T) {
	for _, dsn := range backends(t) {
		st, view := openTenantStore(t, dsn, "holder-ops")
		renewedUntil := "2099-01-01T00:01:00.000000000Z"
		item := enqueueReady(t, view, "work-holder-"+filepath.Base(dsn)+"-"+t.Name())
		claimed, err := view.ClaimWork("worker-a", "fence-a", item.CreatedAt, "2099-01-01T00:00:00.000000000Z")
		if err != nil || claimed == nil {
			_ = st.Close()
			t.Fatalf("%s claim %#v %v", dsn, claimed, err)
		}
		ok, err := view.RenewLease(claimed.ID, "fence-a", renewedUntil)
		if err != nil || !ok {
			_ = st.Close()
			t.Fatalf("%s renew ok=%v err=%v", dsn, ok, err)
		}
		got := workItem(t, view, claimed.ID)
		if got.Status != "leased" || got.FencingToken != "fence-a" || got.LeaseUntil != renewedUntil {
			_ = st.Close()
			t.Fatalf("%s after renew %#v", dsn, got)
		}

		nextAttempt := "2026-01-01T00:02:00.000000000Z"
		if err := view.FailWork(claimed.ID, "fence-a", nextAttempt); err != nil {
			_ = st.Close()
			t.Fatalf("%s fail: %v", dsn, err)
		}
		got = workItem(t, view, claimed.ID)
		if got.Status != "ready" || got.FencingToken != "" || got.NextAttemptAt != nextAttempt {
			_ = st.Close()
			t.Fatalf("%s after fail %#v", dsn, got)
		}

		reclaimed, err := view.ClaimWork("worker-b", "fence-b", nextAttempt, "2099-01-01T00:00:00.000000000Z")
		if err != nil || reclaimed == nil || reclaimed.ID != item.ID {
			_ = st.Close()
			t.Fatalf("%s reclaim %#v %v", dsn, reclaimed, err)
		}
		if err := view.DeadLetterWork(reclaimed.ID, "fence-b"); err != nil {
			_ = st.Close()
			t.Fatalf("%s dead-letter: %v", dsn, err)
		}
		got = workItem(t, view, claimed.ID)
		_ = st.Close()
		if got.Status != "dead" || got.FencingToken != "" {
			t.Fatalf("%s after dead-letter %#v", dsn, got)
		}
	}
}

func TestStaleWorkerCannotMutateReclaimedWork(t *testing.T) {
	for _, dsn := range backends(t) {
		st, view := openTenantStore(t, dsn, "stale-fence")
		item := enqueueReady(t, view, "work-stale-"+filepath.Base(dsn)+"-"+t.Name())
		now := "2026-01-01T00:00:00.000000000Z"
		claimed, err := view.ClaimWork("worker-a", "fence-a", now, "2026-01-01T00:00:01.000000000Z")
		if err != nil || claimed == nil {
			_ = st.Close()
			t.Fatalf("%s first claim %#v %v", dsn, claimed, err)
		}
		reclaimed, err := view.ClaimWork("worker-b", "fence-b", "2026-01-01T00:00:02.000000000Z", "2099-01-01T00:00:00.000000000Z")
		if err != nil || reclaimed == nil || reclaimed.ID != item.ID || reclaimed.FencingToken != "fence-b" {
			_ = st.Close()
			t.Fatalf("%s reclaim %#v %v", dsn, reclaimed, err)
		}

		ok, err := view.CompleteWork(item.ID, "fence-a", map[string]any{"stale": true})
		if err != nil || ok {
			_ = st.Close()
			t.Fatalf("%s stale complete ok=%v err=%v", dsn, ok, err)
		}
		if err := view.FailWork(item.ID, "fence-a", "2026-01-01T00:01:00.000000000Z"); err != nil {
			_ = st.Close()
			t.Fatalf("%s stale fail: %v", dsn, err)
		}
		if err := view.DeadLetterWork(item.ID, "fence-a"); err != nil {
			_ = st.Close()
			t.Fatalf("%s stale dead-letter: %v", dsn, err)
		}
		renewed, err := view.RenewLease(item.ID, "fence-a", "2099-01-01T00:00:00.000000000Z")
		if err != nil || renewed {
			_ = st.Close()
			t.Fatalf("%s stale renew ok=%v err=%v", dsn, renewed, err)
		}

		status, token := workRow(t, view, item.ID)
		_ = st.Close()
		if status != "leased" || token != "fence-b" {
			t.Fatalf("%s stale worker changed row status=%s token=%s", dsn, status, token)
		}
	}
}

func TestConcurrentStaleCompleteCannotOverwriteNewFence(t *testing.T) {
	for _, dsn := range backends(t) {
		st, view := openTenantStore(t, dsn, "concurrent-fence")
		item := enqueueReady(t, view, "work-concurrent-"+filepath.Base(dsn)+"-"+t.Name())
		now := "2026-01-01T00:00:00.000000000Z"
		claimed, err := view.ClaimWork("worker-a", "fence-a", now, "2026-01-01T00:00:01.000000000Z")
		if err != nil || claimed == nil {
			_ = st.Close()
			t.Fatalf("%s first claim %#v %v", dsn, claimed, err)
		}

		var wg sync.WaitGroup
		wg.Add(5)
		go func() {
			defer wg.Done()
			_, _ = view.ClaimWork("worker-b", "fence-b", "2026-01-01T00:00:02.000000000Z", "2099-01-01T00:00:00.000000000Z")
		}()
		go func() {
			defer wg.Done()
			_, _ = view.CompleteWork(item.ID, "fence-a", map[string]any{"stale": true})
		}()
		go func() {
			defer wg.Done()
			_ = view.FailWork(item.ID, "fence-a", "2026-01-01T00:01:00.000000000Z")
		}()
		go func() {
			defer wg.Done()
			_ = view.DeadLetterWork(item.ID, "fence-a")
		}()
		go func() {
			defer wg.Done()
			_, _ = view.RenewLease(item.ID, "fence-a", "2099-01-01T00:00:00.000000000Z")
		}()
		wg.Wait()

		got := workItem(t, view, item.ID)
		_ = st.Close()
		if got.FencingToken == "fence-b" && got.Status != "leased" {
			t.Fatalf("%s stale worker changed reclaimed row %#v", dsn, got)
		}
	}
}

func openTenantStore(t *testing.T, dsn, tenant string) (*store.Store, *store.Store) {
	t.Helper()
	st, err := store.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	view := st.For(store.WithTenant(context.Background(), tenant+"-"+filepath.Base(dsn)+"-"+t.Name()))
	return st, view
}

func enqueueReady(t *testing.T, st *store.Store, id string) model.WorkItem {
	t.Helper()
	item := model.WorkItem{ID: id, CaseID: "case-" + id, Kind: "advance", Status: "ready", CreatedAt: "2026-01-01T00:00:00.000000000Z"}
	if err := st.Tx(func(tx *sql.Tx) error { return st.EnqueueWork(tx, item) }); err != nil {
		t.Fatal(err)
	}
	return item
}

func workRow(t *testing.T, st *store.Store, id string) (status, token string) {
	t.Helper()
	item := workItem(t, st, id)
	return item.Status, item.FencingToken
}

func workItem(t *testing.T, st *store.Store, id string) model.WorkItem {
	t.Helper()
	items, err := st.ListWorkQueue("", 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		if item.ID == id {
			return item
		}
	}
	t.Fatal(fmt.Sprintf("work %s not found in %#v", id, items))
	return model.WorkItem{}
}
