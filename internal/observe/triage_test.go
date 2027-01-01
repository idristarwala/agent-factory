package observe_test

import (
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func openTriageFactory(t *testing.T) *engine.Factory {
	t.Helper()
	f, err := engine.Open(filepath.Join(t.TempDir(), "triage.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func defineTriageDomain(t *testing.T, f *engine.Factory, cascade *model.TriageCascade) model.Domain {
	t.Helper()
	d, _, err := f.Define(engine.DefineInput{
		Goal: "Filter synthetic items", Examples: []map[string]any{{"id": "item-1"}},
		Authorities:    map[string][]string{"owner": {"decide", "act", "policy"}},
		People:         []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "decide", "policy"}}},
		AllowedAnswers: []string{"keep", "drop"}, AllowedActions: []string{"mark"},
		CaseDefinition: "item", Risk: "low", SpendingLimit: 50, HMax: 0.05,
		ExpertTimeLimit: 20, RandomReviewRate: engine.Float64Ptr(-1),
		TriageCascade: cascade,
	})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func sampleCascade() *model.TriageCascade {
	return &model.TriageCascade{
		AuditRate: 1, AuditSeed: 13, CheapCostUSD: 0.002, StrongCostUSD: 0.02,
		Stages: []model.TriageStage{
			{ID: "deterministic", Kind: model.TriageStageDeterministic, Rules: []model.TriageRule{{Field: "kind", Equals: "junk", Action: "discard"}}, Starlark: "keep = item.get(\"keep\", True)\n"},
			{ID: "cheap", Kind: model.TriageStageCheapModel, DiscardLabels: []string{"junk"}, SettleLabels: []string{"keep"}},
			{ID: "strong", Kind: model.TriageStageStrongModel},
		},
	}
}

func TestTriageRoutingEmptyAndAllDiscarded(t *testing.T) {
	f := openTriageFactory(t)
	d := defineTriageDomain(t, f, sampleCascade())
	empty, err := f.RunTriage(engine.TriageRequest{DomainID: d.ID, Items: nil})
	if err != nil {
		t.Fatal(err)
	}
	if empty.ItemsIn != 0 || empty.ItemsPassed != 0 || empty.TotalCostUSD != 0 {
		t.Fatalf("empty %#v", empty)
	}
	all, err := f.RunTriage(engine.TriageRequest{DomainID: d.ID, Items: []map[string]any{
		{"id": "a", "kind": "junk"}, {"id": "b", "kind": "junk"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if all.ItemsDiscarded != 2 || all.ItemsPassed != 0 {
		t.Fatalf("all discarded %#v", all)
	}
	if len(all.Stages) < 2 || all.Stages[1].In != 0 {
		t.Fatalf("cheap stage should see no items: %#v", all.Stages)
	}
}

func TestTriageCascadeUsesCheapThenStrong(t *testing.T) {
	f := openTriageFactory(t)
	d := defineTriageDomain(t, f, sampleCascade())
	run, err := f.RunTriage(engine.TriageRequest{DomainID: d.ID, Items: []map[string]any{
		{"id": "keep-1", "kind": "ok", "keep": true, "cheap_label": "keep"},
		{"id": "cheap-junk", "kind": "ok", "keep": true, "cheap_label": "junk"},
		{"id": "needs-strong", "kind": "ok", "keep": true, "cheap_label": "unsettled", "strong_label": "keep"},
		{"id": "starlark-drop", "kind": "ok", "keep": false},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if run.ItemsIn != 4 || run.ItemsPassed != 2 || run.ItemsDiscarded != 2 {
		t.Fatalf("routing %#v", run)
	}
	if run.Stages[0].Discarded != 1 {
		t.Fatalf("deterministic %#v", run.Stages[0])
	}
	if run.Stages[1].In != 3 || run.Stages[1].Discarded != 1 {
		t.Fatalf("cheap %#v", run.Stages[1])
	}
	if run.Stages[2].In != 1 {
		t.Fatalf("strong should see only unsettled items: %#v", run.Stages[2])
	}
	if run.TotalCostUSD <= 0 || run.StrongOnlyCostUSD <= run.TotalCostUSD {
		t.Fatalf("cost report %#v", run)
	}
}

func TestTriageAuditSampleSeededAndDiscardedOnly(t *testing.T) {
	f := openTriageFactory(t)
	cascade := sampleCascade()
	cascade.AuditRate = 0.5
	d := defineTriageDomain(t, f, cascade)
	items := []map[string]any{
		{"id": "j1", "kind": "junk"}, {"id": "j2", "kind": "junk"}, {"id": "j3", "kind": "junk"},
		{"id": "j4", "kind": "junk"}, {"id": "ok", "kind": "ok", "keep": true, "cheap_label": "keep"},
	}
	seed := int64(99)
	a, err := f.RunTriage(engine.TriageRequest{DomainID: d.ID, Items: items, AuditSeed: &seed})
	if err != nil {
		t.Fatal(err)
	}
	b, err := f.RunTriage(engine.TriageRequest{DomainID: d.ID, Items: items, AuditSeed: &seed})
	if err != nil {
		t.Fatal(err)
	}
	if len(a.AuditSample) == 0 || len(a.AuditSample) != len(b.AuditSample) {
		t.Fatalf("sample sizes %d %d", len(a.AuditSample), len(b.AuditSample))
	}
	for i := range a.AuditSample {
		if a.AuditSample[i].ItemID != b.AuditSample[i].ItemID {
			t.Fatalf("seeded sample drifted: %#v vs %#v", a.AuditSample, b.AuditSample)
		}
		if a.AuditSample[i].ItemID == "ok" {
			t.Fatal("audit sample included a kept item")
		}
	}
}

func TestTriageBudgetCapStopsCleanly(t *testing.T) {
	f := openTriageFactory(t)
	cascade := sampleCascade()
	cascade.BudgetUSD = 0.003
	d := defineTriageDomain(t, f, cascade)
	run, err := f.RunTriage(engine.TriageRequest{DomainID: d.ID, Items: []map[string]any{
		{"id": "1", "kind": "ok", "keep": true, "cheap_label": "unsettled"},
		{"id": "2", "kind": "ok", "keep": true, "cheap_label": "unsettled"},
		{"id": "3", "kind": "ok", "keep": true, "cheap_label": "unsettled"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != model.TriageStatusBudgetStopped || run.StopReason != "hard_budget_cap" {
		t.Fatalf("budget %#v", run)
	}
}

func TestTriageSQLFilterAndNoCascadeUnchanged(t *testing.T) {
	f := openTriageFactory(t)
	d := defineTriageDomain(t, f, &model.TriageCascade{
		AuditRate: 1, AuditSeed: 1,
		Stages: []model.TriageStage{
			{ID: "sql", Kind: model.TriageStageDeterministic, SQL: "SELECT id FROM items WHERE status = 'keep'"},
			{ID: "strong", Kind: model.TriageStageStrongModel},
		},
	})
	run, err := f.RunTriage(engine.TriageRequest{DomainID: d.ID, Items: []map[string]any{
		{"id": "keep", "status": "keep", "strong_label": "keep"},
		{"id": "drop", "status": "drop"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if run.ItemsPassed != 1 || run.ItemsDiscarded != 1 {
		t.Fatalf("sql %#v", run)
	}
	plain, _, err := f.Define(engine.DefineInput{
		Goal: "plain", AllowedAnswers: []string{"yes"}, CaseDefinition: "item",
		Risk: "low", SpendingLimit: 10, HMax: 0.1, ExpertTimeLimit: 5,
		Authorities: map[string][]string{"owner": {"decide", "policy"}},
		People:      []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.RunTriage(engine.TriageRequest{DomainID: plain.ID, Items: []map[string]any{{"id": "x"}}}); err == nil {
		t.Fatal("expected refuse when cascade is undeclared")
	}
	c, err := f.Admit(plain.ID, "item-1", nil, "")
	if err != nil || c.ID == "" {
		t.Fatalf("plain admit %#v %v", c, err)
	}
}
