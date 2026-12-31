package engine_test

import (
	"context"
	"math"
	"os"
	"strings"
	"sync"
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
	// Adding many small prices leaves a rounding error.
	if build.CostUSD > limit+1e-9 {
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
			if build.Single != nil || build.Team != nil || build.TeamKept {
				t.Fatalf("a half-finished test was recorded: %+v", build)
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
	// First while the current design is checked on practice cases, then while it
	// is tested on held-back cases, under a limit the owner raised.
	fixed := strings.Replace(goodDesign, "Parcels of 50 or more are big.", "Parcels are big from 50 up.", 1)
	for _, limit := range []float64{4, 5.2} {
		used, err := f.BudgetSnapshot(before.ID)
		if err != nil {
			t.Fatal(err)
		}
		d := before
		d.SpendingLimit = limit + used["used"]
		if err := f.Store.Put("domain", d.ID, d); err != nil {
			t.Fatal(err)
		}
		m.cost, m.designs = 0.6, []string{fixed}
		if limit > 4 {
			m.cost, m.costOnceDesigned = 0.05, 0.6
		}
		improved, err := f.ImproveSwarm(context.Background(), build.DomainID, "local")
		if err != nil {
			t.Fatal(err)
		}
		if improved.Status != model.SwarmBuildFailed || !strings.Contains(improved.Reason, "spending limit") || improved.CostUSD > limit+0.6 {
			t.Fatalf("%s: %s, spent %v", improved.Status, improved.Reason, improved.CostUSD)
		}
		if limit > 4 && len(improved.Rounds) == 0 {
			t.Fatal("the limit was reached before the new design was tried")
		}
		if improved.Previous != nil || improved.Single != nil || improved.Team != nil {
			t.Fatalf("a half-finished test was recorded: %+v", improved)
		}
	}
	// Every attempt was charged to the domain, so it has nothing left to spend.
	d := before
	d.SpendingLimit = 0.5
	if err := f.Store.Put("domain", d.ID, d); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ImproveSwarm(context.Background(), d.ID, "local"); err == nil || !strings.Contains(err.Error(), "has used its spending limit") {
		t.Fatalf("an improvement started without money: %v", err)
	}
	after, err := findDomain(f, build.DomainID)
	if err != nil || after.CurrentConfigurationID != before.CurrentConfigurationID {
		t.Fatalf("the design changed: %v err %v", after.CurrentConfigurationID, err)
	}
}

// A fallback model is paid from the same budget, whichever way it is reached.
func TestAFallbackModelPaysFromTheBuildBudget(t *testing.T) {
	fallback := &swarmModel{soloLimit: 90, teamLimit: 50, cost: 0.1}
	stewardFactory(t, fallback)
	t.Setenv("AGENT_FACTORY_FALLBACK_PROVIDER", "openai-compatible")
	t.Setenv("AGENT_FACTORY_FALLBACK_BASE_URL", os.Getenv("OPENAI_COMPATIBLE_BASE_URL"))
	t.Setenv("AGENT_FACTORY_FALLBACK_API_KEY", "test")
	t.Setenv("AGENT_FACTORY_FALLBACK_MODEL", "test-model-fallback")
	alone := strings.Replace(goodDesign, `"agents":[{"id":"size-check","role":"size-check","prompt":"Read the size.","tools":["wire_money"],"owns":["answer"]}]`, `"agents":[]`, 1)
	f := stewardFactory(t, &swarmModel{designs: []string{alone}, down: true})
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t)[20:40], SpendingLimit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if build.Status != model.SwarmBuildFailed || !strings.Contains(build.Reason, "spending limit") || build.CostUSD < 0.5 || build.CostUSD > 1 {
		t.Fatalf("%s: %s, spent %v", build.Status, build.Reason, build.CostUSD)
	}
}

// Improvements that run side by side share what the domain has left.
func TestImprovementsShareTheDomainsMoney(t *testing.T) {
	early := strings.Replace(goodDesign, "Parcels of 50 or more are big.", "Parcels are big from 80 up.", 1)
	m := &swarmModel{designs: []string{early}}
	f := stewardFactory(t, m)
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: fewParcels(t), MaxRounds: 1})
	if err != nil {
		t.Fatal(err)
	}
	d, err := findDomain(f, build.DomainID)
	if err != nil {
		t.Fatal(err)
	}
	before, err := f.BudgetSnapshot(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	const price, left = 0.1, 2.0
	d.SpendingLimit = before["used"] + left
	if err := f.Store.Put("domain", d.ID, d); err != nil {
		t.Fatal(err)
	}
	m.cost = price
	var wg sync.WaitGroup
	costs := make([]float64, 3)
	for i := range costs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			improved, err := f.ImproveSwarm(context.Background(), d.ID, "local")
			if err != nil {
				t.Error(err)
			}
			costs[i] = improved.CostUSD
		}()
	}
	wg.Wait()
	after, err := f.BudgetSnapshot(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	spent, total := after["committed"]-before["committed"], costs[0]+costs[1]+costs[2]
	// The first call of each run has no known price yet, so it can go past the limit once.
	if spent > left+price*float64(len(costs))+1e-9 || spent < left/2 || math.Abs(spent-total) > 1e-9 || math.Abs(after["reserved"]) > 1e-9 {
		t.Fatalf("spent %v of %v, runs say %v, %v", spent, left, costs, after)
	}
}
