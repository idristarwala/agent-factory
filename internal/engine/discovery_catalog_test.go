package engine

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/source"
)

type catalogSQLProvider struct{}

func (catalogSQLProvider) Name() string { return "catalog-sql" }

func (catalogSQLProvider) Complete(_ context.Context, req providers.Request) (providers.Response, error) {
	if req.Purpose != "discovery_specialist" {
		return providers.Response{Parsed: map[string]any{"answer": "complete"}}, nil
	}
	plan := map[string]any{
		"kind":    "sql",
		"sql":     "SELECT store_id, AVG(CAST(value AS REAL)) AS effect, COUNT(*) AS support FROM records GROUP BY store_id",
		"measure": "value",
	}
	return providers.Response{Parsed: plan}, nil
}

func TestInvestigationAndLessonReplicationCloseCatalogs(t *testing.T) {
	f, err := Open(filepath.Join(t.TempDir(), "factory.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })

	before := source.OpenCatalogs()
	d, _, err := f.Define(DefineInput{
		Goal: "find patterns", Authorities: map[string][]string{"owner": {"decide", "act", "policy"}},
		People: []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner"}}}, AllowedAnswers: []string{"yes", "no"}, AllowedActions: []string{"mark"},
		CaseDefinition: "row", Risk: "low", SpendingLimit: 50, HMax: 0.05, ExpertTimeLimit: 20,
		Sources: []map[string]any{{"name": "x"}}, Checks: []map[string]any{{"name": "format"}},
		PatternVocab: model.PatternVocab{SliceKeys: []string{"store_id"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	sqlProv := catalogSQLProvider{}
	f.Provider = sqlProv
	f.Roles.Worker = sqlProv
	records := gateRecords(12, 6)
	intake := false
	run, err := f.StartInvestigation(InvestigationRequest{
		DomainID: d.ID, Question: "which store differs?", Records: records,
		Measures: []string{"value"}, Swarm: true, Wait: true, MaxRounds: 1, Intake: &intake,
	})
	if err != nil {
		t.Fatal(err)
	}
	if run.Status == "" {
		t.Fatal("investigation did not finish")
	}
	if source.OpenCatalogs() != before {
		t.Fatalf("investigation left %d catalogs open", source.OpenCatalogs()-before)
	}

	schema, err := discoverySQLSchemaFrom(records)
	if err != nil {
		t.Fatal(err)
	}
	plan := DiscoveryQueryPlan{
		Kind: "sql", SQL: "SELECT store_id, AVG(CAST(value AS REAL)) AS effect, COUNT(*) AS support FROM records GROUP BY store_id",
		Measure: "value", SliceKeys: []string{"store_id"}, SQLSchema: schema,
	}
	cand := detectedPattern{Mechanism: "slice_difference", Slice: map[string]any{"store_id": "S2"}, Measure: "value", QueryKind: "sql", Query: plan.SQL, SQLSchema: schema}
	for i := 0; i < 20; i++ {
		if _, _, err := f.replicateDiscoveryHoldout(context.Background(), plan, cand, records, d, InvestigationRequest{Measures: []string{"value"}, GroupBy: []string{"store_id"}}); err != nil {
			t.Fatal(err)
		}
		if _, err := f.executeDiscoveryPlan(context.Background(), plan, d, InvestigationRequest{}, records); err != nil {
			t.Fatal(err)
		}
	}
	if source.OpenCatalogs() != before {
		t.Fatalf("lesson replication left %d catalogs open", source.OpenCatalogs()-before)
	}
}
