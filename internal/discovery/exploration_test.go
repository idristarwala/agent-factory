package discovery

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func west() map[string]any {
	return map[string]any{"mechanism": "regime_shift", "slice": map[string]any{"site": "west"}, "measure": "wait_minutes"}
}

// turnProvider answers from the turn number and the request.
type turnProvider struct {
	seen  []providers.Request
	reply func(turn int, req providers.Request) map[string]any
}

func (*turnProvider) Name() string { return "turns" }

func (p *turnProvider) Complete(_ context.Context, req providers.Request) (providers.Response, error) {
	p.seen = append(p.seen, req)
	return providers.Response{Parsed: p.reply(len(p.seen), req)}, nil
}

func clinicDetectors() model.Domain {
	return model.Domain{ID: "clinic", PatternVocab: model.PatternVocab{Detectors: []model.PatternDetector{
		{Mechanism: "closed_clinic", GroupBy: []string{"site", "clinic"}, Metric: "visits", Rule: "zero_run", MinRun: 12},
	}}}
}

func TestDiscoveryNeverRunsOrMentionsTheBuiltInDetectors(t *testing.T) {
	d, records := clinicDetectors(), clinicRecords(true)
	prov := &replyProvider{replies: []map[string]any{{"findings": []any{west()}}}}
	_, found := discoverWith(t, prov, d, records)
	if len(found) != 1 || found[0].Mechanism != "regime_shift" || DiscoveryFindingSource(found[0].Path) != "model_plan" {
		t.Fatalf("discovery must hold only what the agent found: %#v", found)
	}
	for _, req := range prov.seen {
		raw, _ := json.Marshal(req.Snapshot)
		if text := req.Instructions + string(raw); strings.Contains(text, "closed_clinic") || strings.Contains(text, "detectors") {
			t.Fatal("the agent was told about the built-in detectors")
		}
	}

	// A model that finds nothing gets nothing added.
	quiet := &replyProvider{replies: []map[string]any{{"findings": []any{}, "tests": []any{}}}}
	plan, found := discoverWith(t, quiet, d, records)
	if len(found) != 0 || plan.Path == discoveryPathDetector || plan.StopReason != StopEvidenceResolved {
		t.Fatalf("path %s stop %s found %#v", plan.Path, plan.StopReason, found)
	}

	// A script cannot reach them either.
	probe := DiscoveryQueryPlan{Kind: "starlark", Starlark: `result = [{"n": len(detectors)}]`}
	got, _, err := (&Loop{}).queryDiscovery(context.Background(), probe, d, Request{}, records)
	if err != nil || !strings.Contains(fmt.Sprint(got), "n:0") {
		t.Fatalf("the detectors are visible to a script: %v %v", got, err)
	}

	_, baseline, err := (&Loop{}).RunDetectorBaseline(context.Background(), d, Request{}, records)
	if err != nil || len(baseline) != 1 || baseline[0].Mechanism != "closed_clinic" || baseline[0].Path != "pack_detector" {
		t.Fatalf("the baseline runs them on their own: %#v %v", baseline, err)
	}
}

func TestTheLoopLooksThenTestsAndStopsWhenTheEvidenceIsIn(t *testing.T) {
	look := "SELECT site, AVG(wait_minutes) AS wait FROM records WHERE wait_minutes IS NOT NULL GROUP BY site"
	prov := &replyProvider{replies: []map[string]any{
		{"explore": []any{map[string]any{"sql": look}}},
		{"hypotheses": []any{
			map[string]any{"statement": "waits rose in the west", "slice": map[string]any{"site": "west"}, "measure": "wait_minutes"},
			map[string]any{"statement": "the north is slower on weekends"},
		}},
		{"findings": []any{west()}, "explore": []any{map[string]any{"starlark": "result = {\"rows\": len(records)}"}}},
		{"findings": []any{}},
		{"dropped": []any{map[string]any{"id": "H2", "reason": "no weekend effect", "query": look}}},
		{"findings": []any{}},
	}}
	plan, found := discoverWith(t, prov, model.Domain{ID: "goal"}, clinicRecords(true))
	if plan.StopReason != StopEvidenceResolved || len(prov.seen) != 6 || len(found) != 1 {
		t.Fatalf("stop %s after %d turns with %d findings", plan.StopReason, len(prov.seen), len(found))
	}
	text := func(turn int, key string) string {
		raw, _ := json.Marshal(dataIn(prov.seen[turn-1])[key])
		return string(raw)
	}
	if !strings.Contains(text(2, "observations"), "AVG(wait_minutes)") || !strings.Contains(text(2, "observations"), "west") {
		t.Fatalf("the agent must see what its query returned: %s", text(2, "observations"))
	}
	if ledger := text(3, "ledger"); !strings.Contains(ledger, "waits rose") || !strings.Contains(ledger, `"open`) && !strings.Contains(ledger, "open") {
		t.Fatalf("open ideas must be carried forward: %s", ledger)
	}
	if !strings.Contains(fmt.Sprint(dataIn(prov.seen[4])["previous_error"]), "still open") {
		t.Fatalf("an open idea must be pointed out before the run ends: %v", dataIn(prov.seen[4])["previous_error"])
	}
	names := map[string]bool{}
	for _, check := range found[0].Checks {
		names[check.Name] = check.Passed
	}
	if !names["out_of_sample"] || !names["confounder"] || found[0].PValue <= 0 {
		t.Fatalf("a finding must carry the checks behind it: %#v", found[0])
	}
}

func lookProvider() *turnProvider {
	return &turnProvider{reply: func(turn int, _ providers.Request) map[string]any {
		return map[string]any{"explore": []any{map[string]any{"sql": fmt.Sprintf("SELECT site, COUNT(*) AS n, %d AS turn FROM records GROUP BY site", turn)}}}
	}}
}

func TestTheLongLoopNeedsAnEnforcedLimit(t *testing.T) {
	records := clinicRecords(false)
	run := func(req Request) (DiscoveryQueryPlan, int) {
		prov := lookProvider()
		plan, _, err := loopWith(prov).RunDiscoverySpecialist(context.Background(), model.Domain{ID: "goal"}, req, records, "all")
		if err != nil {
			t.Fatal(err)
		}
		return plan, len(prov.seen)
	}
	if plan, turns := run(Request{}); plan.StopReason != StopMaxTurns || turns != discoveryLoopMaxTurns || turns < 8 || turns > 15 {
		t.Fatalf("stop %s after %d turns", plan.StopReason, turns)
	}
	// A budget without any cap refuses nothing, so it cannot carry a long run.
	if plan, turns := run(Request{Budget: NewBudget(0, 0, nil)}); plan.StopReason != StopMaxTurns || turns != discoveryShortLoopTurns {
		t.Fatalf("without a limit: stop %s after %d turns", plan.StopReason, turns)
	}
	for name, req := range map[string]Request{
		"tokens": {MaxTokens: 30_000},
		"cost":   {MaxCostUSD: 3},
	} {
		plan, turns := run(req)
		if plan.StopReason != StopBudgetExhausted || turns < 1 || turns >= discoveryLoopMaxTurns {
			t.Fatalf("%s: stop %s after %d turns", name, plan.StopReason, turns)
		}
		if req.MaxTokens > 0 && plan.TokensUsed > req.MaxTokens || req.MaxCostUSD > 0 && plan.CostUSD > req.MaxCostUSD {
			t.Fatalf("%s: spent %d tokens and $%f", name, plan.TokensUsed, plan.CostUSD)
		}
	}
}

func TestTheLoopStopsWhenNewIdeasKeepFailing(t *testing.T) {
	sites := []string{"west", "south", "north"}
	prov := &turnProvider{reply: func(turn int, _ providers.Request) map[string]any {
		return map[string]any{"findings": []any{map[string]any{"mechanism": fmt.Sprint("idea_", turn), "slice": map[string]any{"site": sites[turn%3]}, "measure": "visits"}},
			"explore": []any{map[string]any{"sql": "SELECT site, AVG(wait_minutes) AS wait, AVG(visits) AS visits FROM records GROUP BY site"}}}
	}}
	plan, found, err := loopWith(prov).RunDiscoverySpecialist(context.Background(), model.Domain{ID: "goal"}, Request{}, clinicRecords(false), "all")
	if err != nil {
		t.Fatal(err)
	}
	if plan.StopReason != StopDiminishingReturns || len(prov.seen) != diminishingReturnsTurns || len(found) != 0 {
		t.Fatalf("stop %s after %d turns with %#v", plan.StopReason, len(prov.seen), found)
	}
	if len(plan.Traces) != diminishingReturnsTurns {
		t.Fatalf("every tested idea needs a trace, got %d", len(plan.Traces))
	}
}

func TestPromptsStayWithinTheirLimitOverALongRun(t *testing.T) {
	t.Parallel()
	rng, records := rand.New(rand.NewSource(1)), []map[string]any{}
	for i := 0; i < 900; i++ {
		rec := map[string]any{"id": fmt.Sprint(i), "ts": fmt.Sprintf("2026-%02d-%02d", 1+i/28%12, 1+i%28), "note": strings.Repeat("long text ", 20)}
		for c := 0; c < 12; c++ {
			rec[fmt.Sprintf("label_%02d", c)] = fmt.Sprintf("value number %d", rng.Intn(8))
			rec[fmt.Sprintf("amount_%02d", c)] = rng.NormFloat64()
		}
		records = append(records, rec)
	}
	const limit = 12000
	prov := &turnProvider{reply: func(turn int, _ providers.Request) map[string]any {
		explore := []any{}
		for q := 0; q < explorePerTurn; q++ {
			explore = append(explore, map[string]any{"sql": fmt.Sprintf("SELECT label_%02d, label_%02d, AVG(amount_%02d) AS mean_%d, COUNT(*) AS n FROM records GROUP BY 1, 2", q, q+4, q, turn)})
		}
		return map[string]any{
			"explore":    explore,
			"hypotheses": []any{map[string]any{"statement": fmt.Sprintf("open idea %d: %s", turn, strings.Repeat("because of this ", 12)), "slice": map[string]any{"label_11": fmt.Sprint("never ", turn)}}},
			"findings":   []any{map[string]any{"mechanism": fmt.Sprint("guess_", turn), "slice": map[string]any{"label_03": fmt.Sprintf("value number %d", turn%8)}, "measure": "amount_03"}},
		}
	}}
	x := &exploration{loop: loopWith(prov), req: Request{MaxPromptTokens: limit, Budget: NewBudget(0, 2_000_000, nil)}, records: records, family: newTestFamily(), asked: map[string]int{}, turns: discoveryLoopMaxTurns, measure: "amount_00", keys: []string{"label_00"}}
	x.describe()
	for turn := 1; turn <= discoveryLoopMaxTurns; turn++ {
		resp, spend, err := x.ask(context.Background(), turn)
		if err != nil {
			t.Fatalf("turn %d: %v", turn, err)
		}
		x.turn(context.Background(), turn, resp, spend)
	}
	for i, req := range prov.seen {
		if size := EstimatePromptTokens(req); size > limit {
			t.Errorf("turn %d sent %d tokens", i+1, size)
		}
	}
	last, _ := json.Marshal(dataIn(prov.seen[len(prov.seen)-1])["ledger"])
	for turn := 1; turn < discoveryLoopMaxTurns; turn++ {
		if !strings.Contains(string(last), fmt.Sprintf("open idea %d:", turn)) {
			t.Errorf("open idea %d was lost", turn)
		}
		if !strings.Contains(string(last), fmt.Sprintf("guess_%d ", turn)) && !strings.Contains(string(last), fmt.Sprintf("guess_%d\"", turn)) {
			t.Errorf("the result of idea %d was lost", turn)
		}
	}
	if !strings.Contains(string(last), "could be chance") {
		t.Error("the reasons for rejecting ideas were lost")
	}
}

func TestAPromptThatCannotFitIsRefused(t *testing.T) {
	_, err := fitPrompt(5000, func(promptView) providers.Request {
		return providers.Request{Instructions: strings.Repeat("word ", 30000)}
	})
	if err == nil {
		t.Fatal("an oversized prompt was sent")
	}
}

// An agent that tests every slice of quiet data, turn after turn, and reports the
// best of them must still come back with nothing.
func TestTestingManySlicesDoesNotManufactureAFinding(t *testing.T) {
	t.Parallel()
	const trials = 80
	rng, falseRuns, counted := rand.New(rand.NewSource(12)), 0, 0
	for trial := 0; trial < trials; trial++ {
		records := []map[string]any{}
		for i := 0; i < 400; i++ {
			rec := map[string]any{"id": fmt.Sprint(i), "qty": 10 + rng.NormFloat64()}
			for _, col := range []string{"store", "brand", "color"} {
				rec[col] = fmt.Sprintf("%s%d", col, rng.Intn(20))
			}
			records = append(records, rec)
		}
		prov := &turnProvider{reply: func(turn int, _ providers.Request) map[string]any {
			if turn > 3 {
				return map[string]any{"findings": []any{}}
			}
			col := []string{"store", "brand", "color"}[turn-1]
			return map[string]any{"sql": fmt.Sprintf("SELECT %s, AVG(qty) AS effect, COUNT(*) AS n FROM records GROUP BY %s", col, col), "slice_keys": []any{col}, "measure": "qty"}
		}}
		plan, found, err := loopWith(prov).RunDiscoverySpecialist(context.Background(), model.Domain{ID: "quiet"}, Request{Measures: []string{"qty"}}, records, "all")
		if err != nil {
			t.Fatal(err)
		}
		if plan.HypothesesTested < 55 {
			t.Fatalf("about 60 slices were tested and %d were counted", plan.HypothesesTested)
		}
		counted = plan.HypothesesTested
		if len(found) > 0 {
			falseRuns++
		}
	}
	t.Logf("%d of %d quiet runs reported something, with %d comparisons counted", falseRuns, trials, counted)
	if share := float64(falseRuns) / trials; share > 0.05 {
		t.Fatalf("%.1f%% of quiet runs reported something", 100*share)
	}
}

func TestEveryKindOfComparisonIsCounted(t *testing.T) {
	records := clinicRecords(true)
	family := newTestFamily()
	family.add([]Pattern{{Slice: map[string]any{"site": "west"}, Measure: "visits"}}, records, "")
	one := family.total()
	if one < 2 {
		t.Fatalf("picking one site is picking from all of them, counted %d", one)
	}
	family.add([]Pattern{{Slice: map[string]any{"site": "south"}, Measure: "visits"}}, records, "")
	if family.total() != one {
		t.Fatal("the same comparison was counted twice")
	}
	family.add([]Pattern{{Slice: map[string]any{"clinic": "south-a", "site": "south"}, Measure: "visits"}}, records, "")
	if family.total() <= one {
		t.Fatal("a narrower comparison was not counted")
	}
}

func TestTheEnginesOwnChecksRunOnManyRows(t *testing.T) {
	records := make([]map[string]any, 0, 18000)
	for i := 0; i < 18000; i++ {
		records = append(records, map[string]any{"table": fmt.Sprintf("t%d", i%9), "id": fmt.Sprint(i), "ts": fmt.Sprintf("2026-01-%02d", 1+i/700), "store": fmt.Sprintf("s%d", i%20), "qty": float64(1 + i%7), "price": float64(i % 11), "note": "some text here"})
	}
	d := model.Domain{ID: "many", PatternVocab: model.PatternVocab{Detectors: []model.PatternDetector{
		{Mechanism: "gone", GroupBy: []string{"store", "table"}, Metric: "qty", Rule: "zero_run", MinRun: 5},
		{Mechanism: "moved", GroupBy: []string{"store"}, Metric: "price", Rule: "mean_shift", Threshold: 1},
		{Mechanism: "burst", GroupBy: []string{"table"}, Metric: "qty", Rule: "threshold_cross", Threshold: 90, MinRun: 5},
	}}}
	if _, _, err := (&Loop{}).RunDetectorBaseline(context.Background(), d, Request{}, records); err != nil {
		t.Fatal(err)
	}
	script, err := detectorScript(d.PatternVocab)
	if err != nil || !engineScript(script) || engineScript(script+"\nx = [0] * 1000000") || engineScript("detectors = [0] * 99\n"+packDiscoveryStarlark()) {
		t.Fatal("only the engine's exact script may use the larger limit")
	}
}
