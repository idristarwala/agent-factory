package engine

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/domains"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/steward"
)

func TestScratchFactoriesLeaveTheLiveSourcesOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stock.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE stock (sku TEXT, qty INTEGER); INSERT INTO stock VALUES ('A1', 7);`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	t.Setenv("AGENT_FACTORY_SOURCE_DSN_SCRATCH", path)
	f, _ := openWave120W5(t)
	d := defineWave120W5(t, f, "")
	specs := []map[string]any{{"name": "qty", "kind": "sql", "dsn_env": "AGENT_FACTORY_SOURCE_DSN_SCRATCH", "query": "SELECT qty FROM stock WHERE sku = ?", "args": []any{"A1"}}}
	if err := f.bindDeclarativeSources(&domains.Domain{ID: d.ID, Sources: specs}, false); err != nil {
		t.Fatal(err)
	}
	live := f.Declaratives[d.ID]
	read := func() {
		t.Helper()
		if got := f.sourceFor(d.ID).Lookup("case", nil, "qty"); got.Status != model.EvidencePresent {
			t.Fatalf("live source: %#v", got)
		}
		if live.OpenConnections() != 1 {
			t.Fatal("the live source was closed")
		}
	}
	read()

	cases := []LabeledCase{{ID: "one", Input: map[string]any{"sku": "A1"}, Expected: "complete"}}
	if _, err := f.EvaluateLabeledCases(d.ID, "owner-1", "", "offline", cases); err != nil {
		t.Fatal(err)
	}
	if live.OpenConnections() != 1 {
		t.Fatal("a labeled evaluation closed the live source")
	}
	read()
	f.scoreRules(context.Background(), d, nil, []steward.Case(cases))
	if live.OpenConnections() != 1 {
		t.Fatal("rule scoring closed the live source")
	}
	read()

	scratch, cleanup, err := f.scratchEvalFactory(d, "offline")
	if err != nil {
		t.Fatal(err)
	}
	if err := scratch.bindDeclarativeSources(&domains.Domain{ID: d.ID, Sources: specs}, false); err != nil {
		t.Fatal(err)
	}
	if live.OpenConnections() != 1 {
		t.Fatal("rebinding in a scratch factory closed the live source")
	}
	own := scratch.Declaratives[d.ID]
	if got := scratch.sourceFor(d.ID).Lookup("case", nil, "qty"); got.Status != model.EvidencePresent || own.OpenConnections() != 1 {
		t.Fatalf("scratch source: %#v", got)
	}
	cleanup()
	if own.OpenConnections() != 0 {
		t.Fatal("the scratch factory left its own source open")
	}
	read()
}
