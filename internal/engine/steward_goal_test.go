package engine_test

import (
	"context"
	"math"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
)

// fewParcels keeps these builds short. Half of them are on each side of 50.
func fewParcels(t *testing.T) []engine.LabeledCase {
	t.Helper()
	var few []engine.LabeledCase
	for i, item := range parcels(t) {
		if i%3 == 1 {
			few = append(few, item)
		}
	}
	return few
}

func TestABuildSaysWhenTheGoalIsNotMet(t *testing.T) {
	poor := strings.Replace(goodDesign, "Parcels of 50 or more are big.", "Parcels are big from 1000 up.", 1)
	rare := fewParcels(t)
	for i := range rare {
		rare[i].Expected = "small"
		if i%6 == 1 {
			rare[i].Expected = "big"
		}
	}
	for name, tt := range map[string]struct {
		m     *swarmModel
		cases []engine.LabeledCase
		met   *bool
		why   string
	}{
		"good":          {&swarmModel{designs: []string{goodDesign}, soloLimit: 50, teamLimit: 50}, fewParcels(t), new(true), "one agent runs"},
		"many mistakes": {&swarmModel{designs: []string{poor}}, fewParcels(t), new(false), "the goal is not met yet, because the held-back answers are"},
		"one answer":    {&swarmModel{designs: []string{poor}, soloLimit: 1000, teamLimit: 1000}, rare, new(false), `always answering "small" would get`},
		"untested":      {&swarmModel{designs: []string{goodDesign}, soloLimit: 50, teamLimit: 50}, fewParcels(t)[:3], nil, "one agent answers and the team waits"},
	} {
		t.Run(name, func(t *testing.T) {
			f := stewardFactory(t, tt.m)
			build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: tt.cases, MaxRounds: 1})
			if err != nil {
				t.Fatal(err)
			}
			if build.Status != model.SwarmBuildReady || !strings.Contains(build.Reason, tt.why) {
				t.Fatalf("%s: %s", build.Status, build.Reason)
			}
			if (build.GoalMet == nil) != (tt.met == nil) || tt.met != nil && *build.GoalMet != *tt.met {
				t.Fatalf("goal met %v: %s", build.GoalMet, build.Reason)
			}
			// The build is charged to its domain, to the cent.
			budget, err := f.BudgetSnapshot(build.DomainID)
			if err != nil || build.CostUSD <= 0 || math.Abs(budget["committed"]-build.CostUSD) > 1e-9 || budget["reserved"] != 0 {
				t.Fatalf("spent %v, budget %v, err %v", build.CostUSD, budget, err)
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

func TestDroppingATeamClosesItsGate(t *testing.T) {
	early := strings.Replace(goodDesign, "Parcels of 50 or more are big.", "Sort them.", 1)
	fixed := strings.Replace(goodDesign, "Parcels of 50 or more are big.", "Parcels are big from 50 up.", 1)
	m := &swarmModel{designs: []string{early}, soloLimit: 1000, teamLimit: 85}
	f := stewardFactory(t, m)
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: fewParcels(t), MaxRounds: 1})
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
