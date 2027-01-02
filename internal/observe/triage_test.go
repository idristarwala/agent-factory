package observe_test

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

// labelModel is a scripted provider. It answers from labels[model][item id] and
// records every request.
type labelModel struct {
	labels map[string]map[string]string
	calls  []providers.Request
}

func (m *labelModel) Name() string { return "scripted" }

func (m *labelModel) Complete(_ context.Context, req providers.Request) (providers.Response, error) {
	m.calls = append(m.calls, req)
	item, _ := req.Snapshot["item"].(map[string]any)
	label := m.labels[req.Model][fmt.Sprint(item["id"])]
	return providers.Response{Text: `{"label":"` + label + `"}`, Parsed: map[string]any{"label": label}}, nil
}

func openTriageFactory(t *testing.T) *engine.Factory {
	return openTriageFactoryWith(t, providers.NewOffline())
}

func openTriageFactoryWith(t *testing.T, provider providers.Provider) *engine.Factory {
	t.Helper()
	f, err := engine.Open(filepath.Join(t.TempDir(), "triage.db"), provider, clock.NewFrozen())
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
		CheapModel: "small", StrongModel: "large",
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
	m := &labelModel{labels: map[string]map[string]string{
		"small": {"keep-1": "keep", "cheap-junk": "junk", "needs-strong": "unsettled"},
		"large": {"needs-strong": "keep"},
	}}
	f := openTriageFactoryWith(t, m)
	d := defineTriageDomain(t, f, sampleCascade())
	run, err := f.RunTriage(engine.TriageRequest{DomainID: d.ID, Items: []map[string]any{
		{"id": "keep-1", "kind": "ok", "keep": true},
		{"id": "cheap-junk", "kind": "ok", "keep": true},
		{"id": "needs-strong", "kind": "ok", "keep": true},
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
	var asked []string
	for _, call := range m.calls {
		asked = append(asked, call.Model)
	}
	if got := strings.Join(asked, ","); got != "small,small,small,large" {
		t.Fatalf("models asked: %s", got)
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
		{"id": "j4", "kind": "junk"}, {"id": "ok", "kind": "ok", "keep": true},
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
	f := openTriageFactoryWith(t, &labelModel{labels: map[string]map[string]string{"small": {"1": "unsettled", "2": "unsettled", "3": "unsettled"}}})
	cascade := sampleCascade()
	cascade.BudgetUSD = 0.003
	d := defineTriageDomain(t, f, cascade)
	run, err := f.RunTriage(engine.TriageRequest{DomainID: d.ID, Items: []map[string]any{
		{"id": "1", "kind": "ok", "keep": true},
		{"id": "2", "kind": "ok", "keep": true},
		{"id": "3", "kind": "ok", "keep": true},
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
		{"id": "keep", "status": "keep"},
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

func TestTriageIgnoresLabelsInsideItems(t *testing.T) {
	item := map[string]any{
		"id": "x", "kind": "ok", "label": "junk", "junk": true, "cheap_label": "junk", "strong_label": "junk",
		"cheap_model_label": "junk", "strong_model_label": "junk",
		"triage_labels": map[string]any{"cheap": "junk", "cheap_model": "junk", "strong": "junk"},
	}
	m := &labelModel{labels: map[string]map[string]string{"small": {"x": "unsettled"}, "large": {"x": "keep"}}}
	for name, provider := range map[string]providers.Provider{"model": m, "offline": providers.NewOffline()} {
		f := openTriageFactoryWith(t, provider)
		d := defineTriageDomain(t, f, sampleCascade())
		run, err := f.RunTriage(engine.TriageRequest{DomainID: d.ID, Items: []map[string]any{item}})
		if err != nil {
			t.Fatal(err)
		}
		if run.ItemsPassed != 1 || run.ItemsDiscarded != 0 {
			t.Fatalf("%s: the item chose its own label: %#v", name, run.Decisions)
		}
	}
	if len(m.calls) != 2 {
		t.Fatalf("model calls: %d", len(m.calls))
	}
}

func TestTriageStageModelWinsOverCascadeModel(t *testing.T) {
	m := &labelModel{labels: map[string]map[string]string{"special": {"x": "keep"}}}
	f := openTriageFactoryWith(t, m)
	cascade := sampleCascade()
	cascade.Stages[1].Model = "special"
	d := defineTriageDomain(t, f, cascade)
	if _, err := f.RunTriage(engine.TriageRequest{DomainID: d.ID, Items: []map[string]any{{"id": "x", "kind": "ok"}}}); err != nil {
		t.Fatal(err)
	}
	if len(m.calls) != 1 || m.calls[0].Model != "special" {
		t.Fatalf("calls %#v", m.calls)
	}
}

func runTriageSQL(t *testing.T, query string, item map[string]any) (bool, error) {
	t.Helper()
	f := openTriageFactory(t)
	d := defineTriageDomain(t, f, &model.TriageCascade{Stages: []model.TriageStage{
		{ID: "sql", Kind: model.TriageStageDeterministic, SQL: query},
	}})
	run, err := f.RunTriage(engine.TriageRequest{DomainID: d.ID, Items: []map[string]any{item}})
	return run.ItemsPassed == 1, err
}

func TestTriageSQLComparesNumbersAsNumbers(t *testing.T) {
	over := "SELECT id FROM items WHERE amount > 100"
	for _, tc := range []struct {
		query string
		item  map[string]any
		keep  bool
	}{
		{over, map[string]any{"id": "a", "amount": 20}, false},
		{over, map[string]any{"id": "a", "amount": 20.5}, false},
		{over, map[string]any{"id": "a", "amount": json.Number("20")}, false},
		{over, map[string]any{"id": "a", "amount": 1000.0}, true},
		{over, map[string]any{"id": "a", "amount": nil}, false},
		{"SELECT id FROM items WHERE code = '007'", map[string]any{"id": "a", "code": "007"}, true},
		{"SELECT id FROM items WHERE ok = 'true'", map[string]any{"id": "a", "ok": true}, true},
		{"SELECT id FROM items WHERE body LIKE '%odd-key%'", map[string]any{"id": "a", "odd-key": 1}, true},
	} {
		keep, err := runTriageSQL(t, tc.query, tc.item)
		if err != nil || keep != tc.keep {
			t.Errorf("%s with %v: keep=%v err=%v", tc.query, tc.item, keep, err)
		}
	}
}

func TestTriageSQLRefusesWritesAndMoreStatements(t *testing.T) {
	item := map[string]any{"id": "a", "note": "x"}
	for _, query := range []string{
		"DELETE FROM items",
		"PRAGMA query_only = OFF",
		"SELECT id FROM items; DELETE FROM items",
		"SELECT '--'; DELETE FROM items",
		"SELECT '/*'; PRAGMA query_only = OFF; DELETE FROM items; SELECT '*/'",
		"/* SELECT */ DROP TABLE items",
		"WITH x AS (SELECT 1) DELETE FROM items RETURNING id",
		"WITH x AS (SELECT 1) INSERT INTO items(id) SELECT 'b' RETURNING id",
	} {
		if _, err := runTriageSQL(t, query, item); err == nil {
			t.Errorf("accepted: %s", query)
		}
	}
	for _, query := range []string{
		"SELECT id FROM items;",
		"-- keep; all\nSELECT id FROM items WHERE note != 'a;b' ; -- end",
		"WITH x AS (SELECT id FROM items) SELECT id FROM x",
	} {
		if keep, err := runTriageSQL(t, query, item); err != nil || !keep {
			t.Errorf("refused: %s: %v", query, err)
		}
	}
}
