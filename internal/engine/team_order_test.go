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

func TestStewardStillNamesCausesAfterACutOffReply(t *testing.T) {
	wrong := strings.Replace(goodDesign, "Parcels of 50 or more are big.", "Parcels are big from 80 up.", 1)
	m := &swarmModel{designs: []string{wrong, goodDesign}, soloLimit: 90, cutOff: true}
	f := stewardFactory(t, m)
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t)})
	if err != nil {
		t.Fatal(err)
	}
	if len(build.Rounds) < 2 || len(build.Rounds[0].Causes) != 1 {
		t.Fatalf("rounds %+v", build.Rounds)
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

func TestABrokenRedesignKeepsTheBestOne(t *testing.T) {
	wrong := strings.Replace(goodDesign, "Parcels of 50 or more are big.", "Parcels are big from 80 up.", 1)
	loop := strings.Replace(orderedDesign, `"after":[]`, `"after":["second-look"]`, 1)
	m := &swarmModel{designs: []string{wrong, loop, goodDesign}}
	f := stewardFactory(t, m)
	if _, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t)}); err != nil {
		t.Fatal(err)
	}
	if last := m.briefs[2]; !strings.Contains(last, "wait for each other") || !strings.Contains(last, "big from 80 up") || !strings.Contains(last, "the limit is too high") {
		t.Fatal("after a design that did not load, the steward lost the best one or its causes")
	}
}

const openDesign = `{"id":"sort-parcels","case_definition":"parcel","skill":"Parcels of 50 or more are big.","allowed_answers":["big","small"],"tools":[],
"agents":[{"id":"size-check","role":"size-check","prompt":"Read the size.","tools":[],"after":[]},{"id":"second-look","role":"second-look","prompt":"Check the size again.","tools":[],"after":[]}],"assumptions":[],"questions":[],"change":""}`

func TestAgentsAskAndAnswerOnTheBoard(t *testing.T) {
	m := &swarmModel{designs: []string{openDesign}, soloLimit: 90, teamLimit: 50}
	f := stewardFactory(t, m)
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t)})
	if err != nil {
		t.Fatal(err)
	}
	run := func(asks map[string]string) (engine.CaseResult, []string, []string) {
		m.mu.Lock()
		m.asks, m.teamRaws = asks, nil
		m.mu.Unlock()
		result, err := f.RunCase(build.DomainID, map[string]any{"size": 55.0})
		if err != nil {
			t.Fatal(err)
		}
		messages, err := f.ListBoard(result.CaseID)
		if err != nil {
			t.Fatal(err)
		}
		var kinds []string
		for _, msg := range messages {
			if msg.Kind == model.BoardKindQuestion || msg.Kind == model.BoardKindReply {
				kinds = append(kinds, msg.AuthorID+" "+msg.Kind)
			}
		}
		return result, kinds, m.teamRaws
	}

	// Agents with nothing to ask cost no extra call.
	if _, kinds, raws := run(nil); len(raws) != 2 || len(kinds) != 0 {
		t.Fatalf("a quiet team made %d calls and posted %v", len(raws), kinds)
	}

	result, kinds, raws := run(map[string]string{"size-check": `{"to":"@second-look","question":"Is the size in centimetres?"}`})
	if len(raws) != 3 || strings.Join(kinds, ", ") != "size-check question, second-look reply" {
		t.Fatalf("%d calls, board %v", len(raws), kinds)
	}
	if strings.Contains(raws[0]+raws[1], "case board with everyone") {
		t.Fatal("an agent saw the others before it formed its own view")
	}
	woken := raws[2]
	for _, want := range []string{"You are specialist second-look", "size-check: Is the size in centimetres?", "Report from size-check: size read by size-check", "Your teammates: size-check"} {
		if !strings.Contains(woken, want) {
			t.Fatalf("the woken agent did not see %q", want)
		}
	}
	if len(result.Reports) != 3 || result.Reports[2]["answers"] == nil {
		t.Fatalf("the first opinion or the reply is not on record: %v", result.Reports)
	}

	// Two agents that keep asking each other stop at the cap.
	_, _, raws = run(map[string]string{"size-check": `{"to":"second-look","question":"Sure?"}`, "second-look": `{"to":"size-check","question":"Sure?"}`})
	if len(raws) != 6 {
		t.Fatalf("%d calls, want 2 reports and 2 rounds of 2 replies", len(raws))
	}
	// Nobody wakes for a question to a stranger or to oneself.
	if _, kinds, raws = run(map[string]string{"size-check": `{"to":"ghost","question":"Hello?"},{"to":"size-check","question":"Hello me?"}`}); len(raws) != 2 || len(kinds) != 0 {
		t.Fatalf("%d calls, board %v", len(raws), kinds)
	}
}
