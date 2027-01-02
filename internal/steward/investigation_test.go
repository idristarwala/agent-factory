package steward

import (
	"context"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

const investigationDesign = `{"id":"open-scan","skill":"Investigate the tables.","tools":["query_sql","run_script"],"agents":[{"id":"scout","role":"scout","prompt":"Look.","tools":["query_sql"],"model_tier":"worker"}],"assumptions":[],"questions":[],"change":""}`

func TestInvestigationBuildNeedsNoLabeledCases(t *testing.T) {
	host := newFakeHost(&scriptedSteward{designs: []string{investigationDesign}})
	build, err := New(host).BuildSwarm(context.Background(), BuildSwarmInput{
		Goal: "Find unusual store sales", Mode: "investigation",
		Datasets: map[string][]map[string]any{"sales": {{"store_id": "S1", "qty": 4}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if build.Status != model.SwarmBuildReady || build.DomainID == "" {
		t.Fatalf("build %+v", build)
	}
	if !strings.Contains(build.Reason, "investigation") {
		t.Fatalf("reason %s", build.Reason)
	}
}

func TestInvestigationBuildFailsWhenTheRunFails(t *testing.T) {
	host := newFakeHost(&scriptedSteward{designs: []string{investigationDesign}})
	host.investigate = model.InvestigationRun{ID: "inv_fail", Status: model.InvestigationFailed}
	build, err := New(host).BuildSwarm(context.Background(), BuildSwarmInput{
		Goal: "Find unusual store sales", Mode: "investigation",
		Records: []map[string]any{{"qty": 4}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if build.Status != model.SwarmBuildFailed {
		t.Fatalf("failed investigation should fail the build: %+v", build)
	}
}

func TestInvestigationBuildNeedsDatasets(t *testing.T) {
	host := newFakeHost(&scriptedSteward{designs: []string{investigationDesign}})
	if _, err := New(host).BuildSwarm(context.Background(), BuildSwarmInput{Goal: "Find unusual store sales", Mode: "investigation"}); err == nil {
		t.Fatal("an investigation build without datasets should be refused")
	}
}

func TestDraftRefusesAnUnknownModelTier(t *testing.T) {
	_, err := parseStewardDraft(map[string]any{
		"skill": "Investigate.", "tools": []any{"query_sql"},
		"agents": []any{map[string]any{"id": "scout", "role": "scout", "prompt": "Look.", "tools": []any{"query_sql"}, "model_tier": "root"}},
	}, 3, []string{"query_sql"})
	if err == nil || !strings.Contains(err.Error(), "model tier") {
		t.Fatalf("unknown tier: %v", err)
	}
}
