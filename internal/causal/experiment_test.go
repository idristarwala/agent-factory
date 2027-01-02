package causal

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"strings"
	"testing"
)

// stores is a history of weekly sales with a shared season, two regions, and noise.
func stores(seed int64, units, weeks int, noise float64) []map[string]any {
	rng := rand.New(rand.NewSource(seed))
	var rows []map[string]any
	for s := 0; s < units; s++ {
		level, swing := 100+10*float64(s%5), float64(s%3)
		for w := 0; w < weeks; w++ {
			rows = append(rows, map[string]any{"store": fmt.Sprintf("S%02d", s), "region": fmt.Sprintf("R%d", s%12), "week": w,
				"sales": level + 10*swing*math.Sin(float64(w)*math.Pi/6) + noise*rng.NormFloat64()})
		}
	}
	return rows
}

// apply runs a design on later weeks with a planted lift.
func apply(seed int64, d Design, units, block int, noise, lift float64) []map[string]any {
	rows := stores(seed, units, 60, noise)
	group, pairs, schedule := map[string]string{}, map[string]int{}, map[string][]string{}
	for _, a := range d.Assignments {
		group[a.Unit], pairs[a.Unit], schedule[a.Unit] = a.Group, a.Pair, a.Schedule
	}
	var out []map[string]any
	for _, row := range rows {
		u, w := row["store"].(string), row["week"].(int)
		arm, pair := group[u], pairs[u]
		if arm == "" {
			arm, pair = group[row["region"].(string)], pairs[row["region"].(string)]
		}
		if s := schedule[u]; s != nil {
			arm = controlGroup
			if k := (w - 40) / block; w >= 40 && k < len(s) {
				arm = s[k]
			}
		}
		if arm == "" {
			continue
		}
		if arm == treatmentGroup && w >= 40 && w < 52 {
			row["sales"] = row["sales"].(float64) + lift
		}
		row["group"], row["pair"] = arm, pair
		out = append(out, row)
	}
	return out
}

var designSpec = DesignSpec{Kind: MatchedPairs, Outcome: "sales", Unit: "store", Time: "week", Region: "region", Periods: 12, MinEffect: 5}

func TestMatchedPairsJoinStoresThatMoveAlike(t *testing.T) {
	d, err := DesignExperiment(context.Background(), stores(1, 30, 60, 2), designSpec)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Assignments) != 30 || d.Comparisons != 15 || !d.Powered {
		t.Fatalf("design %+v", d)
	}
	alike := 0
	for i := 0; i < len(d.Assignments); i += 2 {
		a, b := d.Assignments[i], d.Assignments[i+1]
		if a.Group != treatmentGroup || b.Group != controlGroup || a.Pair != b.Pair {
			t.Fatalf("pair %+v %+v", a, b)
		}
		var x, y int
		_, _ = fmt.Sscanf(a.Unit, "S%d", &x)
		_, _ = fmt.Sscanf(b.Unit, "S%d", &y)
		if x%3 == y%3 {
			alike++
		}
	}
	if alike < 14 {
		t.Fatalf("only %d of 15 pairs share their season", alike)
	}
}

func TestUnderpoweredDesignsSayWhatIsMissing(t *testing.T) {
	spec := designSpec
	spec.MinEffect = 1
	d, err := DesignExperiment(context.Background(), stores(1, 8, 60, 12), spec)
	if err != nil {
		t.Fatal(err)
	}
	if d.Powered || d.Needed <= d.Comparisons || d.Detectable <= 1 || !strings.Contains(strings.Join(d.Notes, " "), "underpowered") {
		t.Fatalf("design %+v", d)
	}
}

// The promised power has to be the share of tests that find the effect, and tests of
// nothing may cry wolf only 5% of the time.
func TestPowerMatchesRepeatedExperiments(t *testing.T) {
	for _, kind := range []string{MatchedPairs, GeoSplit, Switchback} {
		spec := designSpec
		spec.Kind, spec.MinEffect, spec.Block = kind, 4, 2
		units, noise := 24, 14.0
		if kind == GeoSplit {
			noise = 10
		}
		found, false5, promised := 0, 0, 0.0
		const runs = 150
		for i := int64(0); i < runs; i++ {
			spec.Seed = i
			d, err := DesignExperiment(context.Background(), stores(i, units, 60, noise), spec)
			if err != nil {
				t.Fatal(err)
			}
			promised += d.Power / runs
			for _, lift := range []float64{0, 0.04 * d.Baseline} {
				read := ReadoutSpec{Kind: kind, Outcome: "sales", Unit: "store", Time: "week", Group: "group", Region: "region", Start: "40", End: "51"}
				if kind != Switchback {
					read.Pair = "pair"
				}
				got, err := ReadExperiment(context.Background(), apply(1000+i, d, units, 2, noise, lift), read)
				if err != nil {
					t.Fatal(err)
				}
				if got.Lift.PValue < 0.05 {
					if lift == 0 {
						false5++
					} else {
						found++
					}
				}
			}
		}
		power, alarms := float64(found)/runs, float64(false5)/runs
		t.Logf("%s promised %.2f, found %.2f, false alarms %.2f", kind, promised, power, alarms)
		if math.Abs(power-promised) > 0.15 || alarms > 0.11 {
			t.Errorf("%s promised %.2f, found %.2f, false alarms %.2f", kind, promised, power, alarms)
		}
	}
}

func handWorked() []map[string]any {
	// Changes: treated 12, 14, 16 and control 2, 4, 6. The lift is 14 - 4 = 10, both
	// variances are 4, and the standard error is sqrt(4/3 + 4/3) = 1.63299. With 4
	// degrees of freedom t is 2.77645, so the interval is 10 +- 4.53392.
	var rows []map[string]any
	for i, c := range []struct {
		unit, group  string
		base, change float64
	}{{"A", "treatment", 50, 12}, {"B", "treatment", 60, 14}, {"C", "treatment", 70, 16}, {"D", "control", 40, 2}, {"E", "control", 50, 4}, {"F", "control", 60, 6}} {
		for week, y := range []float64{c.base, c.base, c.base + c.change - 1, c.base + c.change + 1} {
			rows = append(rows, map[string]any{"store": c.unit, "group": c.group, "pair": i%3 + 1, "week": fmt.Sprintf("2026-01-%02d", 5+7*week), "sales": y})
		}
	}
	return rows
}

var handSpec = ReadoutSpec{Kind: MatchedPairs, Outcome: "sales", Unit: "store", Time: "week", Group: "group", Start: "2026-01-19", End: "2026-01-26"}

func TestReadoutMatchesAHandWorkedExample(t *testing.T) {
	got, err := ReadExperiment(context.Background(), handWorked(), handSpec)
	if err != nil {
		t.Fatal(err)
	}
	for what, c := range map[string][2]float64{
		"lift": {got.Lift.Estimate, 10}, "se": {got.Lift.SE, 1.63299}, "low": {got.Lift.Low, 5.46608}, "high": {got.Lift.High, 14.53392},
		"counterfactual": {got.Counterfactual, 64}, "percent": {*got.Percent, 15.625}, "treated during": {got.TreatedPost, 74}, "control before": {*got.ControlPre, 50},
	} {
		if math.Abs(c[0]-c[1]) > 1e-4 {
			t.Errorf("%s is %g, want %g", what, c[0], c[1])
		}
	}
	if got.Verdict != Raised || !got.Conclusive() || got.Before == nil || !got.Before.Passed {
		t.Errorf("readout %+v", got)
	}
	// In pairs every gap is 10, so the interval closes on it.
	spec := handSpec
	spec.Pair = "pair"
	if got, err = ReadExperiment(context.Background(), handWorked(), spec); err != nil || got.Lift.Low != 10 || got.Lift.High != 10 {
		t.Errorf("paired %+v %v", got.Lift, err)
	}
	spec = handSpec
	spec.Group, spec.Treated = "", []string{"A", "B", "C"}
	if got, err = ReadExperiment(context.Background(), handWorked(), spec); err != nil || math.Abs(got.Lift.Estimate-10) > 1e-9 {
		t.Errorf("listed units %+v %v", got.Lift, err)
	}
}

func TestAReadoutWithDriftBeforeTheTestIsInvalid(t *testing.T) {
	d, err := DesignExperiment(context.Background(), stores(3, 30, 60, 2), designSpec)
	if err != nil {
		t.Fatal(err)
	}
	rows := apply(4, d, 30, 1, 2, 0)
	for _, row := range rows {
		if row["group"] == treatmentGroup {
			row["sales"] = row["sales"].(float64) + 0.3*float64(row["week"].(int))
		}
	}
	got, err := ReadExperiment(context.Background(), rows, ReadoutSpec{Kind: MatchedPairs, Outcome: "sales", Unit: "store", Time: "week", Group: "group", Pair: "pair", Start: "40", End: "51"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Verdict != Invalid || got.Conclusive() {
		t.Fatalf("drift read as lift: %+v", got)
	}
}

func TestExperimentsRefuseBadRequests(t *testing.T) {
	rows := stores(1, 30, 60, 2)
	for want, change := range map[string]func(*DesignSpec){
		"how long":           func(s *DesignSpec) { s.Periods = 0 },
		"smallest effect":    func(s *DesignSpec) { s.MinEffect = math.NaN() },
		"power must":         func(s *DesignSpec) { s.Power = 1 },
		"unknown kind":       func(s *DesignSpec) { s.Kind = "guess" },
		"region column":      func(s *DesignSpec) { s.Kind, s.Region = GeoSplit, "" },
		"history has":        func(s *DesignSpec) { s.Periods = 20 },
		"from 2 to 15":       func(s *DesignSpec) { s.Pairs = 16 },
		"shorter than":       func(s *DesignSpec) { s.Kind, s.Washout = Switchback, 1 },
		"do not hold":        func(s *DesignSpec) { s.Kind, s.Block = Switchback, 12 },
		"has no single week": func(s *DesignSpec) { s.Kind, s.Region = GeoSplit, "week" },
		"are required":       func(s *DesignSpec) { s.Unit = "" },
	} {
		spec := designSpec
		change(&spec)
		if _, err := DesignExperiment(context.Background(), rows, spec); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("design: %v, want %q", err, want)
		}
	}
	for want, change := range map[string]func(*ReadoutSpec, []map[string]any){
		"start and end":       func(s *ReadoutSpec, _ []map[string]any) { s.End = "" },
		"group column":        func(s *ReadoutSpec, _ []map[string]any) { s.Group = "" },
		"unknown kind":        func(s *ReadoutSpec, _ []map[string]any) { s.Kind = "" },
		"before the test end": func(s *ReadoutSpec, _ []map[string]any) { s.End = "2026-03-01" },
		"periods before":      func(s *ReadoutSpec, _ []map[string]any) { s.Start = "2026-01-05" },
		"has no rows":         func(s *ReadoutSpec, _ []map[string]any) { s.Group, s.Treated = "", []string{"A", "Z"} },
		"both groups":         func(_ *ReadoutSpec, r []map[string]any) { r[0]["group"] = "control" },
		"neither":             func(_ *ReadoutSpec, r []map[string]any) { r[0]["group"] = "maybe" },
		"ISO dates":           func(_ *ReadoutSpec, r []map[string]any) { r[0]["week"] = "first" },
		"one unit of each": func(s *ReadoutSpec, r []map[string]any) {
			s.Pair = "one"
			for _, row := range r {
				row["one"] = 1
			}
		},
	} {
		spec, rows := handSpec, handWorked()
		change(&spec, rows)
		if _, err := ReadExperiment(context.Background(), rows, spec); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("readout: %v, want %q", err, want)
		}
	}
}
