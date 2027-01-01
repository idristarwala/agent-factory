package engine_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/source"
	"github.com/idristarwala/agent-factory/internal/store"
)

func supplierFromPattern(top map[string]any) string {
	switch slice := top["slice"].(type) {
	case map[string]any:
		dims, _ := slice["dimensions"].(map[string]any)
		return fmt.Sprint(dims["supplier"])
	default:
		raw, _ := json.Marshal(top["slice"])
		var parsed struct {
			Dimensions map[string]any `json:"dimensions"`
		}
		_ = json.Unmarshal(raw, &parsed)
		return fmt.Sprint(parsed.Dimensions["supplier"])
	}
}

func supplierDelayRecords() []map[string]any {
	var out []map[string]any
	n := 0
	for _, storeName := range []string{"north", "south", "east"} {
		for _, supplier := range []string{"acme", "delayco"} {
			for i := 0; i < 8; i++ {
				n++
				delay := 1.0 + float64(i%2)
				late := false
				if supplier == "delayco" {
					delay = 9.0 + float64(i%3)
					late = true
				}
				out = append(out, map[string]any{
					"id": fmt.Sprintf("d%d", n), "store": storeName, "supplier": supplier,
					"delay_days": delay, "late": late,
				})
			}
		}
	}
	return out
}

func TestInvestigationFindsPlantedSupplierDelay(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	run, err := f.StartInvestigation(engine.InvestigationRequest{
		DomainID: d.ID, Question: "what patterns explain late deliveries across this dataset?",
		Records: supplierDelayRecords(), Measures: []string{"delay_days", "late"}, GroupBy: []string{"supplier"}, Wait: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != model.InvestigationCompleted {
		t.Fatalf("status=%s err=%s", run.Status, run.Error)
	}
	if run.NoPattern || len(run.Patterns) == 0 {
		t.Fatalf("expected ranked patterns: %#v", run)
	}
	top := run.Patterns[0]
	if supplierFromPattern(top) != "delayco" {
		t.Fatalf("planted supplier slice should rank first: %#v", top)
	}
	if fmt.Sprint(top["mechanism"]) == "" {
		t.Fatal("mechanism is required")
	}
}

func TestInvestigationNoPatternOnUniformData(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	var records []map[string]any
	for i := 0; i < 30; i++ {
		records = append(records, map[string]any{"id": fmt.Sprintf("u%d", i), "store": "north", "delay_days": 2.0, "late": false})
	}
	run, err := f.StartInvestigation(engine.InvestigationRequest{
		DomainID: d.ID, Question: "any pattern?", Records: records, Measures: []string{"delay_days"}, GroupBy: []string{"store"}, Wait: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !run.NoPattern {
		t.Fatalf("uniform data should report no pattern: %#v", run.Patterns)
	}
}

func TestInvestigationRestartCancelBudgetAndEmpty(t *testing.T) {
	dir := t.TempDir()
	dsn := filepath.Join(dir, "factory.db")
	f, err := engine.Open(dsn, offline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	d := define(t, f)
	run, err := f.StartInvestigation(engine.InvestigationRequest{
		DomainID: d.ID, Question: "restart me", Records: supplierDelayRecords(), Measures: []string{"delay_days"}, GroupBy: []string{"supplier"}, Wait: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	f2, err := engine.Open(dsn, offline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	defer f2.Close()
	got, err := f2.GetInvestigation(run.ID)
	if err != nil || got.Status != model.InvestigationCompleted {
		t.Fatalf("restart recovery: %#v %v", got, err)
	}

	empty, err := f2.StartInvestigation(engine.InvestigationRequest{DomainID: d.ID, Question: "empty", Wait: true})
	if err != nil {
		t.Fatal(err)
	}
	if !empty.NoPattern {
		t.Fatalf("empty dataset: %#v", empty)
	}

	queued, err := f2.StartInvestigation(engine.InvestigationRequest{
		DomainID: d.ID, Question: "cancel me", Records: supplierDelayRecords(), Measures: []string{"delay_days"}, Wait: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	cancelled, err := f2.CancelInvestigation(queued.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cancelled.Status != model.InvestigationCancelled && cancelled.Status != model.InvestigationCompleted {
		t.Fatalf("cancel status=%s", cancelled.Status)
	}

	budget, err := f2.StartInvestigation(engine.InvestigationRequest{
		DomainID: d.ID, Question: "budget", Records: supplierDelayRecords(), Measures: []string{"delay_days"}, MaxWallMS: 1, Wait: true,
	})
	if err != nil && budget.Status != model.InvestigationBudget && budget.Status != model.InvestigationCompleted {
		t.Fatalf("budget: %#v %v", budget, err)
	}
}

func TestInvestigationTenantIsolation(t *testing.T) {
	f := openFactory(t)
	fa := f.WithTenant(store.WithTenant(nil, "tenant-a"))
	d := define(t, fa)
	run, err := fa.StartInvestigation(engine.InvestigationRequest{
		DomainID: d.ID, Question: "tenant a", Records: supplierDelayRecords(), Measures: []string{"delay_days"}, GroupBy: []string{"supplier"}, Wait: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	fb := f.WithTenant(store.WithTenant(nil, "tenant-b"))
	_, err = fb.GetInvestigation(run.ID)
	if err == nil {
		t.Fatal("cross-tenant investigation read must fail")
	}
}

func TestProposeStillRequiresSnapshot(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	c, err := f.Admit(d.ID, "parcel-1", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Propose(c.ID, ""); err == nil {
		t.Fatal("single-case Propose must still require a snapshot")
	}
}

func TestInvestigationLoadsNamedTablesAndRecordsSchema(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	run, err := f.StartInvestigation(engine.InvestigationRequest{
		DomainID: d.ID, Question: "do promoted sales differ?", Wait: true,
		Tables: map[string][]map[string]any{
			"sales": {
				{"id": "s1", "store_id": "S1", "sku_id": "K1", "qty": 9, "sold_on": "2026-03-02"},
				{"id": "s2", "store_id": "S1", "sku_id": "K1", "qty": 10, "sold_on": "2026-03-11"},
			},
			"promotions": {
				{"id": "p1", "store_id": "S1", "sku_id": "K1", "start_on": "2026-03-01", "end_on": "2026-03-07"},
			},
		},
		Measures: []string{"qty"}, GroupBy: []string{"store_id"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if run.SnapshotID == "" {
		t.Fatal("missing snapshot")
	}
}

func TestInvestigationLoadsPathAndSourceAboveBodyLimit(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	root := t.TempDir()
	t.Setenv("AGENT_FACTORY_ALLOWED_ROOT", root)
	path := filepath.Join(root, "sales.jsonl")
	var b strings.Builder
	rows := make([]map[string]any, 0, 30000)
	for i := 0; i < 30000; i++ {
		row := map[string]any{"id": fmt.Sprintf("r%d", i), "store_id": "S1", "qty": i, "note": strings.Repeat("x", 40)}
		rows = append(rows, row)
		raw, _ := json.Marshal(row)
		b.Write(raw)
		b.WriteByte('\n')
	}
	if b.Len() <= 2<<20 {
		t.Fatalf("fixture is only %d bytes", b.Len())
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	run, err := f.StartInvestigation(engine.InvestigationRequest{
		DomainID: d.ID, Question: "how many sales rows?", Wait: true, Paths: []string{"sales.jsonl"},
		Measures: []string{"qty"}, GroupBy: []string{"store_id"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if run.SnapshotID == "" {
		t.Fatal("missing snapshot")
	}

	mem := source.NewMemory()
	mem.Put("", source.Lookup{Name: "bulk", Status: model.EvidencePresent, Value: rows})
	f.RegisterSource(d.ID, mem)
	sourced, err := f.StartInvestigation(engine.InvestigationRequest{
		DomainID: d.ID, Question: "how many sourced rows?", Wait: true, Sources: []string{"bulk"},
		Measures: []string{"qty"}, GroupBy: []string{"store_id"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if sourced.SnapshotID == "" {
		t.Fatal("missing sourced snapshot")
	}
}

func TestInvestigationPostgresRestart(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	f, err := engine.Open(dsn, offline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	d := defineNamed(t, f, "inv-pg-"+fmt.Sprint(time.Now().UnixNano()))
	run, err := f.StartInvestigation(engine.InvestigationRequest{
		DomainID: d.ID, Question: "pg restart", Records: supplierDelayRecords(), Measures: []string{"delay_days"}, GroupBy: []string{"supplier"}, Wait: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	f2, err := engine.Open(dsn, offline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	defer f2.Close()
	got, err := f2.GetInvestigation(run.ID)
	if err != nil || got.ID != run.ID {
		t.Fatalf("postgres restart: %#v %v", got, err)
	}
}
