package engine

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"path/filepath"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

// clinicRecords holds two kinds of row with no column hints. One site's waits
// jump halfway through, and one clinic's visits stop for a while.
func clinicRecords(broken bool) []map[string]any {
	rng := rand.New(rand.NewSource(4))
	out := []map[string]any{}
	for hour := 0; hour < 60; hour++ {
		at := fmt.Sprintf("2026-05-%02dT%02d:00:00Z", 1+hour/24, hour%24)
		for _, site := range []string{"north", "south", "west"} {
			wait := 20 + rng.Float64()*4
			if broken && site == "west" && hour >= 30 {
				wait += 15
			}
			out = append(out, map[string]any{"table": "waits", "ts": at, "site": site, "wait_minutes": wait})
			visits := float64(5 + rng.Intn(4))
			if broken && site == "south" && hour >= 10 && hour < 34 {
				visits = 0
			}
			out = append(out, map[string]any{"table": "visits", "ts": at, "site": site, "clinic": site + "-a", "visits": visits})
		}
	}
	return out
}

func TestDiscoveryProfileFindsColumnsAndSignalsWithoutHints(t *testing.T) {
	tables := profileDiscoveryTables(clinicRecords(true), nil)
	if len(tables) != 2 {
		t.Fatalf("tables %#v", tables)
	}
	for _, table := range tables {
		if table.Time != "ts" || len(table.Measures) != 1 || len(table.Dims) == 0 {
			t.Fatalf("table %s: time %q dims %v measures %v", table.Name, table.Time, table.Dims, table.Measures)
		}
	}
	want := map[string]bool{"level_change_over_time wait_minutes map[site:west]": true, "run_of_zeros visits map[clinic:south-a site:south]": true}
	for _, sig := range scanDiscoverySignals(tables) {
		delete(want, fmt.Sprint(sig.Shape, " ", sig.Measure, " ", sig.Slice))
	}
	if len(want) != 0 {
		t.Fatalf("missing signals %v", want)
	}
}

func TestDiscoveryProfileGroupsRowsWithoutATableName(t *testing.T) {
	records := []map[string]any{}
	for i := 0; i < 10; i++ {
		records = append(records, map[string]any{"ts": fmt.Sprint(i), "site": "a", "cost": 1.0}, map[string]any{"ts": fmt.Sprint(i), "ward": "b", "beds": 2.0})
	}
	if tables := profileDiscoveryTables(records, nil); len(tables) != 2 {
		t.Fatalf("got %d tables", len(tables))
	}
}

type replyProvider struct {
	replies []map[string]any
	seen    []providers.Request
}

func (*replyProvider) Name() string { return "scripted-discovery" }

func (p *replyProvider) Complete(_ context.Context, req providers.Request) (providers.Response, error) {
	p.seen = append(p.seen, req)
	at := min(len(p.seen), len(p.replies)) - 1
	return providers.Response{Parsed: p.replies[at]}, nil
}

func discoverWith(t *testing.T, prov *replyProvider, d model.Domain, records []map[string]any) (DiscoveryQueryPlan, []detectedPattern) {
	t.Helper()
	f, err := Open(filepath.Join(t.TempDir(), "factory.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	f.Provider = prov
	plan, found, err := f.RunDiscoverySpecialist(context.Background(), d, InvestigationRequest{Question: "What changed at our clinics?"}, records, "all")
	if err != nil {
		t.Fatal(err)
	}
	return plan, found
}

func TestDiscoveryNeedsOnlyAGoalAndFindsSeveralPatterns(t *testing.T) {
	prov := &replyProvider{replies: []map[string]any{{
		"findings": []any{map[string]any{"mechanism": "regime_shift", "slice": map[string]any{"site": "west"}, "measure": "wait_minutes"}},
		"tests":    []any{map[string]any{"mechanism": "zero_run", "slice": map[string]any{"site": "south", "clinic": "south-a"}, "measure": "visits", "rule": "zero_run", "min_run": 12}},
	}}}
	plan, found := discoverWith(t, prov, model.Domain{ID: "goal-only"}, clinicRecords(true))
	if plan.Path != discoveryPathModelPlan || len(prov.seen) != 1 {
		t.Fatalf("path %s after %d calls", plan.Path, len(prov.seen))
	}
	got := map[string]bool{}
	for _, hit := range found {
		got[hit.Mechanism+fmt.Sprint(hit.Slice)] = true
	}
	if !got["regime_shiftmap[site:west]"] || !got["zero_runmap[clinic:south-a site:south]"] {
		t.Fatalf("one answer must be able to carry several patterns: %v", got)
	}
	snap := prov.seen[0].Snapshot
	if len(snap["tables"].([]map[string]any)) != 2 || len(snap["signals"].([]map[string]any)) == 0 {
		t.Fatalf("the model must see every table and the leads: %v", snap)
	}
}

func TestDiscoveryKeepsWhatWorkedAndRetriesWhatFailed(t *testing.T) {
	good := map[string]any{"mechanism": "regime_shift", "slice": map[string]any{"site": "west"}, "measure": "wait_minutes"}
	late := map[string]any{"mechanism": "zero_run", "slice": map[string]any{"site": "south", "clinic": "south-a"}, "measure": "visits", "rule": "zero_run", "min_run": 12}
	prov := &replyProvider{replies: []map[string]any{{"findings": []any{good}, "starlark": "import os"}, {"tests": []any{late}}}}
	_, found := discoverWith(t, prov, model.Domain{ID: "goal-only"}, clinicRecords(true))
	if len(prov.seen) != 2 || !strings.Contains(fmt.Sprint(prov.seen[1].Snapshot["previous_error"]), "starlark") {
		t.Fatalf("the failed part must be reported back once, got %d calls", len(prov.seen))
	}
	names := map[string]bool{}
	for _, hit := range found {
		names[hit.Mechanism] = true
	}
	if !names["regime_shift"] || !names["zero_run"] {
		t.Fatalf("found %v", names)
	}
}

func TestDiscoveryRejectsNoiseThatTheModelNames(t *testing.T) {
	prov := &replyProvider{replies: []map[string]any{{"findings": []any{
		map[string]any{"mechanism": "regime_shift", "slice": map[string]any{"site": "west"}, "measure": "wait_minutes"},
		map[string]any{"mechanism": "slice_difference", "slice": map[string]any{"site": "south"}, "measure": "visits"},
	}}}}
	if _, found := discoverWith(t, prov, model.Domain{ID: "goal-only"}, clinicRecords(false)); len(found) != 0 {
		t.Fatalf("noise was confirmed: %#v", found)
	}
}

func TestDetectorStillRunsWhenTheModelFindsSomething(t *testing.T) {
	d := model.Domain{ID: "clinic", PatternVocab: model.PatternVocab{Detectors: []model.PatternDetector{{Mechanism: "closed_clinic", GroupBy: []string{"site", "clinic"}, Metric: "visits", Rule: "zero_run", MinRun: 12}}}}
	prov := &replyProvider{replies: []map[string]any{{"findings": []any{map[string]any{"mechanism": "regime_shift", "slice": map[string]any{"site": "west"}, "measure": "wait_minutes"}}}}}
	_, found := discoverWith(t, prov, d, clinicRecords(true))
	paths := map[string]string{}
	for _, hit := range found {
		paths[hit.Mechanism] = hit.Path
	}
	if paths["regime_shift"] != discoveryPathModelPlan || paths["closed_clinic"] != discoveryPathFallback {
		t.Fatalf("paths %v", paths)
	}
}

func seriesRecords(values []float64) []map[string]any {
	out := make([]map[string]any, len(values))
	for i, v := range values {
		out[i] = map[string]any{"ts": fmt.Sprintf("%05d", i), "series": "a", "value": v}
	}
	return out
}

func TestSingleSeriesNeedsAChangeOverTime(t *testing.T) {
	hit := detectedPattern{Slice: map[string]any{"series": "a"}}
	rejected := func(phi float64) int {
		n := 0
		for seed := int64(0); seed < 400; seed++ {
			rng, level, values := rand.New(rand.NewSource(seed)), 0.0, make([]float64, 72)
			for i := range values {
				level = phi*level + rng.NormFloat64()
				values[i] = level
			}
			if p, _ := seriesChangeTest(hit, seriesRecords(values), "value"); p <= 0.001 {
				n++
			}
		}
		return n
	}
	// Being present in every row used to count as proof, which confirmed all 400.
	if n := rejected(0); n > 8 {
		t.Fatalf("%d of 400 steady series passed", n)
	}
	if n := rejected(1); n > 24 {
		t.Fatalf("%d of 400 drifting series passed", n)
	}
	rng, values := rand.New(rand.NewSource(1)), make([]float64, 72)
	for i := range values {
		values[i] = 40 + rng.NormFloat64()
		if i >= 40 {
			values[i] += 20
		}
	}
	if p, effect := seriesChangeTest(hit, seriesRecords(values), "value"); p > 1e-6 || effect < 15 {
		t.Fatalf("a clear jump gave p=%g effect=%g", p, effect)
	}
	unordered := seriesRecords(values)
	for _, rec := range unordered {
		delete(rec, "ts")
	}
	if p, _ := seriesChangeTest(hit, unordered, "value"); p != 1 {
		t.Fatalf("rows without a time order cannot show a change, got p=%g", p)
	}
}

func TestShortBurstCountsButNoiseDoesNot(t *testing.T) {
	quiet, burst, rest := []float64{}, []float64{}, []float64{}
	for i := 0; i < 264; i++ {
		rest = append(rest, float64(1+i%2))
	}
	for i := 0; i < 24; i++ {
		v := float64(1 + i%2)
		quiet = append(quiet, v)
		if i >= 6 && i < 12 {
			v = 10
		}
		burst = append(burst, v)
	}
	if p := extremeSharePValue(burst, rest); p > 1e-3 {
		t.Fatalf("burst p=%g", p)
	}
	if p := extremeSharePValue(quiet, rest); p < 0.5 {
		t.Fatalf("quiet p=%g", p)
	}
}

func TestScriptThatIgnoresTheDataIsTestedAsAClaim(t *testing.T) {
	f := &Factory{}
	plan := DiscoveryQueryPlan{Kind: "starlark", Measure: "wait_minutes", Starlark: `result = [{"mechanism": "regime_shift", "slice": {"site": "west"}, "support": 60, "effect": 9.0}]`}
	found, err := f.executeDiscoveryPlan(context.Background(), plan, model.Domain{}, InvestigationRequest{}, clinicRecords(true))
	if err != nil || len(found) != 1 || found[0].QueryKind != discoveryKindClaim || found[0].Query != "" {
		t.Fatalf("a constant script would repeat itself on any holdout: %#v %v", found, err)
	}
}

func TestRedundantSlicesCollapse(t *testing.T) {
	records := clinicRecords(true)
	for _, rec := range records {
		if rec["table"] == "waits" {
			rec["door"] = "main"
			if strings.HasSuffix(asString(rec["ts"]), "2:00:00Z") {
				rec["door"] = "side"
			}
		}
	}
	broad := detectedPattern{Mechanism: "regime_shift", Slice: map[string]any{"site": "west"}, Measure: "wait_minutes"}
	narrow := detectedPattern{Mechanism: "slice_difference", Slice: map[string]any{"site": "west", "door": "main"}, Measure: "wait_minutes"}
	got := dropRedundantSlices([]detectedPattern{narrow, broad}, records, "")
	if len(got) != 1 {
		t.Fatalf("one change reported %d times: %#v", len(got), got)
	}
}

func TestScriptsMayUsePythonNoneChecksAndSum(t *testing.T) {
	plan := DiscoveryQueryPlan{Kind: "starlark", Measure: "wait_minutes", Starlark: `
waits = [r["wait_minutes"] for r in records if r.get("site") == "west" and r.get("wait_minutes") is not None]
result = [{"mechanism": "regime_shift", "slice": {"site": "west"}, "effect": sum(waits) / len(waits)}] if waits else []
`}
	found, err := (&Factory{}).executeDiscoveryPlan(context.Background(), plan, model.Domain{}, InvestigationRequest{}, clinicRecords(true))
	if err != nil || len(found) != 1 || found[0].Effect < 20 || found[0].QueryKind != "starlark" {
		t.Fatalf("%#v %v", found, err)
	}
}

func TestSignalsTellAChangedCycleFromAJump(t *testing.T) {
	shapes := func(level, swing float64) string {
		rng, values := rand.New(rand.NewSource(2)), make([]float64, 72)
		for i := range values {
			values[i] = 40 + rng.NormFloat64()/3
			if i >= 30 {
				values[i] += level + swing*float64(1-2*((i/12)%2))
			}
		}
		out := []string{}
		for _, sig := range scanDiscoverySignals(profileDiscoveryTables(seriesRecords(values), nil)) {
			out = append(out, sig.Shape)
		}
		return strings.Join(out, " ")
	}
	if got := shapes(20, 0); got != "level_change_over_time" {
		t.Fatalf("jump: %s", got)
	}
	if got := shapes(0, 9); got != "swing_change_over_time" {
		t.Fatalf("cycle: %s", got)
	}
	cycle := make([]float64, 72)
	for i := range cycle {
		cycle[i] = 40 + float64(i%3)/3
		if i >= 30 {
			cycle[i] += 9 * float64(1-2*((i/12)%2))
		}
	}
	for name, ok := range map[string]bool{"seasonality_break": true, "regime_shift": false} {
		hit := detectedPattern{Mechanism: name, Slice: map[string]any{"series": "a"}}
		if p, _ := seriesChangeTest(hit, seriesRecords(cycle), "value"); (p < 1e-3) != ok {
			t.Fatalf("%s on a changed cycle gave p=%g", name, p)
		}
	}
	if got := shapes(25, 9); !strings.Contains(got, "level") || !strings.Contains(got, "swing") {
		t.Fatalf("both: %s", got)
	}
}

func supplierRecords() []map[string]any {
	rng, out := rand.New(rand.NewSource(4)), []map[string]any{}
	for _, supplier := range []string{"a", "b", "c"} {
		for _, store := range []string{"s1", "s2", "s3", "s4", "s5", "s6"} {
			for i := 0; i < 18; i++ {
				days := 5 + rng.NormFloat64()
				if supplier == "a" {
					days += 4
				}
				out = append(out, map[string]any{"ts": fmt.Sprintf("2026-01-%02d", i+1), "supplier": supplier, "store": store, "days": days})
			}
		}
	}
	return out
}

func TestAPatternSplitIntoPiecesIsReportedWhole(t *testing.T) {
	found := []detectedPattern{{Mechanism: "late_delivery", Slice: map[string]any{"supplier": "a"}, Measure: "days"}}
	for _, store := range []string{"s1", "s2", "s3", "s4", "s5", "s6"} {
		found = append(found, detectedPattern{Mechanism: "late_delivery", Slice: map[string]any{"supplier": "a", "store": store}, Measure: "days"})
	}
	got := verifyDiscoveryFindings(found, supplierRecords(), DiscoveryQueryPlan{Measure: "days"})
	if len(got) != 1 || len(got[0].Slice) != 1 {
		t.Fatalf("the whole supplier is late, not separate stores: %#v", got)
	}
	// One late store is not a late supplier.
	records := supplierRecords()
	for _, rec := range records {
		if rec["supplier"] == "a" && rec["store"] != "s1" {
			rec["days"] = rec["days"].(float64) - 4
		}
	}
	got = verifyDiscoveryFindings(found[:2], records, DiscoveryQueryPlan{Measure: "days"})
	if len(got) != 1 || len(got[0].Slice) != 2 {
		t.Fatalf("only one store is late: %#v", got)
	}
}

func TestTheFieldsOwnCheckNamesAnEvent(t *testing.T) {
	d := model.Domain{ID: "clinics", PatternVocab: model.PatternVocab{
		Mechanisms: []string{"closed_clinic", "low_demand"},
		Detectors:  []model.PatternDetector{{Mechanism: "closed_clinic", GroupBy: []string{"site", "clinic"}, Metric: "visits", Rule: "zero_run", MinRun: 12}},
	}}
	guess := map[string]any{"mechanism": "low_demand", "slice": map[string]any{"site": "south", "clinic": "south-a"}, "measure": "visits"}
	_, found := discoverWith(t, &replyProvider{replies: []map[string]any{{"findings": []any{guess}}}}, d, clinicRecords(true))
	names := []string{}
	for _, hit := range found {
		if hit.Slice["clinic"] == "south-a" {
			names = append(names, hit.Mechanism)
		}
	}
	if len(names) != 1 || names[0] != "closed_clinic" {
		t.Fatalf("one event needs one name, the field's own: %v", names)
	}
}

func TestAShortEventIsNotMergedIntoABroaderClaim(t *testing.T) {
	rng, records := rand.New(rand.NewSource(4)), []map[string]any{}
	for _, store := range []string{"s1", "s2", "s3"} {
		for _, sku := range []string{"a", "b", "c", "d"} {
			for i := 0; i < 72; i++ {
				sold := 20 + 12*rng.NormFloat64()
				if store == "s2" {
					sold += 12
				}
				sold = math.Max(1, math.Round(sold))
				if store == "s2" && sku == "a" && i >= 20 && i < 27 {
					sold = 0
				}
				records = append(records, map[string]any{"store": store, "sku": sku, "sold": sold})
			}
		}
	}
	event := detectedPattern{Mechanism: "stockout", Slice: map[string]any{"store": "s2", "sku": "a"}, Measure: "sold"}
	broad := detectedPattern{Mechanism: "slice_difference", Slice: map[string]any{"store": "s2"}, Measure: "sold"}
	for _, hit := range dropRedundantSlices([]detectedPattern{event, broad}, records, "") {
		if hit.Mechanism == "stockout" {
			return
		}
	}
	t.Fatal("a stockout inside a busy store was dropped")
}

func TestAWeakDetectorHitDoesNotReplaceAModelFinding(t *testing.T) {
	records := clinicRecords(false)
	for _, rec := range records {
		// South is in the middle, so the detector fires on it without evidence.
		if rec["table"] == "waits" {
			rec["wait_minutes"] = rec["wait_minutes"].(float64) + map[string]float64{"north": 0, "south": 7.5, "west": 15}[asString(rec["site"])]
		}
	}
	d := model.Domain{PatternVocab: model.PatternVocab{Detectors: []model.PatternDetector{{Mechanism: "long_wait", GroupBy: []string{"site"}, Metric: "wait_minutes", Rule: "threshold_cross", Threshold: 1, MinRun: 1}}}}
	have := []detectedPattern{
		{Mechanism: "slice_difference", Slice: map[string]any{"site": "south"}, Measure: "wait_minutes", QueryKind: discoveryKindClaim, PValue: 1e-6},
		{Mechanism: "long_wait", Slice: map[string]any{"site": "west"}, Measure: "visits", QueryKind: discoveryKindClaim, PValue: 1e-6},
	}
	got := (&Factory{}).addPackDetectorFindings(context.Background(), d, InvestigationRequest{}, records, have, "wait_minutes", []string{"site"})
	kept := map[string]bool{}
	for _, hit := range got {
		kept[hit.Mechanism+fmt.Sprint(hit.Slice)+hit.Measure] = true
	}
	if !kept["slice_differencemap[site:south]wait_minutes"] {
		t.Fatalf("a detector hit without evidence replaced a finding: %v", kept)
	}
	if !kept["long_waitmap[site:west]visits"] {
		t.Fatalf("a check on one measure replaced a finding on another: %v", kept)
	}
}

func TestAChangeOverTimeUsesThePacksTimeColumn(t *testing.T) {
	rng, values := rand.New(rand.NewSource(3)), make([]float64, 60)
	for i := range values {
		values[i] = 20 + rng.NormFloat64()
		if i >= 30 {
			values[i] += 15
		}
	}
	records := seriesRecords(values)
	for _, rec := range records {
		rec["opened_at"] = rec["ts"]
		delete(rec, "ts")
	}
	d := model.Domain{ID: "wards", PatternVocab: model.PatternVocab{TimeFields: []string{"opened_at"}}}
	claim := map[string]any{"mechanism": "regime_shift", "slice": map[string]any{"series": "a"}, "measure": "value"}
	_, found := discoverWith(t, &replyProvider{replies: []map[string]any{{"findings": []any{claim}}}}, d, records)
	for _, hit := range found {
		if hit.Mechanism == "regime_shift" && hit.LevelShift {
			return
		}
	}
	t.Fatalf("the pack says opened_at is the time column: %#v", found)
}

func TestABroadChangeSurvivesAnEventInsideIt(t *testing.T) {
	rng, records := rand.New(rand.NewSource(8)), []map[string]any{}
	add := func(shift float64) {
		records = nil
		for i := 0; i < 72; i++ {
			for _, door := range []string{"main", "side"} {
				v := 20 + rng.NormFloat64()
				if i >= 36 && (door == "side" || shift > 0) {
					v += 15
				}
				if door == "side" && i >= 50 && i < 56 {
					v += 60
				}
				records = append(records, map[string]any{"ts": fmt.Sprintf("%03d", i), "site": "west", "door": door, "wait": v})
			}
		}
	}
	broad := detectedPattern{Mechanism: "regime_shift", Slice: map[string]any{"site": "west"}, Measure: "wait", LevelShift: true}
	narrow := detectedPattern{Mechanism: "spike", Slice: map[string]any{"site": "west", "door": "side"}, Measure: "wait"}
	has := func(shift float64) bool {
		add(shift)
		for _, hit := range dropRedundantSlices([]detectedPattern{narrow, broad}, records, "") {
			if hit.LevelShift {
				return true
			}
		}
		return false
	}
	if !has(15) {
		t.Fatal("the whole site changed, so the change must be kept beside the burst at one door")
	}
	if has(0) {
		t.Fatal("only one door changed, so the whole site must not be reported")
	}
}
