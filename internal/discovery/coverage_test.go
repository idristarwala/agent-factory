package discovery

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
	"time"
)

func shopTables() []map[string]any {
	rows := []map[string]any{}
	for i := 0; i < 60; i++ {
		day := fmt.Sprintf("2026-01-%02d", 1+i%28)
		rows = append(rows, map[string]any{"table": "orders", "id": fmt.Sprint("o", i), "order_id": fmt.Sprint("o", i), "ts": day, "clerk": fmt.Sprint("c", i%4), "total": float64(10 + i%7)})
		if i%3 == 0 {
			rows = append(rows, map[string]any{"table": "refunds", "id": fmt.Sprint("r", i), "order_id": fmt.Sprint("o", i), "ts": day, "why": []string{"late", "broken"}[i%2]})
		}
	}
	return rows
}

func TestCoverageNamesWhatNoQueryHasRead(t *testing.T) {
	c := newCoverage(profileDiscoveryTables(shopTables(), nil))
	if gaps := strings.Join(c.gaps(), "; "); !strings.Contains(gaps, "table orders") || !strings.Contains(gaps, "by order_id") {
		t.Fatalf("gaps %s", gaps)
	}
	c.read("SELECT clerk, AVG(total) FROM orders GROUP BY clerk")
	if got := fmt.Sprint(c.unseen()); !strings.Contains(got, "refunds") || strings.Contains(got, "clerk") || !strings.Contains(got, "over_time:[orders]") {
		t.Fatalf("unseen %s", got)
	}
	c.read("SELECT strftime('%w', o.ts) AS d, clerk, total, why, COUNT(r.ts) FROM orders o LEFT JOIN refunds r ON r.order_id = o.order_id GROUP BY 1")
	if len(c.gaps()) > 0 || len(c.unseen()) > 0 {
		t.Fatalf("everything was read: %v %v", c.gaps(), c.unseen())
	}
}

func TestARunGoesOnWhileATableIsUnread(t *testing.T) {
	prov := &replyProvider{replies: []map[string]any{
		{"explore": []any{map[string]any{"sql": "SELECT clerk, AVG(total) AS total FROM orders GROUP BY clerk"}}},
		{"findings": []any{}},
		{"explore": []any{map[string]any{"sql": "SELECT why, COUNT(*) AS n FROM refunds r JOIN orders o ON o.order_id = r.order_id GROUP BY why"}}},
		{"findings": []any{}},
	}}
	plan, _ := discoverWith(t, prov, model.Domain{ID: "shop"}, shopTables())
	if plan.StopReason != StopEvidenceResolved || len(prov.seen) != 4 {
		t.Fatalf("stop %s after %d turns", plan.StopReason, len(prov.seen))
	}
	if got := fmt.Sprint(dataIn(prov.seen[2])["previous_error"]); !strings.Contains(got, "refunds") {
		t.Fatalf("the agent must be told what it missed: %s", got)
	}
}

func TestAnIdeaIsDroppedOnlyWithTheQueryThatSettlesIt(t *testing.T) {
	ledger := discoveryLedger{}
	ledger.open([]any{map[string]any{"statement": "clerk c1 refunds too much", "slice": map[string]any{"clerk": "c1"}}}, 1)
	byClerk, byWhy := "SELECT clerk, COUNT(*) FROM refunds GROUP BY clerk", "SELECT why, COUNT(*) FROM refunds GROUP BY why"
	ran := func(query string) bool { return query == byClerk || query == byWhy }
	for _, query := range []string{"", byWhy, "SELECT clerk FROM orders"} {
		if n, err := ledger.drop([]any{map[string]any{"id": "H1", "reason": "looks normal", "query": query}}, 2, ran); n != 0 || err == nil {
			t.Fatalf("%q settled it: %d %v", query, n, err)
		}
	}
	if n, err := ledger.drop([]any{map[string]any{"id": "H1", "reason": "looks normal", "query": byClerk}}, 2, ran); n != 1 || err != nil {
		t.Fatalf("dropped %d, %v", n, err)
	}
}

// quietSeries is noise whose neighbors correlate by r.
func quietSeries(rng *rand.Rand, n int, r float64) []float64 {
	out, last := make([]float64, n), 0.0
	for i := range out {
		last = r*last + math.Sqrt(1-r*r)*rng.NormFloat64()
		out[i] = last
	}
	return out
}

func TestTheTrendTestSeesASlowRiseAndLittleElse(t *testing.T) {
	rng := rand.New(rand.NewSource(5))
	for _, r := range []float64{0, 0.3, 0.6} {
		alarms := 0
		const runs = 2000
		for i := 0; i < runs; i++ {
			if trendTest(quietSeries(rng, 150, r)) <= learning.DefaultAlpha {
				alarms++
			}
		}
		if rate := float64(alarms) / runs; rate > 0.07 {
			t.Errorf("correlation %.1f: %.3f of quiet series look like a trend", r, rate)
		}
	}
	slow, search := 0, 0
	for i := 0; i < 200; i++ {
		values := quietSeries(rng, 150, 0)
		for d := range values {
			values[d] += 1.6 * float64(d) / 150
		}
		if trendTest(values) <= 1e-5 {
			slow++
		}
		if p, _ := levelShiftTest(values, bestSplit(values)); p <= 1e-5 {
			search++
		}
	}
	if slow < 120 || slow <= search {
		t.Fatalf("slow rises found: %d by the trend, %d by the search for a step", slow, search)
	}
}

func TestASliceInsideTheSpreadOfAFewPeersIsNormal(t *testing.T) {
	if outlier(0.14, []float64{0.05, 0.08, 0.11, 0.07}) {
		t.Fatal("one of five that is the highest is not abnormal")
	}
	if !outlier(0.40, []float64{0.05, 0.08, 0.06, 0.07}) {
		t.Fatal("a value far outside four close peers is abnormal")
	}
	if !outlier(0.40, []float64{0.05, 0.08, 0.06, 0.07, 0.06, 0.07, 0.05, 0.38}) {
		t.Fatal("two slices with the same problem must not hide each other")
	}
}

func TestATableIsSplitByTheColumnsOfItsRelatives(t *testing.T) {
	rows := shopTables()
	for i := 0; i < 4; i++ {
		rows = append(rows, map[string]any{"table": "staff", "id": fmt.Sprint("s", i), "clerk": fmt.Sprint("c", i), "team": []string{"day", "night"}[i%2]})
	}
	for i := 4; i < 9; i++ {
		rows = append(rows, map[string]any{"table": "staff", "id": fmt.Sprint("s", i), "clerk": fmt.Sprint("c", i), "team": "day"})
	}
	c := newCoverage(profileDiscoveryTables(rows, nil))
	c.read("SELECT why, COUNT(*) FROM refunds GROUP BY why")
	split := fmt.Sprint(c.unseen()["split_by"])
	if !strings.Contains(split, "team") || !strings.Contains(split, "clerk") || strings.Contains(split, "why") {
		t.Fatalf("refunds can be split by the clerk and the team of their order: %s", split)
	}
	c.read("SELECT s.team, COUNT(*) FROM refunds r JOIN orders o ON o.order_id = r.order_id JOIN staff s ON s.clerk = o.clerk GROUP BY 1")
	if split = fmt.Sprint(c.unseen()["split_by"]); strings.Contains(split, "refunds:[team") {
		t.Fatalf("the team was read: %s", split)
	}
}

func TestStepsTowardOneProblemBecomeOneFinding(t *testing.T) {
	narrow := Pattern{Mechanism: "overbilled", Slice: map[string]any{"site": "A", "payer": "x"}, Measure: "ratio", Statement: "x is overbilled at A", PValue: 1e-9}
	broad := Pattern{Mechanism: "overbilled", Slice: map[string]any{"site": "A"}, Measure: "gap", Statement: "A overbills", PValue: 1e-12}
	other := Pattern{Mechanism: "late", Slice: map[string]any{"site": "A"}, Measure: "delay", Statement: "A is late", PValue: 1e-8}
	away := Pattern{Mechanism: "late", Slice: map[string]any{"site": "B"}, Measure: "delay", Statement: "B is late", PValue: 1e-8}
	prov := &replyProvider{replies: []map[string]any{{"same": []any{[]any{"F1", "F2"}, []any{"F3", "F4"}}}}}
	x := &exploration{loop: loopWith(prov)}
	got := x.mergeSameProblem(context.Background(), []Pattern{narrow, broad, other, away})
	if len(got) != 3 || got[0].Measure != "ratio" || got[1].Measure != "delay" || got[2].Slice["site"] != "B" {
		t.Fatalf("only nested slices can be one problem: %#v", got)
	}
	if got = x.mergeSameProblem(context.Background(), []Pattern{other, away}); len(got) != 2 || len(prov.seen) != 1 {
		t.Fatalf("separate places need no question: %d calls", len(prov.seen))
	}
}

// deskRows holds the readings of every desk and task for a number of days. value
// returns the level of one of them on one day.
func deskRows(rng *rand.Rand, desks, tasks, days int, value func(desk, task, day int) float64) []map[string]any {
	rows := []map[string]any{}
	for day := 0; day < days; day++ {
		for desk := 0; desk < desks; desk++ {
			for task := 0; task < tasks; task++ {
				rows = append(rows, map[string]any{
					"ts":   time.Date(2026, 1, 1+day, 0, 0, 0, 0, time.UTC).Format("2006-01-02"),
					"desk": fmt.Sprint("d", desk), "task": fmt.Sprint("t", task), "wait": value(desk, task, day) + rng.NormFloat64(),
				})
			}
		}
	}
	return rows
}

func TestASlowTaskIsNotAProblemOfOneDesk(t *testing.T) {
	rng := rand.New(rand.NewSource(3))
	hit := Pattern{Slice: map[string]any{"desk": "d4", "task": "t4"}, Measure: "wait", QueryKind: discoveryKindClaim}
	usual := func(desk, task int) float64 { return 10 + 0.2*float64(desk%3) + 0.2*float64(task%3) }
	rows := deskRows(rng, 8, 8, 30, func(desk, task, _ int) float64 {
		if task == 4 {
			return usual(desk, task) + 9
		}
		return usual(desk, task)
	})
	if cols, normal := insideNormalSpread(hit, rows, "wait"); !normal {
		t.Fatalf("the task is slow at every desk, compared by %s", cols)
	}
	rows = deskRows(rng, 8, 8, 30, func(desk, task, _ int) float64 {
		if task == 4 && desk == 4 {
			return usual(desk, task) + 9
		}
		return usual(desk, task)
	})
	if _, normal := insideNormalSpread(hit, rows, "wait"); normal {
		t.Fatal("only this desk is slow at this task")
	}
}

func TestOneOfTwoOrThreeHasToBeFarFromTheOthers(t *testing.T) {
	peers := [][]float64{{0.08, 0.1, 0.06, 0.09}, {0.1, 0.07, 0.12, 0.09}}
	if farFromFew(0.13, peers, 1) {
		t.Fatal("a rate half as high again is a usual difference between two or three")
	}
	if !farFromFew(0.4, peers, 1) {
		t.Fatal("four times the others is not usual")
	}
}

func TestAHighValueHasToStandOutInProportion(t *testing.T) {
	// The peers differ by a factor of three, so one more of them at half as much
	// again is usual, although it is far out in plain numbers.
	peers := []float64{13, 14, 15, 16, 17, 18, 18, 19, 20, 20, 21, 22, 23, 24, 14, 16, 17, 19}
	if outlier(29, peers) {
		t.Fatal("a value a little above the highest peer is usual")
	}
	if !outlier(60, peers) {
		t.Fatal("three times the usual value is not")
	}
}

func TestAChangeThatAlsoStandsApartFromTheOthersCountsBoth(t *testing.T) {
	rng := rand.New(rand.NewSource(5))
	hit := Pattern{Slice: map[string]any{"desk": "d4"}, Measure: "wait", Mechanism: "regime_shift", Basis: &Basis{Past: true}}
	value := func(high float64) func(int, int, int) float64 {
		return func(desk, _, day int) float64 {
			if desk == 4 && day >= 20 {
				return 10 + high
			}
			return 10
		}
	}
	rows := deskRows(rng, 8, 1, 40, value(3))
	if err := (&Loop{}).measureBasis(context.Background(), &hit, model.Domain{}, Request{}, rows, false); err != nil {
		t.Fatal(err)
	}
	alone, _ := seriesChangeTest(hit, hit.readings, "wait")
	if hit.PValue >= alone || alone > changeForOthers {
		t.Fatalf("p %g with the others, %g alone", hit.PValue, alone)
	}
	// A slice that did not change gets no help from being different.
	always := deskRows(rng, 8, 1, 40, func(desk, _, _ int) float64 {
		if desk == 4 {
			return 20
		}
		return 10
	})
	hit.readings, hit.computed = nil, nil
	if err := (&Loop{}).measureBasis(context.Background(), &hit, model.Domain{}, Request{}, always, false); err != nil {
		t.Fatal(err)
	}
	if hit.PValue < 0.001 {
		t.Fatalf("a slice that was always different did not change: p %g", hit.PValue)
	}
}

func TestAFewLaterReadingsCanConfirmAgainstManyPeers(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	hit := Pattern{Slice: map[string]any{"desk": "d4"}, Measure: "wait", Effect: 3, QueryKind: discoveryKindClaim}
	ordinary := 0
	for i := 0; i < 200; i++ {
		later := deskRows(rng, 8, 1, 5, func(int, int, int) float64 { return 10 })
		if 2*outsidePeers(hit, later, "wait") <= 0.05 {
			ordinary++
		}
	}
	if ordinary > 14 {
		t.Fatalf("%d of 200 ordinary slices confirmed", ordinary)
	}
	later := deskRows(rng, 8, 1, 5, func(desk, _, _ int) float64 {
		if desk == 4 {
			return 14
		}
		return 10
	})
	if p := 2 * outsidePeers(hit, later, "wait"); p > 0.05 {
		t.Fatalf("five readings far above seven peers: p %g", p)
	}
}

func TestACombinationIsComparedWithEveryOtherCombination(t *testing.T) {
	rng := rand.New(rand.NewSource(11))
	hit := Pattern{Slice: map[string]any{"desk": "d1", "task": "t2"}, Measure: "wait", QueryKind: discoveryKindClaim}
	level := func(desk, task int) float64 { return 10 + []float64{0, 2, 5, 1}[desk] + []float64{0, 4, 1, 6, 2}[task] }
	plain := deskRows(rng, 4, 5, 30, func(desk, task, _ int) float64 { return level(desk, task) })
	if _, apart := peerSpread(hit, plain, "wait"); apart {
		t.Fatal("each part adds its usual amount, so the combination is usual")
	}
	broken := deskRows(rng, 4, 5, 30, func(desk, task, _ int) float64 {
		if desk == 1 && task == 2 {
			return level(desk, task) + 9
		}
		return level(desk, task)
	})
	if _, apart := peerSpread(hit, broken, "wait"); !apart {
		t.Fatal("only this combination is slow")
	}
}

func TestOddLastDaysDoNotHideAnEarlierChange(t *testing.T) {
	rng := rand.New(rand.NewSource(13))
	rows := []map[string]any{}
	for day := 0; day < 70; day++ {
		// Two orders a day. Half of them get no result after day 40, and the last
		// few have none yet.
		done := 1.0
		if day >= 40 {
			done = float64(rng.Intn(3)) / 2
		}
		if day >= 65 {
			done = 0
		}
		rows = append(rows, map[string]any{"ts": time.Date(2026, 1, 1+day, 0, 0, 0, 0, time.UTC).Format("2006-01-02"), "lab": "q", "rate": done})
	}
	hit := Pattern{Mechanism: "regime_shift", Slice: map[string]any{"lab": "q"}, Measure: "rate", LevelShift: true, Basis: &Basis{Past: true}, readings: rows}
	if at := levelShiftIndex(hit, rows, "rate", seriesFromRecords(rows, "rate")); at < 38 || at > 43 {
		t.Fatalf("the change is at day 40, not %d", at)
	}
	if !DiscoveryEffectPasses(hit, nil, "rate") {
		t.Fatal("the change in the middle is large")
	}
}
