package engine_test

import (
	"context"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
)

func buildWithin(t *testing.T, m *swarmModel, limit float64) (*engine.Factory, model.SwarmBuild) {
	t.Helper()
	m.cost = 0.1
	f := stewardFactory(t, m)
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t), SpendingLimit: limit})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("limit %v: %s, %s, spent %v, rounds %d", limit, build.Status, build.Reason, build.CostUSD, len(build.Rounds))
	if build.CostUSD > limit {
		t.Fatalf("spent %v of %v", build.CostUSD, limit)
	}
	return f, build
}

func TestABuildStopsAtItsSpendingLimit(t *testing.T) {
	for name, limit := range map[string]float64{"during practice": 2, "during the held-back test": 6} {
		t.Run(name, func(t *testing.T) {
			f, build := buildWithin(t, &swarmModel{designs: []string{goodDesign}, soloLimit: 90, teamLimit: 50}, limit)
			if build.Status != model.SwarmBuildFailed || !strings.Contains(build.Reason, "spending limit") {
				t.Fatalf("%s: %s", build.Status, build.Reason)
			}
			practiced := len(build.Rounds) == 1 && build.Rounds[0].Practice != nil
			if practiced != (limit == 6) {
				t.Fatalf("the limit was reached at the wrong time: %+v", build.Rounds)
			}
			if _, err := findDomain(f, "sort-parcels"); err == nil {
				t.Fatal("half a test chose a design")
			}
		})
	}
}

func TestABuildKeepsEnoughForItsFinalTest(t *testing.T) {
	wrong := strings.Replace(goodDesign, "Parcels of 50 or more are big.", "Parcels are big from 80 up.", 1)
	_, build := buildWithin(t, &swarmModel{designs: []string{wrong}}, 17)
	if build.Status != model.SwarmBuildReady || len(build.Rounds) != 1 || build.Single == nil || build.Single.Errors != 0 || build.Team.Errors != 0 {
		t.Fatalf("%+v", build)
	}
}

func TestAnImprovementThatRunsOutOfMoneyChangesNothing(t *testing.T) {
	early := strings.Replace(goodDesign, "Parcels of 50 or more are big.", "Parcels are big from 80 up.", 1)
	m := &swarmModel{designs: []string{early}}
	f := stewardFactory(t, m)
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t), SpendingLimit: 4})
	if err != nil {
		t.Fatal(err)
	}
	before, err := findDomain(f, build.DomainID)
	if err != nil {
		t.Fatal(err)
	}
	m.cost, m.designs = 0.6, []string{strings.Replace(goodDesign, "Parcels of 50 or more are big.", "Parcels are big from 50 up.", 1)}
	improved, err := f.ImproveSwarm(context.Background(), build.DomainID, "local")
	if err != nil {
		t.Fatal(err)
	}
	if improved.Status != model.SwarmBuildFailed || !strings.Contains(improved.Reason, "spending limit") || improved.CostUSD > 4 {
		t.Fatalf("%s: %s, spent %v", improved.Status, improved.Reason, improved.CostUSD)
	}
	after, err := findDomain(f, build.DomainID)
	if err != nil || after.CurrentConfigurationID != before.CurrentConfigurationID {
		t.Fatalf("the design changed: %v err %v", after.CurrentConfigurationID, err)
	}
}
