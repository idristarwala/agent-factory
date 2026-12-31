package engine_test

import (
	"context"
	"fmt"
	"math"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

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
	t.Run("during practice", func(t *testing.T) {
		f, build := buildWithin(t, &swarmModel{designs: []string{goodDesign}, soloLimit: 90, teamLimit: 50}, 2)
		if build.Status != model.SwarmBuildFailed || !strings.Contains(build.Reason, "spending limit") {
			t.Fatalf("%s: %s", build.Status, build.Reason)
		}
		if len(build.Rounds) == 1 && build.Rounds[0].Practice != nil {
			t.Fatalf("practice finished under a limit that should stop it: %+v", build.Rounds)
		}
		if build.Single != nil || build.Team != nil || build.TeamKept {
			t.Fatalf("a half-finished test was recorded: %+v", build)
		}
		if _, err := findDomain(f, "sort-parcels"); err == nil {
			t.Fatal("half a test chose a design")
		}
	})
	t.Run("before the held-back test", func(t *testing.T) {
		f, build := buildWithin(t, &swarmModel{designs: []string{goodDesign}, soloLimit: 90, teamLimit: 50}, 6)
		if build.Status != model.SwarmBuildReady || !strings.Contains(build.Reason, "not finally tested") {
			t.Fatalf("%s: %s", build.Status, build.Reason)
		}
		if !strings.Contains(build.Reason, "final test was skipped") {
			t.Fatalf("the skip was not recorded: %s", build.Reason)
		}
		if len(build.Rounds) != 1 || build.Rounds[0].Practice == nil {
			t.Fatalf("the scored design was lost: %+v", build.Rounds)
		}
		if build.Single != nil || build.Team != nil || build.GoalMet != nil {
			t.Fatalf("a skipped test was recorded as finished: %+v", build)
		}
		if _, err := findDomain(f, build.DomainID); err != nil {
			t.Fatal("the best design was not kept")
		}
	})
}

func TestAFinalTestIsSkippedWhenUnaffordable(t *testing.T) {
	f, build := buildWithin(t, &swarmModel{designs: []string{goodDesign}, soloLimit: 90, teamLimit: 50}, 6)
	if build.Status != model.SwarmBuildReady || build.Single != nil || !strings.Contains(build.Reason, "final test was skipped") || !strings.Contains(build.Reason, "not finally tested") {
		t.Fatalf("%s: %s", build.Status, build.Reason)
	}
	if _, err := findDomain(f, build.DomainID); err != nil {
		t.Fatal(err)
	}
}

func TestBudgetExhaustedMidRoundKeepsBestDesign(t *testing.T) {
	wrong := strings.Replace(goodDesign, "Parcels of 50 or more are big.", "Parcels are big from 80 up.", 1)
	// The first design is scored cheaply. The second design's practice costs more,
	// so the spending limit is reached in the middle of that round.
	m := &swarmModel{designs: []string{wrong, goodDesign, goodDesign}, soloLimit: 90, teamLimit: 90, cost: 0.1, costOnSecondDesign: 1}
	f := stewardFactory(t, m)
	const limit = 28.0
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t), SpendingLimit: limit, MaxRounds: 3})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%s: %s, spent %v, rounds %d", build.Status, build.Reason, build.CostUSD, len(build.Rounds))
	if build.CostUSD > limit+1 {
		t.Fatalf("spent %v of %v", build.CostUSD, limit)
	}
	scored, stopped := 0, false
	for _, round := range build.Rounds {
		if round.Practice != nil {
			scored++
		}
		if round.Error != "" && strings.Contains(round.Error, "spending limit") {
			stopped = true
		}
	}
	if scored == 0 || !stopped {
		t.Fatalf("the limit was not reached mid-round: scored %d rounds %+v reason %s", scored, build.Rounds, build.Reason)
	}
	if build.Status != model.SwarmBuildReady || build.DomainID == "" || !strings.Contains(build.Reason, "not finally tested") || !strings.Contains(build.Reason, "spending limit") {
		t.Fatalf("%s: %s", build.Status, build.Reason)
	}
	if build.Single != nil || build.Team != nil {
		t.Fatalf("a half-finished test was recorded: %+v", build)
	}
	if _, err := findDomain(f, build.DomainID); err != nil {
		t.Fatal("the best design was not kept")
	}
}

func TestAFinalTestShrinksWhenOnlyASubsetFits(t *testing.T) {
	wrong := strings.Replace(goodDesign, "Parcels of 50 or more are big.", "Parcels are big from 80 up.", 1)
	f, build := buildWithin(t, &swarmModel{designs: []string{wrong}, soloLimit: 90, teamLimit: 90}, 14)
	if build.Status != model.SwarmBuildReady || build.Single == nil || !strings.Contains(build.Reason, "final test used") {
		t.Fatalf("%s: %s", build.Status, build.Reason)
	}
	if build.Single.Total < 6 || build.Single.Total >= build.HeldOutCases {
		t.Fatalf("subset %d of %d", build.Single.Total, build.HeldOutCases)
	}
	if _, err := findDomain(f, build.DomainID); err != nil {
		t.Fatal(err)
	}
}

func TestCancelKeepsBestDesign(t *testing.T) {
	m := &swarmModel{designs: []string{goodDesign}, soloLimit: 90, teamLimit: 50, slow: 40 * time.Millisecond}
	f := stewardFactory(t, m)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan model.SwarmBuild, 1)
	go func() {
		build, err := f.BuildSwarm(ctx, engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t), MaxRounds: 2})
		if err != nil {
			t.Errorf("build: %v", err)
		}
		done <- build
	}()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		builds, err := f.ListSwarmBuilds("")
		if err != nil {
			t.Fatal(err)
		}
		if len(builds) > 0 {
			for _, round := range builds[0].Rounds {
				if round.Practice != nil {
					cancel()
					build := <-done
					if build.Status != model.SwarmBuildReady || !strings.Contains(build.Reason, "not finally tested") || !strings.Contains(build.Reason, "cancelled") {
						t.Fatalf("%s: %s", build.Status, build.Reason)
					}
					if build.Single != nil || build.Team != nil {
						t.Fatalf("a cancelled test was recorded: %+v", build)
					}
					if _, err := findDomain(f, build.DomainID); err != nil {
						t.Fatal("the best design was not kept")
					}
					return
				}
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	t.Fatal("the build never scored a design")
}

func TestCancelDuringALaterRoundKeepsTheEarlierDesign(t *testing.T) {
	wrong := strings.Replace(goodDesign, "Parcels of 50 or more are big.", "Parcels are big from 80 up.", 1)
	m := &swarmModel{designs: []string{wrong, goodDesign, goodDesign}, soloLimit: 90, teamLimit: 90, slow: 40 * time.Millisecond}
	f := stewardFactory(t, m)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan model.SwarmBuild, 1)
	go func() {
		build, err := f.BuildSwarm(ctx, engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t), MaxRounds: 3})
		if err != nil {
			t.Errorf("build: %v", err)
		}
		done <- build
	}()
	deadline := time.Now().Add(45 * time.Second)
	for time.Now().Before(deadline) {
		builds, err := f.ListSwarmBuilds("")
		if err != nil {
			t.Fatal(err)
		}
		if len(builds) > 0 && len(builds[0].Rounds) >= 1 && builds[0].Rounds[0].Practice != nil && strings.Contains(builds[0].Step, "Trying design 2") {
			cancel()
			build := <-done
			if build.Status != model.SwarmBuildReady || !strings.Contains(build.Reason, "not finally tested") || !strings.Contains(build.Reason, "cancelled") {
				t.Fatalf("%s: %s", build.Status, build.Reason)
			}
			if build.Single != nil || build.Team != nil || build.AsGiven != nil {
				t.Fatalf("a cancelled score was recorded: %+v", build)
			}
			if len(build.Rounds) < 1 || build.Rounds[0].Practice == nil {
				t.Fatalf("the first design was lost: %+v", build.Rounds)
			}
			if _, err := findDomain(f, build.DomainID); err != nil {
				t.Fatal("the earlier design was not kept")
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	t.Fatal("the second design never started")
}

func TestCancelDuringAnImprovementClearsHeldBackScores(t *testing.T) {
	early := strings.Replace(goodDesign, "Parcels of 50 or more are big.", "Parcels are big from 80 up.", 1)
	fixed := strings.Replace(goodDesign, "Parcels of 50 or more are big.", "Parcels are big from 50 up.", 1)
	m := &swarmModel{designs: []string{early}, soloLimit: 90, teamLimit: 90}
	f := stewardFactory(t, m)
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t), SpendingLimit: 40})
	if err != nil {
		t.Fatal(err)
	}
	before, err := findDomain(f, build.DomainID)
	if err != nil {
		t.Fatal(err)
	}
	m.designs, m.slow = []string{fixed, fixed, fixed}, 40*time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan model.SwarmBuild, 1)
	go func() {
		improved, err := f.ImproveSwarm(ctx, build.DomainID, "local")
		if err != nil {
			t.Errorf("improve: %v", err)
		}
		done <- improved
	}()
	deadline := time.Now().Add(45 * time.Second)
	for time.Now().Before(deadline) {
		builds, err := f.ListSwarmBuilds(build.DomainID)
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range builds {
			if item.Kind == "improve" && strings.HasPrefix(item.Step, "Testing") {
				cancel()
				improved := <-done
				if improved.Status != model.SwarmBuildReady || !strings.Contains(improved.Reason, "unchanged") || !strings.Contains(improved.Reason, "cancelled") {
					t.Fatalf("%s: %s", improved.Status, improved.Reason)
				}
				if improved.Previous != nil || improved.Single != nil || improved.Team != nil || improved.AsGiven != nil {
					t.Fatalf("a half-finished improvement test was recorded: %+v", improved)
				}
				after, err := findDomain(f, build.DomainID)
				if err != nil || after.CurrentConfigurationID != before.CurrentConfigurationID {
					t.Fatalf("the design changed: %v err %v", after.CurrentConfigurationID, err)
				}
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	t.Fatal("the improvement never started its held-back test")
}

func TestProviderFailureDuringAnImprovementTestClearsHeldBackScores(t *testing.T) {
	engine.AnswerWithoutWaiting(t)
	early := strings.Replace(goodDesign, "Parcels of 50 or more are big.", "Parcels are big from 80 up.", 1)
	fixed := strings.Replace(goodDesign, "Parcels of 50 or more are big.", "Parcels are big from 50 up.", 1)
	// The process-wide circuit breaker is keyed by model name, so each run
	// needs its own name after this test takes the provider down.
	m := &swarmModel{designs: []string{early}, soloLimit: 90, teamLimit: 90, model: fmt.Sprintf("test-model-improve-down-%d", time.Now().UnixNano())}
	f := stewardFactory(t, m)
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t), SpendingLimit: 40})
	if err != nil {
		t.Fatal(err)
	}
	before, err := findDomain(f, build.DomainID)
	if err != nil {
		t.Fatal(err)
	}
	m.designs, m.slow = []string{fixed, fixed, fixed}, 30*time.Millisecond
	done := make(chan model.SwarmBuild, 1)
	go func() {
		improved, err := f.ImproveSwarm(context.Background(), build.DomainID, "local")
		if err != nil {
			t.Errorf("improve: %v", err)
		}
		done <- improved
	}()
	deadline := time.Now().Add(45 * time.Second)
	for time.Now().Before(deadline) {
		builds, err := f.ListSwarmBuilds(build.DomainID)
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range builds {
			if item.Kind == "improve" && strings.HasPrefix(item.Step, "Testing") {
				m.mu.Lock()
				m.down = true
				m.mu.Unlock()
				improved := <-done
				if improved.Status != model.SwarmBuildReady || !strings.Contains(improved.Reason, "unchanged") {
					t.Fatalf("%s: %s", improved.Status, improved.Reason)
				}
				if improved.Previous != nil || improved.Single != nil || improved.Team != nil || improved.AsGiven != nil {
					t.Fatalf("a failed improvement test was recorded: %+v", improved)
				}
				after, err := findDomain(f, build.DomainID)
				if err != nil || after.CurrentConfigurationID != before.CurrentConfigurationID {
					t.Fatalf("the design changed: %v err %v", after.CurrentConfigurationID, err)
				}
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the improvement never started its held-back test")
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
	m := &swarmModel{designs: []string{early}, cost: 0.1}
	f := stewardFactory(t, m)
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t), SpendingLimit: 25})
	if err != nil {
		t.Fatal(err)
	}
	if build.Status != model.SwarmBuildReady {
		t.Fatalf("the first build did not finish: %s: %s", build.Status, build.Reason)
	}
	before, err := findDomain(f, build.DomainID)
	if err != nil {
		t.Fatal(err)
	}
	fixed := strings.Replace(goodDesign, "Parcels of 50 or more are big.", "Parcels are big from 50 up.", 1)
	// Remaining money is set from the measured spend, so a parallel call cannot
	// change whether the improvement starts. The first unknown-price call may
	// still run once; every later call is refused.
	for _, left := range []float64{0.05, 1.2} {
		used, err := f.BudgetSnapshot(before.ID)
		if err != nil {
			t.Fatal(err)
		}
		d := before
		d.SpendingLimit = used["used"] + left
		if err := f.Store.Put("domain", d.ID, d); err != nil {
			t.Fatal(err)
		}
		m.cost, m.designs, m.costOnceDesigned = 0.6, []string{fixed}, 0
		improved, err := f.ImproveSwarm(context.Background(), build.DomainID, "local")
		if err != nil {
			t.Fatal(err)
		}
		if improved.Status != model.SwarmBuildReady || !strings.Contains(improved.Reason, "unchanged") || !strings.Contains(improved.Reason, "spending limit") {
			t.Fatalf("%s: %s, spent %v", improved.Status, improved.Reason, improved.CostUSD)
		}
		if improved.CostUSD > left+0.6+1e-9 {
			t.Fatalf("spent %v of %v", improved.CostUSD, left)
		}
		if improved.Previous != nil || improved.Single != nil || improved.Team != nil {
			t.Fatalf("a half-finished test was recorded: %+v", improved)
		}
		after, err := findDomain(f, build.DomainID)
		if err != nil || after.CurrentConfigurationID != before.CurrentConfigurationID {
			t.Fatalf("the design changed: %v err %v", after.CurrentConfigurationID, err)
		}
	}
	used, err := f.BudgetSnapshot(before.ID)
	if err != nil {
		t.Fatal(err)
	}
	d := before
	d.SpendingLimit = used["used"]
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
	if build.CostUSD < 0.5 || build.CostUSD > 1 {
		t.Fatalf("spent %v of 1", build.CostUSD)
	}
	if build.Status == model.SwarmBuildFailed {
		if !strings.Contains(build.Reason, "spending limit") {
			t.Fatalf("%s: %s, spent %v", build.Status, build.Reason, build.CostUSD)
		}
		return
	}
	if build.Status != model.SwarmBuildReady || !strings.Contains(build.Reason, "not finally tested") || build.Single != nil {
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
