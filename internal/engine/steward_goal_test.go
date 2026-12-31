package engine_test

import (
	"context"
	"math"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
)

func TestABuildSaysWhenTheGoalIsNotMet(t *testing.T) {
	poor := strings.Replace(goodDesign, "Parcels of 50 or more are big.", "Parcels are big from 95 up.", 1)
	rare := parcels(t)
	for i := range rare {
		rare[i].Expected = "small"
		if i%10 == 0 {
			rare[i].Expected = "big"
		}
	}
	for name, tt := range map[string]struct {
		m     *swarmModel
		cases []engine.LabeledCase
		met   *bool
		why   string
	}{
		"good":          {&swarmModel{designs: []string{goodDesign}, soloLimit: 50, teamLimit: 50}, parcels(t), new(true), "one agent runs"},
		"many mistakes": {&swarmModel{designs: []string{poor}}, parcels(t), new(false), "the goal is not met yet, because the held-back answers are"},
		"one answer":    {&swarmModel{designs: []string{poor}, soloLimit: 1000, teamLimit: 1000}, rare, new(false), `always answering "small" would get`},
		"untested":      {&swarmModel{designs: []string{goodDesign}, soloLimit: 50, teamLimit: 50}, parcels(t)[:3], nil, "one agent answers and the team waits"},
	} {
		t.Run(name, func(t *testing.T) {
			f := stewardFactory(t, tt.m)
			build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: tt.cases})
			if err != nil {
				t.Fatal(err)
			}
			if build.Status != model.SwarmBuildReady || !strings.Contains(build.Reason, tt.why) {
				t.Fatalf("%s: %s", build.Status, build.Reason)
			}
			if (build.GoalMet == nil) != (tt.met == nil) || tt.met != nil && *build.GoalMet != *tt.met {
				t.Fatalf("goal met %v: %s", build.GoalMet, build.Reason)
			}
		})
	}
}

func TestShareCountsTheFieldsBesideNumbers(t *testing.T) {
	// Ten answers with a number and a name: every number is right, every name is wrong.
	score := model.SwarmScore{Total: 10, Fields: 20, FieldsCorrect: 10, Numbers: 10, NumbersExact: 10, Closeness: 10}
	if score.Share() != 0.5 {
		t.Fatalf("share %v", score.Share())
	}
	forecast := model.SwarmScore{Total: 10, Numbers: 10, Closeness: 9}
	if forecast.Share() != 0.9 {
		t.Fatalf("a close forecast got %v", forecast.Share())
	}
}

func TestABuildIsChargedToItsDomain(t *testing.T) {
	f, build := buildWithin(t, &swarmModel{designs: []string{goodDesign}, soloLimit: 50, teamLimit: 50}, 60)
	if build.Status != model.SwarmBuildReady {
		t.Fatal(build.Reason)
	}
	budget, err := f.BudgetSnapshot(build.DomainID)
	if err != nil || build.CostUSD <= 0 || math.Abs(budget["committed"]-build.CostUSD) > 1e-9 || budget["reserved"] != 0 {
		t.Fatalf("spent %v, budget %v, err %v", build.CostUSD, budget, err)
	}
}

func TestGoingBackToOneAgentClosesTheGate(t *testing.T) {
	early := strings.Replace(goodDesign, "Parcels of 50 or more are big.", "Sort them.", 1)
	fixed := strings.Replace(goodDesign, "Parcels of 50 or more are big.", "Parcels are big from 50 up.", 1)
	m := &swarmModel{designs: []string{early}, soloLimit: 95, teamLimit: 80}
	f := stewardFactory(t, m)
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t)})
	if err != nil || !build.TeamKept {
		t.Fatalf("%+v err %v", build, err)
	}
	d, _ := findDomain(f, build.DomainID)
	if d.BaselineGate == nil || d.BaselineGate.Fingerprint == "" || d.BaselineGate.Fingerprint != d.DomainVersion {
		t.Fatalf("gate %+v, version %q", d.BaselineGate, d.DomainVersion)
	}
	version := d.DomainVersion
	// The new instructions make one agent as good as the team.
	m.designs = []string{fixed}
	improved, err := f.ImproveSwarm(context.Background(), build.DomainID, "local")
	if err != nil || improved.TeamKept || improved.Previous == nil {
		t.Fatalf("%+v err %v", improved, err)
	}
	d, _ = findDomain(f, build.DomainID)
	if d.BaselineGate != nil || d.TeamMode != model.TeamSingle || d.RequestedTeamMode != model.TeamSingle || d.DomainVersion == version {
		t.Fatalf("gate %+v, mode %s, asked for %s, version %q", d.BaselineGate, d.TeamMode, d.RequestedTeamMode, d.DomainVersion)
	}
}

func TestABlankNumberStaysAnOptionalNumber(t *testing.T) {
	cases := parcels(t)
	for i := range cases {
		cases[i].Expected = map[string]any{"code": cases[i].ID, "weight": float64(i)}
	}
	cases[4].Expected = map[string]any{"code": cases[4].ID, "weight": ""}
	f := stewardFactory(t, &swarmModel{designs: []string{goodDesign}, fields: true})
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Read labels", Cases: cases, MaxRounds: 1})
	if err != nil {
		t.Fatal(err)
	}
	d, err := findDomain(f, build.DomainID)
	if err != nil {
		t.Fatalf("%s: %v", build.Reason, err)
	}
	for _, field := range d.AnswerFields {
		if field.Name == "weight" && (field.Type != "number" || field.Required) {
			t.Fatalf("field %+v", field)
		}
	}
}
