package governance

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func TestNewDomainMode(t *testing.T) {
	memory := model.MemoryConfig{GovernanceMode: model.GovernanceHumanGoverned}
	for name, tc := range map[string]struct {
		domain model.Domain
		prev   *model.Domain
		want   string
	}{
		"new":                                     {want: model.GovernanceAutonomous},
		"new and hybrid":                          {domain: model.Domain{GovernanceMode: model.GovernanceHybrid}, want: model.GovernanceHybrid},
		"new and human governed":                  {domain: model.Domain{GovernanceMode: model.GovernanceHumanGoverned}, want: model.GovernanceHumanGoverned},
		"new with memory mode":                    {domain: model.Domain{Memory: memory}, want: model.GovernanceHumanGoverned},
		"new with person_required":                {domain: model.Domain{PersonRequired: &model.PersonRequired{}}, want: model.GovernanceHybrid},
		"new with deferred_policy":                {domain: model.Domain{DeferredPolicy: model.DeferredPolicy{Fallback: "deny"}}, want: model.GovernanceHybrid},
		"saved without a mode":                    {prev: &model.Domain{}, want: model.GovernanceHybrid},
		"saved as human governed":                 {prev: &model.Domain{GovernanceMode: model.GovernanceHumanGoverned}, want: model.GovernanceHumanGoverned},
		"saved as autonomous":                     {prev: &model.Domain{GovernanceMode: model.GovernanceAutonomous}, want: model.GovernanceAutonomous},
		"saved as autonomous, now needs a person": {domain: model.Domain{PersonRequired: &model.PersonRequired{}}, prev: &model.Domain{GovernanceMode: model.GovernanceAutonomous}, want: model.GovernanceHybrid},
		"saved as human governed, needs a person": {domain: model.Domain{PersonRequired: &model.PersonRequired{}}, prev: &model.Domain{GovernanceMode: model.GovernanceHumanGoverned}, want: model.GovernanceHumanGoverned},
		"saved, definition changes it":            {domain: model.Domain{GovernanceMode: model.GovernanceAutonomous}, prev: &model.Domain{}, want: model.GovernanceAutonomous},
	} {
		t.Run(name, func(t *testing.T) {
			tc.domain.GovernanceMode = NewDomainMode(tc.domain, tc.prev)
			if got := DomainGovernanceMode(tc.domain); got != tc.want {
				t.Fatalf("mode = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestHumanWaitsFollowTheMode(t *testing.T) {
	kinds := func(d model.Domain, ready bool) map[string]int {
		out := map[string]int{}
		for _, wait := range HumanWaits(d, ready, ready) {
			out[wait.What]++
		}
		return out
	}
	auto := kinds(model.Domain{GovernanceMode: model.GovernanceAutonomous}, true)
	if auto["tool call"] != 0 || auto["trust promotion"] != 0 || auto["new case"] != 0 {
		t.Fatalf("an autonomous domain lists waits of other modes: %v", auto)
	}
	if auto["answer"] == 0 || auto["outside action"] == 0 {
		t.Fatalf("the review queue is missing: %v", auto)
	}
	if human := kinds(model.Domain{GovernanceMode: model.GovernanceHumanGoverned}, true); human["tool call"] == 0 || human["new case"] == 0 {
		t.Fatalf("a human-governed domain misses its waits: %v", human)
	}
	held := model.Domain{GovernanceMode: model.GovernanceAutonomous, PersonRequired: &model.PersonRequired{Modes: []string{model.GovernanceAutonomous}}}
	if kinds(held, true)["answer"] != auto["answer"]+1 {
		t.Fatal("person_required in autonomous mode is not listed")
	}
}
