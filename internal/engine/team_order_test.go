package engine_test

import (
	"context"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
)

const orderedDesign = `{"id":"sort-parcels","case_definition":"parcel","skill":"Parcels of 50 or more are big.","allowed_answers":["big","small"],"tools":[],
"agents":[{"id":"second-look","role":"second-look","prompt":"Check the size again.","tools":[],"after":["size-check"]},{"id":"size-check","role":"size-check","prompt":"Read the size.","tools":[],"after":[]}],"assumptions":[],"questions":[],"change":""}`

func TestAnAgentReadsTheReportsItWaitsFor(t *testing.T) {
	m := &swarmModel{designs: []string{orderedDesign}, soloLimit: 90, teamLimit: 50}
	f := stewardFactory(t, m)
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t)})
	if err != nil {
		t.Fatal(err)
	}
	if len(build.Agents) != 2 || len(build.Agents[0].After) != 1 || build.Agents[0].After[0] != "size-check" {
		t.Fatalf("the order was lost: %+v", build.Agents)
	}
	m.mu.Lock()
	m.teamRaws = nil
	m.mu.Unlock()
	result, err := f.RunCase(build.DomainID, map[string]any{"size": 55.0})
	if err != nil {
		t.Fatal(err)
	}
	if result.Answer != "big" || len(m.teamRaws) != 2 {
		t.Fatalf("answer %v from %d agents", result.Answer, len(m.teamRaws))
	}
	if strings.Contains(m.teamRaws[0], "reported before you") || !strings.Contains(m.teamRaws[0], "You are specialist size-check") {
		t.Fatal("the first agent did not start first")
	}
	if !strings.Contains(m.teamRaws[1], "Report from size-check: size read") {
		t.Fatal("the second agent did not get the report it waits for")
	}
	for _, trace := range result.Reports {
		if strings.Contains(asText(trace["agent"]), "second") && trace["report"] == nil {
			t.Fatal("the second agent left no report")
		}
	}
}

func asText(v any) string { text, _ := v.(string); return text }

func TestStewardRepairsAnImpossibleOrder(t *testing.T) {
	loop := strings.Replace(orderedDesign, `"after":[]`, `"after":["second-look"]`, 1)
	f := stewardFactory(t, &swarmModel{designs: []string{loop, orderedDesign}, soloLimit: 90, teamLimit: 50})
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t)})
	if err != nil {
		t.Fatal(err)
	}
	if build.Status != model.SwarmBuildReady || !strings.Contains(build.Rounds[0].Error, "wait for each other") {
		t.Fatalf("status %s rounds %+v", build.Status, build.Rounds)
	}
}

func TestStewardGetsEveryTryWithinItsBudget(t *testing.T) {
	wrong := strings.Replace(goodDesign, "Parcels of 50 or more are big.", "Parcels are big from 80 up.", 1)
	worse := strings.Replace(goodDesign, "Parcels of 50 or more are big.", "Parcels are big from 95 up.", 1)
	worse = strings.Replace(worse, `"change":""`, `"change":"raised the limit"`, 1)
	m := &swarmModel{designs: []string{wrong, worse, wrong}}
	f := stewardFactory(t, m)
	// Each case costs a few calls of 10 tokens, so this budget cannot pay for
	// three tries on all the practice cases.
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t), MaxTokens: 2000})
	if err != nil {
		t.Fatal(err)
	}
	if len(build.Rounds) != 3 {
		t.Fatalf("the steward got %d tries, want 3: %s", len(build.Rounds), build.Reason)
	}
	total := build.Rounds[0].Practice.Total
	if total < 8 || total >= build.PracticeCases || build.Rounds[1].Practice.Total != total || build.Rounds[2].Practice.Total != total {
		t.Fatalf("designs were tried on %d, %d and %d of %d cases", total, build.Rounds[1].Practice.Total, build.Rounds[2].Practice.Total, build.PracticeCases)
	}
	if len(build.Rounds[0].Causes) != 1 || !strings.Contains(m.briefs[1], "the limit is too high") {
		t.Fatal("the causes did not reach the redesign")
	}
	last := m.briefs[2]
	if !strings.Contains(last, "raised the limit") || !strings.Contains(last, "changes_that_did_not_help") || !strings.Contains(last, "big from 80 up") {
		t.Fatal("the third design did not start from the best one")
	}
	if len(m.studies) != 2 {
		t.Fatalf("mistakes were studied %d times, want once before each redesign", len(m.studies))
	}
}
