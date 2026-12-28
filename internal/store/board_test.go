package store_test

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

func TestCaseBoardAppendSeqAndParity(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		caseID := "case-board-" + t.Name() + dsn[len(dsn)-4:]
		first, err := st.AppendBoardMessage(model.CaseBoardMessage{
			ID: "brd-1-" + caseID, CaseID: caseID, AuthorID: "coordinator", AuthorRole: "coordinator",
			Mentions: []string{"matcher"}, EvidenceRefs: []string{"ev-1"}, Kind: model.BoardKindHandoff,
			Body: "handoff @matcher", TokenUsage: model.TokenUsage{TotalTokens: 0}, CreatedAt: "2026-01-01T00:00:00.000000000Z",
		})
		if err != nil {
			t.Fatalf("%s append: %v", dsn, err)
		}
		if first.Seq != 1 {
			t.Fatalf("%s first seq=%d", dsn, first.Seq)
		}
		second, err := st.AppendBoardMessage(model.CaseBoardMessage{
			ID: "brd-2-" + caseID, CaseID: caseID, AuthorID: "matcher", AuthorRole: "matcher",
			Kind: model.BoardKindFinding, Body: "found", CreatedAt: "2026-01-01T00:00:01.000000000Z",
		})
		if err != nil {
			t.Fatal(err)
		}
		if second.Seq != 2 {
			t.Fatalf("%s second seq=%d", dsn, second.Seq)
		}
		rows, err := st.ListBoardMessages(caseID)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != 2 || rows[0].Seq != 1 || rows[1].Mentions == nil {
			t.Fatalf("%s list=%#v", dsn, rows)
		}
		if err := st.MigrateDownV9(); err != nil {
			t.Fatalf("%s down: %v", dsn, err)
		}
		_ = st.Close()
		st, err = store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		var version string
		if err := st.DB().QueryRow(`SELECT value FROM meta WHERE key = 'schema_version'`).Scan(&version); err != nil {
			t.Fatal(err)
		}
		if version != store.CurrentSchemaVersion {
			t.Fatalf("%s schema_version=%s after reopen", dsn, version)
		}
		_ = st.Close()
	}
}
