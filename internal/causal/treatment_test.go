package causal

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"strings"
	"testing"
)

// promotions plants an effect of 4 in flagship stores and 1 in the others. Season,
// holidays, and store tier move both the discount and the sales. With hidden set,
// the discount does nothing, and demand that no column shows drives both.
func promotions(seed int64, hidden bool) []map[string]any {
	rng := rand.New(rand.NewSource(seed))
	var rows []map[string]any
	for store := 0; store < 40; store++ {
		tier, effect, level := "standard", 1.0, 20.0
		if store%4 == 0 {
			tier, effect, level = "flagship", 4, 60
		}
		drift := rng.NormFloat64()
		for week := 0; week < 60; week++ {
			season := math.Sin(2 * math.Pi * float64(week%52) / 52)
			holiday := 0
			if week%13 == 12 {
				holiday = 1
			}
			drift = 0.8*drift + 0.6*rng.NormFloat64()
			discount := 2 + 1.5*season*season + 2*float64(holiday) + level/30 + rng.NormFloat64()
			sales := level + 8*season*season + 10*float64(holiday) + effect*discount + 2*rng.NormFloat64()
			if hidden {
				discount += drift
				sales += 6*drift - effect*discount
			}
			rows = append(rows, map[string]any{"store": fmt.Sprintf("S%02d", store), "week": week, "season": season, "holiday": holiday, "tier": tier, "discount": discount, "sales": sales})
		}
	}
	return rows
}

var promoSpec = TreatmentSpec{Outcome: "sales", Treatment: "discount", Confounders: []string{"season", "holiday", "tier"}, Segments: []string{"tier"}, Unit: "store", Time: "week"}

func check(t *testing.T, e TreatmentEffect, kind string) Refutation {
	t.Helper()
	for _, c := range e.Checks {
		if c.Kind == kind {
			return c
		}
	}
	t.Fatalf("no %s in %+v", kind, e.Checks)
	return Refutation{}
}

func TestTreatmentRecoversPlantedEffectsPerSegment(t *testing.T) {
	got, err := EstimateTreatment(context.Background(), promotions(1, false), promoSpec)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]float64{"flagship": 4, "standard": 1}
	for _, s := range got.Segments {
		if math.Abs(s.Estimate-want[s.Value]) > 0.2 || s.Low > want[s.Value] || s.High < want[s.Value] || !s.Differs {
			t.Errorf("%s: %+v, want %g", s.Value, s, want[s.Value])
		}
	}
	if len(got.Segments) != 2 || got.Verdict != Supported {
		t.Errorf("segments %+v verdict %s checks %+v", got.Segments, got.Verdict, got.Checks)
	}
	// Without the adjustment the same rows mislead by a wide margin.
	if math.Abs(got.Unadjusted-1.75) < 2 {
		t.Errorf("the fixture is not confounded: %g", got.Unadjusted)
	}
	if got.Hidden.ToRemove < 0.3 || got.Hidden.Fragile {
		t.Errorf("hidden bias %+v", got.Hidden)
	}
}

func TestTreatmentIntervalsCoverTheTruth(t *testing.T) {
	covered, supported := 0, 0
	const runs = 40
	for seed := int64(100); seed < 100+runs; seed++ {
		got, err := EstimateTreatment(context.Background(), promotions(seed, false), promoSpec)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range got.Segments {
			if want := map[string]float64{"flagship": 4, "standard": 1}[s.Value]; s.Low <= want && want <= s.High {
				covered++
			}
		}
		if got.Verdict == Supported {
			supported++
		}
	}
	if covered < 2*runs*88/100 || supported < runs*80/100 {
		t.Fatalf("covered %d of %d, supported %d of %d", covered, 2*runs, supported, runs)
	}
}

func TestPlaceboFlagsAHiddenCause(t *testing.T) {
	got, err := EstimateTreatment(context.Background(), promotions(2, true), promoSpec)
	if err != nil {
		t.Fatal(err)
	}
	if got.Effect.PValue > 0.01 {
		t.Fatalf("the fixture shows no false effect: %+v", got.Effect)
	}
	if check(t, got, "placebo_treatment").Passed || got.Verdict != Refuted {
		t.Fatalf("a hidden cause was missed: %s %+v", got.Verdict, got.Checks)
	}
}

func TestSubsetStabilityFlagsACauseThatComesAndGoes(t *testing.T) {
	rows := promotions(3, false)
	rng := rand.New(rand.NewSource(9))
	for _, row := range rows {
		// In the later weeks a rival's closure lifts both, without any memory, so
		// the order of events cannot give it away.
		if row["week"].(int) >= 30 {
			shock := 2 * rng.NormFloat64()
			row["discount"] = row["discount"].(float64) + shock
			row["sales"] = row["sales"].(float64) + 9*shock
		}
	}
	got, err := EstimateTreatment(context.Background(), rows, promoSpec)
	if err != nil {
		t.Fatal(err)
	}
	if c := check(t, got, "subset_stability"); c.Passed || got.Verdict != Refuted {
		t.Fatalf("an unstable effect passed: %+v %s", c, got.Verdict)
	}
}

func TestTreatmentWithoutTimeIsUntested(t *testing.T) {
	spec := promoSpec
	spec.Time = ""
	got, err := EstimateTreatment(context.Background(), promotions(4, false), spec)
	if err != nil {
		t.Fatal(err)
	}
	if got.Verdict != NotTestable {
		t.Fatalf("verdict %s %+v", got.Verdict, got.Notes)
	}
}

func TestHeldColumnsAndWeeklyTreatments(t *testing.T) {
	var rows []map[string]any
	spec := TreatmentSpec{Outcome: "sales", Treatment: "promo", Hold: []string{"store"}, Unit: "store", Time: "week"}
	covered := 0
	for seed := int64(0); seed < 40; seed++ {
		rows = weeklyPromo(seed)
		got, err := EstimateTreatment(context.Background(), rows, spec)
		if err != nil {
			t.Fatal(err)
		}
		// 1,500 rows are only 50 promotions decisions, and the interval has to say so.
		if got.Clusters != 50 || got.Effect.High-got.Effect.Low < 2 {
			t.Fatalf("effect %+v over %d clusters", got.Effect, got.Clusters)
		}
		if got.Effect.Low <= 5 && got.Effect.High >= 5 {
			covered++
		}
	}
	if covered < 35 {
		t.Fatalf("the interval covered the truth %d times out of 40", covered)
	}
	spec.Hold = []string{"week"}
	if _, err := EstimateTreatment(context.Background(), rows, spec); err == nil || !strings.Contains(err.Error(), "does not vary") {
		t.Fatalf("a treatment that is fixed within weeks: %v", err)
	}
}

func weeklyPromo(seed int64) []map[string]any {
	rng := rand.New(rand.NewSource(seed))
	var rows []map[string]any
	for week := 0; week < 50; week++ {
		promo, shock := rng.Intn(2), 3*rng.NormFloat64()
		for store := 0; store < 30; store++ {
			rows = append(rows, map[string]any{"store": store, "week": week, "promo": promo, "sales": float64(10*store) + 5*float64(promo) + shock + rng.NormFloat64()})
		}
	}
	return rows
}

func TestTreatmentRefusesWhatItCannotAnswer(t *testing.T) {
	rows := promotions(6, false)
	for i, row := range rows {
		row["copy"], row["id"], row["same"] = row["discount"], fmt.Sprintf("r%d", i), 1
	}
	for name, c := range map[string]struct {
		rows []map[string]any
		spec TreatmentSpec
		want string
	}{
		"no names":        {rows, TreatmentSpec{}, "two columns"},
		"used twice":      {rows, TreatmentSpec{Outcome: "sales", Treatment: "discount", Confounders: []string{"sales"}}, "used twice"},
		"few rows":        {rows[:20], promoSpec, "too few"},
		"constant":        {rows, TreatmentSpec{Outcome: "sales", Treatment: "same"}, "must both vary"},
		"too many levels": {rows, TreatmentSpec{Outcome: "sales", Treatment: "discount", Confounders: []string{"id"}}, "hold"},
		"fully explained": {rows, TreatmentSpec{Outcome: "sales", Treatment: "discount", Confounders: []string{"copy"}}, "nothing to compare"},
		"flat confounder": {rows, TreatmentSpec{Outcome: "sales", Treatment: "discount", Confounders: []string{"same"}}, "does not vary"},
		"bad segment":     {rows, TreatmentSpec{Outcome: "sales", Treatment: "discount", Segments: []string{"id"}}, "segment"},
	} {
		if _, err := EstimateTreatment(context.Background(), c.rows, c.spec); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := EstimateTreatment(ctx, rows, promoSpec); err == nil {
		t.Error("a cancelled estimate finished")
	}
}
