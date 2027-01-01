package decide_test

import (
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/source"
	"github.com/idristarwala/agent-factory/internal/store"
)

func TestTenantDecideUsesTheCallingFactoryStore(t *testing.T) {
	offline := providers.NewOffline()
	offline.DefaultAnswer = "complete"
	f, err := engine.Open(filepath.Join(t.TempDir(), "factory.db"), offline, clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })

	define := func(fac *engine.Factory, item string) (model.Domain, model.Proposal) {
		t.Helper()
		d, _, err := fac.Define(engine.DefineInput{
			Goal:           "Decide whether a synthetic parcel record is complete",
			Authorities:    map[string][]string{"owner": {"decide", "act", "policy"}},
			People:         []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "decide", "policy"}}},
			AllowedAnswers: []string{"complete", "incomplete", "cannot_answer"},
			CaseDefinition: "parcel", Risk: "low", SpendingLimit: 50,
			Sources: []map[string]any{{"name": "weight"}},
			Checks:  []map[string]any{{"name": "format"}, {"name": "allowed"}, {"name": "citations"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		src := source.NewMemory()
		src.Put(item, source.Lookup{Name: "weight", Status: model.EvidencePresent, Value: 2, Sensitivity: model.SensitivityInternal})
		fac.RegisterSource(d.ID, src)
		c, err := fac.AdmitCase(engine.AdmitOptions{DomainID: d.ID, ItemID: item, AutoAdvance: boolPtr(false)})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fac.Observe(c.ID, nil); err != nil {
			t.Fatal(err)
		}
		prop, err := fac.Propose(c.ID, "")
		if err != nil {
			t.Fatal(err)
		}
		return d, prop
	}

	_, original := define(f, "parcel-1")
	if _, err := f.Check(original.ID, nil); err != nil {
		t.Fatal(err)
	}

	tenant := f.WithTenant(store.WithTenant(nil, "tenant-a"))
	_, prop := define(tenant, "parcel-a")
	if _, err := tenant.Check(prop.ID, nil); err != nil {
		t.Fatalf("tenant copy should check its own proposal: %v", err)
	}
	dec, err := tenant.Decide(prop.ID, "owner-1", "accept", "ok", "")
	if err != nil {
		t.Fatalf("tenant copy should decide its own proposal: %v", err)
	}
	if dec.Verdict != "accept" {
		t.Fatalf("verdict %s", dec.Verdict)
	}

	other := f.WithTenant(store.WithTenant(nil, "tenant-b"))
	if _, err := other.Check(prop.ID, nil); err == nil {
		t.Fatal("another tenant must not check this proposal")
	}
}

func boolPtr(v bool) *bool { return &v }
