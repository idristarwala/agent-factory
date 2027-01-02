package affinity

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"slices"
	"strings"
	"testing"
)

// baskets plants chips with salsa, tea against coffee, and a triple that only
// shows as three: wine with cheese and grapes.
func baskets(seed int64, planted bool) []map[string]any {
	rng := rand.New(rand.NewSource(seed))
	rows := []map[string]any{}
	for b := range 3000 {
		has := map[string]bool{}
		for i := range 15 {
			has[fmt.Sprint("item", i)] = rng.Float64() < 0.1
		}
		has["chips"], has["salsa"], has["coffee"], has["tea"] = rng.Float64() < 0.1, rng.Float64() < 0.1, rng.Float64() < 0.3, rng.Float64() < 0.3
		has["cheese"], has["grapes"], has["wine"] = rng.Float64() < 0.15, rng.Float64() < 0.15, rng.Float64() < 0.15
		if planted {
			if has["chips"] && rng.Float64() < 0.5 {
				has["salsa"] = true
			}
			if has["coffee"] && rng.Float64() < 0.8 {
				has["tea"] = false
			}
			if has["cheese"] && has["grapes"] {
				has["wine"] = true
			}
		}
		for item, in := range has {
			if in {
				rows = append(rows, map[string]any{"basket": b, "item": item}, map[string]any{"basket": b, "item": item})
			}
		}
	}
	return rows
}

func find(rules []Rule, items ...string) *Rule {
	slices.Sort(items)
	for i := range rules {
		got := append([]string{rules[i].Then}, rules[i].If...)
		slices.Sort(got)
		if slices.Equal(got, items) {
			return &rules[i]
		}
	}
	return nil
}

func TestPlantedBasketsAreRecovered(t *testing.T) {
	got, err := Associate(context.Background(), baskets(1, true), RuleSpec{Basket: "basket", Item: "item", MaxSize: 3, Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	pair := find(got.Together, "chips", "salsa")
	if pair == nil || pair.Lift < 3 || pair.Confidence < 0.3 {
		t.Fatalf("chips and salsa: %+v", pair)
	}
	if apart := find(got.Apart, "coffee", "tea"); apart == nil || apart.Lift > 0.4 {
		t.Fatalf("coffee and tea: %+v", apart)
	}
	if triple := find(got.Together, "cheese", "grapes", "wine"); triple == nil || triple.Lift < 1.5 {
		t.Fatalf("cheese, grapes, and wine: %+v", triple)
	}
	for _, r := range got.Together {
		if strings.HasPrefix(r.Then, "item") && strings.HasPrefix(r.If[0], "item") {
			t.Errorf("unrelated items were linked: %+v", r)
		}
	}
	if got.Items != 22 || got.Tested < 22*21/2 {
		t.Fatalf("items %d, tested %d", got.Items, got.Tested)
	}
}

func TestUnrelatedBasketsGiveNoRules(t *testing.T) {
	alarms := 0
	for seed := range int64(20) {
		got, err := Associate(context.Background(), baskets(100+seed, false), RuleSpec{Basket: "basket", Item: "item"})
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Together)+len(got.Apart) > 0 {
			alarms++
		}
	}
	if alarms > 2 {
		t.Fatalf("%d of 20 quiet data sets had a rule", alarms)
	}
}

func TestFisherMatchesAKnownTable(t *testing.T) {
	// 8 of 10 against 1 of 6: each tail from the hypergeometric distribution.
	got := togetherPValue(8, 10, 9, 16)
	if want := 2 * 0.0244755; math.Abs(got-want) > 1e-5 {
		t.Fatalf("p = %v, want %v", got, want)
	}
	if got := togetherPValue(5, 5, 20, 20); got != 1 {
		t.Fatalf("an item in every basket says nothing: %v", got)
	}
}

func TestARingOfAccountsIsFound(t *testing.T) {
	rng := rand.New(rand.NewSource(4))
	rows := []map[string]any{}
	for c := range 400 {
		for range 3 {
			rows = append(rows, map[string]any{"customer": fmt.Sprintf("c%03d", c), "card": fmt.Sprint("card", rng.Intn(1500)), "address": fmt.Sprint("a", c), "cashier": fmt.Sprint("k", rng.Intn(5))})
		}
	}
	ring := []string{"c010", "c050", "c090", "c130", "c170"}
	for _, c := range ring {
		for card := range 3 {
			rows = append(rows, map[string]any{"customer": c, "card": fmt.Sprint("ring", card), "address": "ring", "cashier": "k1"})
		}
	}
	got, err := Connect(context.Background(), rows, GraphSpec{Entity: "customer", Shared: []string{"card", "address", "cashier"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Groups) == 0 || !slices.Equal(got.Groups[0].Members, ring) || got.Groups[0].Density != 1 || got.Groups[0].Links != 10 {
		t.Fatalf("groups = %+v", got.Groups)
	}
	if len(got.Groups) > 2 {
		t.Fatalf("chance links were reported: %+v", got.Groups)
	}
	if l := got.Links[0]; l.Shared != 4 || !slices.Equal(l.Through, []string{"address", "card"}) || l.Expected > 0.1 {
		t.Fatalf("link = %+v", l)
	}
	if got.Left != 5 {
		t.Fatalf("the cashiers, whom everyone met, tie nobody together: %+v", got.Notes)
	}
}

func TestLimitsAndBadRequests(t *testing.T) {
	ctx := context.Background()
	rows := []map[string]any{{"b": 1, "i": "x"}, {"b": 1, "i": "y"}}
	for i, s := range []RuleSpec{{}, {Basket: "b", Item: "i", MinSupport: 1}, {Basket: "b", Item: "i", MaxSize: 4}, {Basket: "none", Item: "i"}} {
		if _, err := Associate(ctx, rows, s); err == nil {
			t.Errorf("rule request %d was accepted", i)
		}
	}
	for i, s := range []GraphSpec{{}, {Entity: "i"}, {Entity: "i", Shared: []string{"i"}}, {Entity: "i", Shared: []string{"none"}}, {Entity: "i", Shared: []string{"b"}, MinShared: -1}} {
		if _, err := Connect(ctx, rows, s); err == nil {
			t.Errorf("graph request %d was accepted", i)
		}
	}
	huge := []map[string]any{}
	for i := range 3300 {
		huge = append(huge, map[string]any{"b": 1, "i": i}, map[string]any{"b": 2, "i": i})
	}
	if _, err := Associate(ctx, huge, RuleSpec{Basket: "b", Item: "i", MinSupport: 2}); err == nil || !strings.Contains(err.Error(), "too many combinations") {
		t.Fatalf("the work has no limit: %v", err)
	}
	stop, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := Associate(stop, baskets(1, true), RuleSpec{Basket: "basket", Item: "item"}); err == nil {
		t.Fatal("a cancelled call ran")
	}
}
