package engine

import (
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
)

func TestAReplyReplacesOnlyItsOwnAuthorsReport(t *testing.T) {
	f := openTrustFactory(t)
	d := defineTrustDomain(t, f, model.GovernanceHybrid, model.TrustLadderConfig{}, model.CriticConfig{})
	team := []model.SpecialistTemplate{{ID: "first-reader", Role: "reader", Prompt: "Read."}, {ID: "second-reader", Role: "reader", Prompt: "Read."}}
	policy := model.SpecialistPolicy{MaxSpecialists: 4, MaxTotalTokens: 10000, MaxCostUSD: 1, MaxConcurrency: 2}
	talk := &teamTalk{f: f, c: model.Case{ID: "c1", DomainID: d.ID}, d: d, policy: policy, call: specialistCall{DryRun: true}, left: 1,
		budget: &specialistBudget{policy: policy, started: time.Now()}}
	before := []model.SpecialistRun{{Agent: "first-reader", Role: "reader", Finding: "one"}, {Agent: "second-reader", Role: "reader", Finding: "two"}}
	outputs, runs := talk.settle(team, append([]model.SpecialistRun{}, before...), before, []model.TeamQuestion{{From: "coordinator", To: "second-reader", Question: "Sure?"}})
	if len(runs) != 3 || len(runs[2].Answers) != 1 {
		t.Fatalf("runs %+v", runs)
	}
	if outputs[0].Finding != "one" || outputs[1].ID != runs[2].ID {
		t.Fatalf("a reply replaced a teammate's report: %+v", outputs)
	}
}
