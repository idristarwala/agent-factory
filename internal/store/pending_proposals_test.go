package store_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/store"
)

func TestPendingProposalsLeaveOutEndedAndReplacedWork(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		run := fmt.Sprint(time.Now().UnixNano())
		id := func(name string) string { return "pp-" + run + "-" + name }
		put := func(kind, name string, body map[string]any) {
			t.Helper()
			body["id"] = id(name)
			if err := st.Put(kind, id(name), body); err != nil {
				t.Fatal(err)
			}
		}
		addCase := func(name, condition, proposal string) {
			body := map[string]any{"condition": condition}
			if proposal != "" {
				body["proposal_id"] = id(proposal)
			}
			put("case", name, body)
		}
		addProposal := func(name, caseName string) {
			put("proposal", name, map[string]any{"case_id": id(caseName), "answer": "split"})
		}

		addCase("open", "waiting_for_person", "current")
		addProposal("current", "open")
		addProposal("replaced", "open")
		addCase("unlinked", "in_progress", "")
		addProposal("first", "unlinked")
		addProposal("no-case", "missing")
		for _, condition := range []string{"completed", "failed", "cancelled", "incomplete"} {
			addCase("case-"+condition, condition, "prop-"+condition)
			addProposal("prop-"+condition, "case-"+condition)
		}
		addCase("decided-case", "waiting_for_person", "decided")
		addProposal("decided", "decided-case")
		put("decision", "decision", map[string]any{"proposal_id": id("decided"), "verdict": "accept"})

		rows, total, err := st.PendingProposals(0, 0, "")
		if err != nil {
			t.Fatal(err)
		}
		if total != len(rows) {
			t.Fatalf("total=%d rows=%d", total, len(rows))
		}
		got := map[string]bool{}
		for _, row := range rows {
			got[fmt.Sprint(row["id"])] = true
		}
		for name, want := range map[string]bool{
			"current": true, "first": true, "no-case": true,
			"replaced": false, "prop-completed": false, "prop-failed": false, "prop-cancelled": false, "prop-incomplete": false, "decided": false,
		} {
			if got[id(name)] != want {
				t.Errorf("%s pending=%v, want %v", name, got[id(name)], want)
			}
		}
		_ = st.Close()
	}
}
