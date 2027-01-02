package engine_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestABuiltTeamKeepsItsTierAndLimits(t *testing.T) {
	design := strings.Replace(goodDesign, `"owns":["answer"]`, `"model_tier":"steward","permissions":["read"],"limits":{"max_turns":9,"max_tokens":400000,"max_cost_usd":0.4,"max_wall_time_seconds":0}`, 1)
	refused := strings.Replace(design, `"model_tier":"steward"`, `"model_tier":"judge"`, 1)
	m := &swarmModel{designs: []string{refused, design}, soloLimit: 90, teamLimit: 50}
	f := stewardFactory(t, m)
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t), Team: engine.TeamLimits{Replies: 5, Rounds: 3, Agents: 6}})
	if err != nil {
		t.Fatal(err)
	}
	if first := build.Rounds[0].Error; !strings.Contains(first, `model tier "judge" is not allowed`) {
		t.Fatalf("the first round says %q", first)
	}
	d, err := findDomain(f, build.DomainID)
	if err != nil {
		t.Fatal(err)
	}
	agent, policy := d.Specialists[0], d.SpecialistPolicy
	if agent.ModelTier != "steward" || len(agent.Permissions) != 1 || agent.Limits == nil || agent.Limits.MaxTurns != 9 {
		t.Fatalf("agent %+v", agent)
	}
	if policy.MaxTotalTokens != 400000 || policy.MaxRounds != 3 || policy.MaxSpecialists != 6 {
		t.Fatalf("policy %+v", policy)
	}
	steward := &askedFor{Provider: f.Provider, purposes: map[string]int{}}
	f.Roles.Steward = steward
	if _, err := f.RunCase(d.ID, map[string]any{"size": 55.0}); err != nil {
		t.Fatal(err)
	}
	if steward.purposes[providers.PurposeFinding] == 0 {
		t.Fatal("the agent did not run on its tier")
	}
}

func TestAnAddedAgentKeepsAnAllowedTier(t *testing.T) {
	m := &swarmModel{designs: []string{goodDesign}, soloLimit: 90, teamLimit: 50, addAgent: true}
	f := stewardFactory(t, m)
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t)})
	if err != nil {
		t.Fatal(err)
	}
	d, err := findDomain(f, build.DomainID)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		asked, runsOn string
		allowed       []string
	}{{"steward", "steward", nil}, {"steward", "worker", []string{"worker"}}, {"judge", "worker", nil}} {
		d.SpecialistPolicy.AllowedModelTiers = tc.allowed
		if err := f.Store.Put("domain", d.ID, d); err != nil {
			t.Fatal(err)
		}
		m.addTier = tc.asked
		result, err := f.RunCase(d.ID, map[string]any{"size": 55.0})
		if err != nil {
			t.Fatal(err)
		}
		traces, err := f.ListSpecialistTraces(result.CaseID, "")
		if err != nil || len(traces) == 0 {
			t.Fatalf("traces %v, %v", traces, err)
		}
		got := ""
		for _, run := range traces[len(traces)-1].Runs {
			if run.Agent == "second-look" {
				got = run.ModelTier
			}
		}
		if got != tc.runsOn {
			t.Errorf("asked for %s with %v allowed, ran on %q", tc.asked, tc.allowed, got)
		}
	}
}

// The script finds the shifted region with SQL, a pattern tool and a forecast, and
// reads only the rows its part of the data holds.
func TestADiscoveryScriptUsesTheFactorysTools(t *testing.T) {
	f := openFactory(t)
	plan := map[string]any{
		"kind": "starlark", "measure": "sales_qty", "mechanism": "level_shift",
		"starlark": `
rows = call("query_sql", {"query": "SELECT region, sales_qty FROM records ORDER BY day"})
values = [r["sales_qty"] for r in rows if r["region"] == "north"]
shift = call("detect_changepoints", {"values": values})
ahead = call("forecast_series", {"values": values, "horizon": 2})
result = []
if shift and ahead:
    result = [{"mechanism": "level_shift", "slice": {"region": "north"}, "support": len(rows), "effect": values[-1] - values[0], "measure": "sales_qty"}]
`,
	}
	raw, _ := json.Marshal(plan)
	prov := &recordingDiscoveryProvider{handler: func(_ int, req providers.Request) (providers.Response, error) {
		if req.Purpose == "discovery_critic" {
			return providers.Response{Parsed: map[string]any{"blocked": []any{}}}, nil
		}
		return providers.Response{Text: string(raw), Parsed: plan}, nil
	}}
	f.Provider, f.Roles.Worker, f.Roles.Steward = prov, prov, prov
	d := defineDiscoveryDomain(t, f, model.PatternVocab{SliceKeys: []string{"region"}, Mechanisms: []string{"level_shift"}, Tasks: []string{"forecasting"}})
	var records []map[string]any
	for day := 0; day < 40; day++ {
		north := 10.0 + float64(day%3)
		if day >= 20 {
			north += 30
		}
		for region, qty := range map[string]float64{"north": north, "south": 10 + float64(day%3)} {
			records = append(records, map[string]any{"day": fmt.Sprintf("2026-03-%03d", day), "region": region, "sales_qty": qty})
		}
	}
	_, found, err := f.RunDiscoverySpecialist(context.Background(), d, engine.InvestigationRequest{Question: "What changed?", Measures: []string{"sales_qty"}}, records, "all")
	if err != nil {
		t.Fatal(err)
	}
	for _, hit := range found {
		if hit.Slice["region"] == "north" && hit.Mechanism == "level_shift" {
			return
		}
	}
	t.Fatalf("the script's finding is missing: %+v", found)
}
