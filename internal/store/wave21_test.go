package store_test

import (
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

func TestSchemaV21TrustAndCritic(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		version, err := st.SchemaVersion()
		if err != nil || version != store.CurrentSchemaVersion {
			t.Fatalf("schema %s %v", version, err)
		}
		rec := model.ToolTrustRecord{
			ID: "dom:worker:lookup", DomainID: "dom", AgentID: "worker", ToolName: "lookup",
			Tier: model.ToolTierNotYet, Successes: 2, UpdatedAt: "2026-01-01T00:00:00.000000000Z",
		}
		if err := st.PutToolTrust(rec); err != nil {
			t.Fatal(err)
		}
		got, err := st.GetToolTrust("dom", "worker", "lookup")
		if err != nil || got == nil || got.Successes != 2 {
			t.Fatalf("trust %#v %v", got, err)
		}
		change := model.ToolTierChange{ID: "tier-1", DomainID: "dom", AgentID: "worker", ToolName: "lookup", FromTier: model.ToolTierNotYet, ToTier: model.ToolTierAllowed, Reason: "clean", CreatedAt: "2026-01-01T00:00:00.000000000Z"}
		if err := st.PutTierChange(change); err != nil {
			t.Fatal(err)
		}
		review := model.CriticReview{ID: "crit-1", CaseID: "case-1", DomainID: "dom", ActionID: "act-1", Decision: model.CriticDecisionBlock, CreatedAt: "2026-01-01T00:00:00.000000000Z"}
		if err := st.PutCriticReview(review); err != nil {
			t.Fatal(err)
		}
		loaded, err := st.GetCriticReview("crit-1")
		if err != nil || loaded == nil || loaded.Decision != model.CriticDecisionBlock {
			t.Fatalf("critic %#v %v", loaded, err)
		}
		if err := st.Rollback(20); err != nil {
			t.Fatal(err)
		}
		if err := st.Migrate(); err != nil {
			t.Fatal(err)
		}
		_ = st.Close()
	}
}

func TestWave21TenantIsolation(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "tenant19.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	a := st.For(store.WithTenant(nil, "tenant-a"))
	b := st.For(store.WithTenant(nil, "tenant-b"))
	if err := a.PutToolTrust(model.ToolTrustRecord{DomainID: "dom", AgentID: "worker", ToolName: "lookup", Tier: model.ToolTierAllowed, UpdatedAt: "2026-01-01T00:00:00.000000000Z"}); err != nil {
		t.Fatal(err)
	}
	got, err := b.GetToolTrust("dom", "worker", "lookup")
	if err != nil {
		t.Fatal(err)
	}
	if got != nil {
		t.Fatalf("tenant b saw tenant a trust record: %#v", got)
	}
	if err := a.PutCriticReview(model.CriticReview{ID: "shared", CaseID: "c", DomainID: "dom", Decision: "allow", CreatedAt: "2026-01-01T00:00:00.000000000Z"}); err != nil {
		t.Fatal(err)
	}
	review, err := b.GetCriticReview("shared")
	if err != nil {
		t.Fatal(err)
	}
	if review != nil {
		t.Fatalf("tenant leak %#v", review)
	}
}
