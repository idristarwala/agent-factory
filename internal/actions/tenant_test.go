package actions_test

import (
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/source"
	"github.com/idristarwala/agent-factory/internal/store"
	"github.com/idristarwala/agent-factory/internal/target"
)

func TestTenantExecuteUsesTheCallingFactoryStore(t *testing.T) {
	offline := providers.NewOffline()
	offline.DefaultAnswer = "complete"
	f, err := engine.Open(filepath.Join(t.TempDir(), "factory.db"), offline, clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })

	ready := func(fac *engine.Factory, item string) model.Action {
		t.Helper()
		d, _, err := fac.Define(engine.DefineInput{
			Goal:           "Decide whether a synthetic parcel record is complete",
			Authorities:    map[string][]string{"owner": {"decide", "act", "policy"}},
			People:         []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "decide", "policy"}}},
			AllowedAnswers: []string{"complete", "incomplete", "cannot_answer"},
			AllowedActions: []string{"mark_complete"},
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
		fake := target.NewFake()
		fake.State = map[string]any{"weight": 2}
		fac.RegisterTarget("fake", fake)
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
		if _, err := fac.Check(prop.ID, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := fac.Decide(prop.ID, "owner-1", "accept", "ok", ""); err != nil {
			t.Fatal(err)
		}
		action, preview, err := fac.Preview(c.ID, "fake", map[string]any{"mark": "complete"}, map[string]any{"weight": 2}, model.RestoredExactly, nil, "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fac.Authorize(preview.ID, "owner-1", 1, "", ""); err != nil {
			t.Fatal(err)
		}
		return action
	}

	_ = ready(f, "parcel-1")

	tenant := f.WithTenant(store.WithTenant(nil, "tenant-a"))
	action := ready(tenant, "parcel-a")
	receipt, err := tenant.Execute(action.ID, nil)
	if err != nil {
		t.Fatalf("tenant copy should execute its own action: %v", err)
	}
	if receipt.Outcome != model.ReceiptConfirmed {
		t.Fatalf("outcome %s", receipt.Outcome)
	}

	other := f.WithTenant(store.WithTenant(nil, "tenant-b"))
	if _, err := other.Execute(action.ID, nil); err == nil {
		t.Fatal("another tenant must not execute this action")
	}
}

func boolPtr(v bool) *bool { return &v }
