package store_test

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

func TestMemoryTablesRoundTripBothBackends(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		rec := model.MemoryRecord{
			ID: "mem-1-" + t.Name(), DomainID: "dom-1", Path: "/memories/proposals/a.md",
			Kind: model.MemoryKindProposal, Body: "candidate", TrustTier: model.TrustAgentProposed,
			CreatedAt: "2026-01-01T00:00:00.000000000Z", UpdatedAt: "2026-01-01T00:00:00.000000000Z",
			Quarantined: true,
		}
		if err := st.PutMemory(rec); err != nil {
			t.Fatal(err)
		}
		got, err := st.GetMemoryByPath("dom-1", rec.Path)
		if err != nil || got == nil || got.Body != "candidate" || !got.Quarantined {
			t.Fatalf("%s memory round trip: %#v %v", dsn, got, err)
		}
		if err := st.PutAntiPrecedent(model.AntiPrecedent{
			ID: "anti-1-" + t.Name(), DomainID: "dom-1", CaseID: "case-1", RejectedValue: "incomplete",
			Rationale: "wrong", CreatedAt: rec.CreatedAt,
		}); err != nil {
			t.Fatal(err)
		}
		antis, err := st.ListAntiPrecedents("dom-1")
		if err != nil || len(antis) == 0 {
			t.Fatalf("%s anti-precedents: %#v %v", dsn, antis, err)
		}
		if err := st.PutMemoryEmbedding(model.MemoryEmbedding{
			ID: "emb-1-" + t.Name(), DomainID: "dom-1", Vector: []float64{0.1, 0.2}, CreatedAt: rec.CreatedAt,
		}); err != nil {
			t.Fatal(err)
		}
		emb, err := st.GetMemoryEmbedding("emb-1-" + t.Name())
		if err != nil || emb == nil || len(emb.Vector) != 2 {
			t.Fatalf("%s embedding: %#v %v", dsn, emb, err)
		}
		_ = st.Close()
	}
}
