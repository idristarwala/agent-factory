package discovery

import (
	"context"
	"fmt"
	"math/rand"
	"strings"
	"testing"
)

// lateRows holds lateness by site. Ten sites are late in about a fifth of cases.
func lateRows(rng *rand.Rand, share func(site int) float64) []map[string]any {
	rows := []map[string]any{}
	for site := range 10 {
		for range 2000 {
			late := 0.0
			if rng.Float64() < share(site) {
				late = 1
			}
			rows = append(rows, map[string]any{"site": fmt.Sprint("s", site), "late": late})
		}
	}
	return rows
}

func TestASmallGapCountsWhenTheValueIsTheSameEverywhereElse(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	hit := Pattern{
		Mechanism: "late", Slice: map[string]any{"site": "s3"}, Measure: "late", QueryKind: discoveryKindClaim,
		Basis: &Basis{}, PValue: 1e-9,
	}
	hit.readings = lateRows(rng, func(site int) float64 {
		if site == 3 {
			return 0.26
		}
		return 0.20
	})
	if !DiscoveryEffectPasses(hit, nil, "late") {
		t.Fatal("no other site is above 21%, so 26% matters")
	}
	hit.readings = lateRows(rng, func(site int) float64 { return 0.14 + 0.015*float64((site*7)%10) })
	if DiscoveryEffectPasses(hit, nil, "late") {
		t.Fatal("sites differ by this much all the time")
	}
}

func TestSlicesWithTheSameProblemDoNotHideEachOther(t *testing.T) {
	rng := rand.New(rand.NewSource(5))
	rows := deskRows(rng, 6, 1, 40, func(desk, _, _ int) float64 {
		if desk == 2 || desk == 4 {
			return 30
		}
		return 10 + 0.5*float64(desk)
	})
	hit := Pattern{Slice: map[string]any{"desk": "d4"}, Measure: "wait", QueryKind: discoveryKindClaim}
	hit.alsoWrong = []map[string]any{{"desk": "d2"}}
	if _, normal := insideNormalSpread(hit, rows, "wait"); normal {
		t.Fatal("the other slow desk is already a finding and does not show what is normal")
	}
}

func causeRun(reply map[string]any) (*exploration, *replyProvider) {
	prov := &replyProvider{replies: []map[string]any{reply, {"explore": []any{}}}}
	hit := Pattern{Mechanism: "late", Slice: map[string]any{"site": "s1"}, Measure: "late", Statement: "s1 is late", PValue: 1e-9}
	x := &exploration{
		loop: loopWith(prov), records: lateRows(rand.New(rand.NewSource(1)), func(int) float64 { return 0.2 }),
		family: newTestFamily(), asked: map[string]int{}, turns: 4, measure: "late", keys: []string{"site"},
	}
	x.describe()
	x.supported = []Pattern{hit}
	x.ledger.settle(hit, ledgerSupported, 1, nil)
	x.plan.Turns, x.plan.StopReason = 4, StopEvidenceResolved
	return x, prov
}

func TestAFindingTakesOverACauseThatAQueryShows(t *testing.T) {
	query := "SELECT site, avg(late) AS late FROM records GROUP BY site"
	cause := map[string]any{"id": "H1", "statement": "s1 is late because its carrier is late", "query": query}
	x, prov := causeRun(map[string]any{"explore": []any{map[string]any{"sql": query}}, "causes": []any{cause}})
	x.explain(context.Background())
	if got := x.supported[0]; got.Statement != "s1 is late because its carrier is late" || got.PValue != 1e-9 {
		t.Fatalf("the cause should replace the text and nothing else: %+v", got)
	}
	if len(prov.seen) != 2 || !strings.Contains(prov.seen[0].Instructions, "find out why") {
		t.Fatalf("asked %d times", len(prov.seen))
	}
	if x.plan.StopReason != StopEvidenceResolved || x.plan.Turns != 6 {
		t.Fatalf("stopped for %s after %d turns", x.plan.StopReason, x.plan.Turns)
	}

	cause["query"] = "SELECT 1"
	x, _ = causeRun(map[string]any{"causes": []any{cause}})
	x.explain(context.Background())
	if got := x.supported[0].Statement; got != "s1 is late" {
		t.Fatalf("a cause without a query that ran is a guess, got %q", got)
	}
}

func TestOfTwoFindingsInOnePlaceTheOneWithTheCauseStays(t *testing.T) {
	symptom := Pattern{Slice: map[string]any{"site": "A"}, Measure: "refunds", Statement: "A refunds more", PValue: 1e-12}
	why := Pattern{Slice: map[string]any{"site": "A"}, Measure: "broken", Statement: "A ships broken goods", PValue: 1e-8}
	prov := &replyProvider{replies: []map[string]any{{"same": []any{[]any{"F2", "F1"}}}}}
	x := &exploration{loop: loopWith(prov)}
	got := x.mergeSameProblem(context.Background(), []Pattern{symptom, why})
	if len(got) != 1 || got[0].Measure != "broken" {
		t.Fatalf("got %#v", got)
	}
}

func TestAColumnThatAddsNoRowsDoesNotMakeASecondFinding(t *testing.T) {
	short := Pattern{Mechanism: "mispick", Slice: map[string]any{"picker": "P1"}, Measure: "rate", Basis: &Basis{}, PValue: 1e-9, Effect: 0.2, Support: 90}
	long := short
	long.Slice = map[string]any{"picker": "P1", "reason": "wrong"}
	if got := onePerProblem([]Pattern{long, short}); len(got) != 1 || len(got[0].Slice) != 1 {
		t.Fatalf("got %#v", got)
	}
	long.Effect, long.PValue = 0.4, 1e-12
	if got := onePerProblem([]Pattern{long, short}); len(got) != 2 {
		t.Fatalf("a part that is worse is its own finding: %#v", got)
	}
}
