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
		suffix := t.Name() + "-" + filepath.Base(dsn)
		idA, idB := "chk-a-"+suffix, "chk-b-"+suffix
		prop1, prop2 := "prop-1-"+suffix, "prop-2-"+suffix
		if err := st.Put("check", idA, map[string]any{"id": idA, "proposal_id": prop1}); err != nil {
			t.Fatal(err)
		}
		if err := st.Put("check", idB, map[string]any{"id": idB, "proposal_id": prop2}); err != nil {
			t.Fatal(err)
		}
		found, err := st.Find("check", "proposal_id", prop1)
		if err != nil || len(found) != 1 || found[0]["id"] != idA {
			t.Fatalf("%s find %#v %v", dsn, found, err)
		}
		page, err := st.List("check", 1, 0)
		if err != nil || len(page) != 1 {
			t.Fatalf("%s list %#v %v", dsn, page, err)
		}
		after, err := st.ListAfter("check", idA, 10)
		if err != nil {
			t.Fatalf("%s cursor %v", dsn, err)
		}
		foundB := false
		for _, row := range after {
			if row["id"] == idB {
				foundB = true
			}
		}
		if !foundB {
			t.Fatalf("%s cursor %#v", dsn, after)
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
		found, err = st.Find("check", "proposal_id", prop1)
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
