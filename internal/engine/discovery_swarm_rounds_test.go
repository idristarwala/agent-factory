package engine_test

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func nestedDelayRecords() []map[string]any {
	var records []map[string]any
	n := 0
	for _, region := range []string{"west", "east"} {
		for _, storeName := range []string{"s1", "s2"} {
			for i := 0; i < 8; i++ {
				n++
				delay := 1.0
				late := false
				if region == "west" && storeName == "s2" {
					delay = 9
					late = true
				}
				records = append(records, map[string]any{
					"id": fmt.Sprintf("r%d", n), "region": region, "store": storeName, "delay_days": delay, "late": late,
				})
			}
		}
	}
	return records
}

func swarmHour(hour int) string {
	return fmt.Sprintf("2026-03-%02dT%02d:00:00Z", 1+hour/24, hour%24)
}

func holdoutOnlyPatternRecords() []map[string]any {
	var records []map[string]any
	for i := 0; i < 40; i++ {
		records = append(records, map[string]any{
			"id": fmt.Sprintf("d%02d", i), "store": "north", "supplier": "acme",
			"delay_days": 1.0 + float64(i%2), "late": false, "holdout_only": "no", "ts": swarmHour(i),
		})
	}
	// The holdout is the latest 30% of the hours. Plant the pattern only there.
	for i := 0; i < 40; i++ {
		delay := 1.0 + float64(i%2)
		late := false
		flag := "no"
		if i >= 28 {
			delay = 20
			late = true
			flag = "yes"
		}
		records = append(records, map[string]any{
			"id": fmt.Sprintf("h%02d", i), "store": "south", "supplier": "holdco",
			"delay_days": delay, "late": late, "holdout_only": flag, "ts": swarmHour(i),
		})
	}
	return records
}

func findingRounds(t *testing.T, f *engine.Factory, investigationID string) map[int]int {
	t.Helper()
	findings, err := f.ListInvestigationFindings(investigationID)
	if err != nil {
		t.Fatal(err)
	}
	out := map[int]int{}
	for _, finding := range findings {
		if finding.Kind == model.FindingKindFinding && finding.ExecutionStatus == model.ExecutionOK {
			out[finding.Round]++
		}
	}
	return out
}

func TestSwarmRoundTwoRunsNarrowedPartitions(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	run, err := f.StartInvestigation(engine.InvestigationRequest{
		DomainID: d.ID, Question: "which store is responsible?", Records: nestedDelayRecords(),
		Measures: []string{"delay_days"}, GroupBy: []string{"region", "store"},
		Swarm: true, MaxRounds: 3, Wait: true, PartitionBy: []string{"region"},
	})
	if err != nil {
		t.Fatal(err)
	}
	rounds, err := f.ListInvestigationRounds(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rounds) < 2 {
		t.Fatalf("expected later rounds, got %#v", rounds)
	}
	if len(rounds[0].FollowUps) == 0 {
		t.Fatalf("round 1 should narrow a promising lead: %#v", rounds[0])
	}
	counts := findingRounds(t, f, run.ID)
	parts, err := f.ListInvestigationPartitions(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	round2 := false
	for _, part := range parts {
		if part.Round >= 2 && part.Status == "completed" {
			round2 = true
		}
	}
	if !round2 {
		t.Fatalf("round 2 executed no partitions: findings=%#v parts=%#v", counts, parts)
	}
	narrowed, _ := rounds[0].FollowUps[0]["to"].(map[string]any)
	if len(narrowed) == 0 {
		t.Fatalf("follow-up slice missing: %#v", rounds[0].FollowUps)
	}
	findings, err := f.ListInvestigationFindings(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, finding := range findings {
		if finding.Round != 2 || finding.Kind != model.FindingKindFinding {
			continue
		}
		for key, want := range narrowed {
			if got := fmt.Sprint(finding.Slice[key]); got != "" && got != "<nil>" && got != fmt.Sprint(want) {
				t.Fatalf("round 2 finding %#v is outside narrowed followSlice %#v", finding.Slice, narrowed)
			}
		}
	}
}

func TestSwarmCriticWakeRunsWidenedRound(t *testing.T) {
	f := openFactory(t)
	d, _, err := f.Define(engine.DefineInput{
		Goal: "discover", Authorities: map[string][]string{"owner": {"decide", "act", "policy"}},
		People: []model.Person{owner()}, AllowedAnswers: []string{"yes", "no"}, AllowedActions: []string{"mark"},
		CaseDefinition: "row", Risk: "low", SpendingLimit: 50, HMax: 0.05, ExpertTimeLimit: 20,
		Sources: []map[string]any{{"name": "x"}}, Checks: []map[string]any{{"name": "format"}},
		RandomReviewRate: engine.Float64Ptr(-1),
		SwarmPolicy:      model.SwarmPolicy{DiscoveryRounds: 4, CriticStallRounds: 2},
	})
	if err != nil {
		t.Fatal(err)
	}
	run, err := f.StartInvestigation(engine.InvestigationRequest{
		DomainID: d.ID, Question: "plateau", Records: supplierDelayRecords(), Measures: []string{"delay_days"},
		GroupBy: []string{"supplier"}, Swarm: true, MaxRounds: 4, Wait: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if run.CriticWakes < 1 {
		t.Fatalf("plateau should wake critic: %#v", run)
	}
	rounds, err := f.ListInvestigationRounds(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	wakeRound := 0
	for _, round := range rounds {
		if round.CriticWoke {
			wakeRound = round.Round
			break
		}
	}
	if wakeRound == 0 {
		t.Fatalf("critic wake was not persisted: %#v", rounds)
	}
	counts := findingRounds(t, f, run.ID)
	parts, err := f.ListInvestigationPartitions(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	widened := counts[wakeRound+1] > 0
	for _, part := range parts {
		if part.Round > wakeRound && part.Status == "completed" {
			widened = true
		}
	}
	if !widened {
		t.Fatalf("widened round after critic wake executed no partitions: wake=%d counts=%#v parts=%#v", wakeRound, counts, parts)
	}
}

func TestSwarmHoldoutOnlyPatternIsNeverDiscovered(t *testing.T) {
	records := holdoutOnlyPatternRecords()
	for _, partitionBy := range [][]string{nil, {"store"}} {
		f := openFactory(t)
		d := define(t, f)
		run, err := f.StartInvestigation(engine.InvestigationRequest{
			DomainID: d.ID, Question: "find delay patterns", Records: records,
			Measures: []string{"delay_days"}, GroupBy: []string{"store", "supplier", "holdout_only"},
			Swarm: true, Wait: true, MaxRounds: 2, PartitionBy: partitionBy,
		})
		if err != nil {
			t.Fatal(err)
		}
		findings, err := f.ListInvestigationFindings(run.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, finding := range findings {
			if fmt.Sprint(finding.Slice["holdout_only"]) == "yes" || fmt.Sprint(finding.Slice["supplier"]) == "holdco" {
				t.Fatalf("holdout-only pattern leaked into search with PartitionBy=%v: %#v", partitionBy, finding)
			}
		}
		for _, pat := range run.ConfirmedPatterns {
			slice, _ := pat["slice"].(map[string]any)
			if fmt.Sprint(slice["holdout_only"]) == "yes" || fmt.Sprint(slice["supplier"]) == "holdco" {
				t.Fatalf("holdout-only pattern confirmed with PartitionBy=%v: %#v", partitionBy, pat)
			}
		}
	}

	f := openFactory(t)
	d := define(t, f)
	advance := false
	for i := 0; i < 16; i++ {
		if _, err := f.AdmitCase(engine.AdmitOptions{
			DomainID: d.ID, ItemID: fmt.Sprintf("disc-%d", i), AutoAdvance: &advance,
			Input: map[string]any{"store": "north", "supplier": "acme", "holdout_only": "no", "delay_days": 1.0, "late": false, "ts": swarmHour(i)},
		}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 12; i++ {
		if _, err := f.AdmitCase(engine.AdmitOptions{
			DomainID: d.ID, ItemID: fmt.Sprintf("hold-%d", i), AutoAdvance: &advance,
			Input: map[string]any{"store": "south", "supplier": "holdco", "holdout_only": "yes", "delay_days": 20.0, "late": true, "ts": swarmHour(16 + i/3)},
		}); err != nil {
			t.Fatal(err)
		}
	}
	run, err := f.StartInvestigation(engine.InvestigationRequest{
		DomainID: d.ID, Question: "find delay patterns", Records: nil,
		Measures: []string{"delay_days"}, GroupBy: []string{"store", "supplier", "holdout_only"},
		Swarm: true, Wait: true, MaxRounds: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	findings, err := f.ListInvestigationFindings(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, finding := range findings {
		if fmt.Sprint(finding.Slice["holdout_only"]) == "yes" || fmt.Sprint(finding.Slice["supplier"]) == "holdco" {
			t.Fatalf("req.Records==nil leaked holdout-only pattern: %#v", finding)
		}
	}
}

func TestSwarmRoundsDoNotStoreHoldoutMetrics(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	run, err := f.StartInvestigation(engine.InvestigationRequest{
		DomainID: d.ID, Question: "which supplier is late?", Records: supplierDelayRecords(),
		Measures: []string{"delay_days"}, GroupBy: []string{"supplier"},
		Swarm: true, Wait: true, MaxRounds: 3,
	})
	if err != nil {
		t.Fatal(err)
	}
	rounds, err := f.ListInvestigationRounds(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rounds) == 0 {
		t.Fatal("expected persisted rounds")
	}
	for _, round := range rounds {
		if round.HoldoutMetric != 0 {
			t.Fatalf("holdout metric stored before final confirmation: %#v", round)
		}
	}
}

func TestSwarmShrinkMeasureLeavesTesting(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	var records []map[string]any
	for i := 0; i < 16; i++ {
		shrink := 1.0
		store := "north"
		if i >= 8 {
			shrink = 9
			store = "south"
		}
		records = append(records, map[string]any{
			"id": fmt.Sprintf("s%d", i), "store": store, "shrink": shrink,
		})
	}
	run, err := f.StartInvestigation(engine.InvestigationRequest{
		DomainID: d.ID, Question: "where is shrink high?", Records: records,
		Measures: []string{"shrink"}, GroupBy: []string{"store"},
		Swarm: true, Wait: true, MaxRounds: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	hyps, err := f.ListHypotheses(d.ID, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(hyps) == 0 {
		t.Fatal("expected shrink hypotheses")
	}
	moved := false
	for _, hyp := range hyps {
		if hyp.Measure != "shrink" {
			continue
		}
		if hyp.Status == model.HypothesisTesting {
			t.Fatalf("shrink hypothesis stayed in testing: %#v", hyp)
		}
		moved = true
	}
	if !moved {
		t.Fatalf("no shrink hypothesis was registered: %#v", hyps)
	}
}

func TestSwarmAdjustedPValuesScaleWithLedgerFamily(t *testing.T) {
	f, err := engine.Open(filepath.Join(t.TempDir(), "fdr.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	d := define(t, f)
	records := supplierDelayRecords()
	run, err := f.StartInvestigation(engine.InvestigationRequest{
		DomainID: d.ID, Question: "family size", Records: records,
		Measures: []string{"delay_days"}, GroupBy: []string{"supplier"},
		Swarm: true, Wait: true, MaxRounds: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	hyps, err := f.ListHypotheses(d.ID, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(hyps) < 1 {
		t.Fatal("expected ledger rows")
	}
	family, err := f.Store.CountTriedHypotheses(d.ID, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if family < 1 {
		t.Fatalf("family count = %d", family)
	}
	var raw float64
	var adjusted float64
	found := false
	for _, pat := range append(append([]map[string]any{}, run.Patterns...), run.ConfirmedPatterns...) {
		if p, ok := pat["p_value"].(float64); ok {
			raw = p
			adjusted, _ = pat["adjusted_p"].(float64)
			found = true
			break
		}
	}
	if !found {
		// Confirmation may drop unconfirmed candidates from Patterns. Recompute from a surviving hypothesis.
		for _, hyp := range hyps {
			if hyp.RawP > 0 {
				raw = hyp.RawP
				adjusted = hyp.AdjustedP
				found = true
				break
			}
		}
	}
	if !found {
		t.Fatalf("no scored hypothesis: run=%#v hyps=%#v", run, hyps)
	}
	alone := learning.AdjustPValues([]float64{raw}, "benjamini_yekutieli")[0]
	familyAdj := learning.AdjustPValues(padFamilyForTest(raw, family), "benjamini_yekutieli")[0]
	if family > 1 && adjusted+1e-12 < familyAdj-1e-9 {
		t.Fatalf("adjusted p %g did not scale with family %d (want >= %g, singleton %g)", adjusted, family, familyAdj, alone)
	}
	if family > 1 && adjusted <= alone {
		t.Fatalf("adjusted p %g ignored ledger family %d; singleton adjustment is %g", adjusted, family, alone)
	}
}

func padFamilyForTest(raw float64, family int) []float64 {
	if family < 1 {
		family = 1
	}
	out := make([]float64, family)
	out[0] = raw
	for i := 1; i < family; i++ {
		out[i] = 1
	}
	return out
}
