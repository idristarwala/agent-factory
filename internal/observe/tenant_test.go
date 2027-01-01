package observe_test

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

func TestTenantObserveUsesTheCallingFactoryStore(t *testing.T) {
	offline := providers.NewOffline()
	offline.DefaultAnswer = "complete"
	f, err := engine.Open(filepath.Join(t.TempDir(), "factory.db"), offline, clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })

	d, _, err := f.Define(engine.DefineInput{
		Goal:           "Decide whether a synthetic parcel record is complete",
		Authorities:    map[string][]string{"owner": {"decide", "act", "policy"}},
		People:         []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "decide", "policy"}}},
		AllowedAnswers: []string{"complete", "incomplete", "cannot_answer"},
		CaseDefinition: "parcel", Risk: "low", SpendingLimit: 50,
		Sources: []map[string]any{{"name": "weight"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	src := source.NewMemory()
	src.Put("parcel-1", source.Lookup{Name: "weight", Status: model.EvidencePresent, Value: 2, Sensitivity: model.SensitivityInternal})
	f.RegisterSource(d.ID, src)
	if _, err := f.Admit(d.ID, "parcel-1", nil, ""); err != nil {
		t.Fatal(err)
	}

	tenant := f.WithTenant(store.WithTenant(nil, "tenant-a"))
	td, _, err := tenant.Define(engine.DefineInput{
		Goal:           "Decide whether a synthetic parcel record is complete",
		Authorities:    map[string][]string{"owner": {"decide", "act", "policy"}},
		People:         []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "decide", "policy"}}},
		AllowedAnswers: []string{"complete", "incomplete", "cannot_answer"},
		CaseDefinition: "parcel", Risk: "low", SpendingLimit: 50,
		Sources: []map[string]any{{"name": "weight"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	tsrc := source.NewMemory()
	tsrc.Put("parcel-a", source.Lookup{Name: "weight", Status: model.EvidencePresent, Value: 3, Sensitivity: model.SensitivityInternal})
	tenant.RegisterSource(td.ID, tsrc)
	c, err := tenant.Admit(td.ID, "parcel-a", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	snap, err := tenant.Observe(c.ID, nil)
	if err != nil {
		t.Fatalf("tenant copy should observe its own case: %v", err)
	}
	if snap.CaseID != c.ID {
		t.Fatalf("snapshot case %s", snap.CaseID)
	}

	other := f.WithTenant(store.WithTenant(nil, "tenant-b"))
	if _, err := other.Observe(c.ID, nil); err == nil {
		t.Fatal("another tenant must not observe this case")
	}
}
