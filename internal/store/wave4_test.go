package store_test

import (
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/store"
)

func TestWave4IndexesAndPagination(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.Put("check", "chk-a", map[string]any{"id": "chk-a", "proposal_id": "prop-1"}); err != nil {
			t.Fatal(err)
		}
		if err := st.Put("check", "chk-b", map[string]any{"id": "chk-b", "proposal_id": "prop-2"}); err != nil {
			t.Fatal(err)
		}
		found, err := st.Find("check", "proposal_id", "prop-1")
		if err != nil || len(found) != 1 || found[0]["id"] != "chk-a" {
			t.Fatalf("%s find %#v %v", dsn, found, err)
		}
		page, err := st.List("check", 1, 0)
		if err != nil || len(page) != 1 {
			t.Fatalf("%s list %#v %v", dsn, page, err)
		}
		after, err := st.ListAfter("check", "chk-a", 10)
		if err != nil || len(after) != 1 || after[0]["id"] != "chk-b" {
			t.Fatalf("%s cursor %#v %v", dsn, after, err)
		}
		if err := st.RecordUsage("use-1", "dom", "worker", 3, 2, 0, 5, 0.5, "2026-01-01T00:00:00Z"); err != nil {
			t.Fatal(err)
		}
		totals, err := st.UsageTotals("dom")
		if err != nil || totals["total_tokens"] != 5 || totals["cost"] != 0.5 {
			t.Fatalf("%s usage %#v %v", dsn, totals, err)
		}
		if err := st.UpdateBudgetLimit("dom-limit", 3); err != nil {
			t.Fatal(err)
		}
		if err := st.UpdateBudgetLimit("dom-limit", 9); err != nil {
			t.Fatal(err)
		}
		snap, err := st.BudgetSnapshot("dom-limit", 9)
		if err != nil || snap["limit"] != 9 {
			t.Fatalf("%s limit update %#v %v", dsn, snap, err)
		}
		_ = st.Close()
		st, err = store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		found, err = st.Find("check", "proposal_id", "prop-1")
		if err != nil || len(found) != 1 {
			t.Fatalf("%s reopen find %#v %v", filepath.Base(dsn), found, err)
		}
		_ = st.Close()
	}
}

func TestRenewLeaseHonorsFencingToken(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		ok, err := st.RenewLease("missing", "tok", "2026-01-01T00:01:00Z")
		if err != nil || ok {
			t.Fatalf("missing lease renew ok=%v err=%v", ok, err)
		}
		_ = st.Close()
	}
}
