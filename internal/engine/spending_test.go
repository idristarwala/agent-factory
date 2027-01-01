package engine_test

import (
	"context"
	"testing"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
)

func TestSpendingWithoutALimitIsChosenAndCounted(t *testing.T) {
	m := &swarmModel{designs: []string{goodDesign}, soloLimit: 90, teamLimit: 50, cost: 3}
	f := stewardFactory(t, m)
	in := engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t)}
	for _, bad := range []float64{-1, 5} {
		in.SpendingLimit, in.UnlimitedSpending = bad, bad > 0
		if _, err := f.BuildSwarm(context.Background(), in); err == nil {
			t.Fatalf("limit %v was accepted", bad)
		}
	}
	in.SpendingLimit, in.UnlimitedSpending = 0, true
	build, err := f.BuildSwarm(context.Background(), in)
	// Three dollars a call passes the limit a build normally has, and the one a
	// team has for a case.
	if err != nil || build.Status != model.SwarmBuildReady || !build.TeamKept || !build.UnlimitedSpending || build.CostUSD < 100 {
		t.Fatalf("%s: %s, spent %v, err %v", build.Status, build.Reason, build.CostUSD, err)
	}
	spent, err := f.Spending(build.DomainID)
	if err != nil || !spent.Unlimited || spent.SpentUSD < build.CostUSD-1e-6 {
		t.Fatalf("%+v err %v", spent, err)
	}
	if _, err := f.RunCase(build.DomainID, map[string]any{"size": 95}); err != nil {
		t.Fatal(err)
	}
	// Improving keeps the owner's choice.
	m.designs = []string{goodDesign}
	if _, err := f.ImproveSwarm(context.Background(), build.DomainID, "local"); err != nil {
		t.Fatal(err)
	}
	if spent, err = f.Spending(build.DomainID); err != nil || !spent.Unlimited {
		t.Fatalf("%+v err %v", spent, err)
	}
	owner, err := f.LocalOwner()
	if err != nil {
		t.Fatal(err)
	}
	// A limit applies from the next call and counts what is already spent.
	if _, err := f.SetSpending(build.DomainID, owner, 0, false); err == nil {
		t.Fatal("a limit of zero was taken for no limit")
	}
	if spent, err = f.SetSpending(build.DomainID, owner, 10, false); err != nil || spent.Unlimited || spent.LimitUSD != 10 {
		t.Fatalf("%+v err %v", spent, err)
	}
	if _, err := f.ReserveBudget(build.DomainID, 0.01); err == nil {
		t.Fatal("the new limit does not apply")
	}
	if _, err := f.SetSpending(build.DomainID, owner, 0, true); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ReserveBudget(build.DomainID, 1000); err != nil {
		t.Fatal(err)
	}
}
