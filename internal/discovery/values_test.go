package discovery

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func TestScriptRowsKeepDatesAndCodesAsText(t *testing.T) {
	row := starlarkReadyRecords([]map[string]any{{
		"ts": "2026-01-15T10:00:00Z", "day": "2026-01-15", "sku": "1001-RED", "zip": "02139", "big": "1e3",
		"odd": "NaN", "qty": " 12 ", "price": "3.50", "cold": "-4", "n": 7,
	}})[0]
	for key, want := range map[string]any{
		"ts": "2026-01-15T10:00:00Z", "day": "2026-01-15", "sku": "1001-RED", "zip": "02139", "big": "1e3", "odd": "NaN",
		"qty": 12.0, "price": 3.5, "cold": -4.0, "n": 7.0,
	} {
		if row[key] != want {
			t.Errorf("%s became %#v, want %#v", key, row[key], want)
		}
	}
}

// plantedColumns has seven label columns. Only the last one by name matters.
func plantedColumns(n int) []Record {
	rng := rand.New(rand.NewSource(11))
	out := make([]Record, 0, n)
	for i := 0; i < n; i++ {
		fields := map[string]any{"value": 10 + rng.NormFloat64(), "late": false, "status": "done"}
		for _, name := range []string{"aisle", "brand", "city", "depot", "entry", "floor", "zone"} {
			fields[name] = fmt.Sprintf("%s%d", name, rng.Intn(4))
		}
		if fields["zone"] == "zone2" {
			fields["value"] = 14 + rng.NormFloat64()
			fields["late"] = rng.Intn(10) < 8
			if rng.Intn(10) < 8 {
				fields["status"] = "returned"
			}
		}
		out = append(out, Record{ID: fmt.Sprintf("r%d", i), Fields: fields})
	}
	return out
}

func TestCompareSearchesEveryColumn(t *testing.T) {
	got, err := Compare(plantedColumns(600), Options{Measure: "value", MaxDimensions: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Candidates) == 0 || got.Candidates[0].Slice.Dimensions["zone"] != "zone2" {
		t.Fatalf("the planted column was not searched: %#v", got.Candidates)
	}
}

func TestCompareSaysWhatItLeftOut(t *testing.T) {
	rows := plantedColumns(300)
	for i := range rows {
		for c := 0; c < 20; c++ {
			rows[i].Fields[fmt.Sprintf("extra%02d", c)] = fmt.Sprint("v", (i+c)%3)
		}
	}
	got, err := Compare(rows, Options{Measure: "value"})
	if err != nil {
		t.Fatal(err)
	}
	if !got.Truncated || !strings.Contains(got.Warning, "column combinations were compared") {
		t.Fatalf("a shortened search was not reported: truncated=%v warning=%q", got.Truncated, got.Warning)
	}
	if got.Candidates[0].Slice.Dimensions["zone"] != "zone2" {
		t.Fatalf("single columns must come before combinations: %#v", got.Candidates[0])
	}
}

func TestCompareReadsOutcomesThatAreNotNumbers(t *testing.T) {
	rows := plantedColumns(400)
	for outcome, level := range map[string]string{"late": "", "status": ""} {
		got, err := Compare(rows, Options{Outcome: outcome, MaxDimensions: 1})
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Candidates) == 0 {
			t.Fatalf("outcome %s gave no candidates", outcome)
		}
		top := got.Candidates[0]
		if top.Slice.Dimensions["zone"] != "zone2" || top.Rate == nil || top.PValue > 1e-6 {
			t.Fatalf("outcome %s: %#v", outcome, top)
		}
		if outcome == "status" && top.OutcomeLevel == level {
			t.Fatalf("a text outcome must say which value differs: %#v", top)
		}
	}
}

func TestDetectComparedPicksItsOwnMeasureOrOutcome(t *testing.T) {
	numbers, flags := []map[string]any{}, []map[string]any{}
	for _, rec := range plantedColumns(300) {
		numbers = append(numbers, map[string]any{"id": rec.ID, "zone": rec.Fields["zone"], "value": rec.Fields["value"]})
		flags = append(flags, map[string]any{"id": rec.ID, "zone": rec.Fields["zone"], "late": rec.Fields["late"]})
	}
	for name, rows := range map[string][]map[string]any{"numbers": numbers, "flags": flags} {
		found := DetectCompared(rows)
		if len(found) == 0 || found[0].Slice["zone"] != "zone2" {
			t.Errorf("%s: %#v", name, found)
		}
	}
}

// Reading a column again for every row would make this take minutes.
func BenchmarkCompareNumericColumns(b *testing.B) {
	rng := rand.New(rand.NewSource(1))
	rows := make([]Record, 6000)
	for i := range rows {
		rows[i] = Record{ID: fmt.Sprint(i), Fields: map[string]any{
			"value": rng.Float64(), "width": rng.Float64() * 50, "height": rng.Float64() * 9, "weight": rng.Float64() * 200,
		}}
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Compare(rows, Options{Measure: "value", GroupBy: []string{"height", "weight", "width"}}); err != nil {
			b.Fatal(err)
		}
	}
}

func TestCompareReadsNumericColumnsOnce(t *testing.T) {
	work := func(n int) float64 {
		rng := rand.New(rand.NewSource(1))
		rows := make([]Record, n)
		for i := range rows {
			rows[i] = Record{ID: fmt.Sprint(i), Fields: map[string]any{"value": rng.Float64(), "width": rng.Float64() * 50, "height": rng.Float64() * 9}}
		}
		return testing.AllocsPerRun(1, func() {
			if _, err := Compare(rows, Options{Measure: "value", GroupBy: []string{"height", "width"}}); err != nil {
				t.Fatal(err)
			}
		})
	}
	small, large := work(1000), work(8000)
	if large > 12*small {
		t.Fatalf("8 times the rows took %.0f times the allocations", large/small)
	}
}

func TestDeclaredRulesDoNotInventConfidence(t *testing.T) {
	rng := rand.New(rand.NewSource(21))
	rules := []model.PatternDetector{
		{Mechanism: "m", Metric: "qty", Rule: "zero_run", MinRun: 3},
		{Mechanism: "m", Metric: "qty", Rule: "threshold_cross", Threshold: 4, MinRun: 3},
		{Mechanism: "m", Metric: "qty", Rule: "mean_shift", Threshold: 0.01, MinRun: 8},
		{Mechanism: "m", Metric: "qty", Rule: "cluster_count", Threshold: 5},
		{Mechanism: "m", Metric: "gap", Rule: "residual_bias", Threshold: 0.01},
		{Mechanism: "m", Metric: "qty", Rule: "pelt_level"},
		{Mechanism: "m", Metric: "qty", Rule: "pelt_variance"},
	}
	for _, rule := range rules {
		rule.GroupBy = []string{"store"}
		hits, low := 0, 0
		for trial := 0; trial < 100; trial++ {
			rows := []map[string]any{}
			for store := 0; store < 4; store++ {
				for day := 0; day < 40+rng.Intn(5); day++ {
					rows = append(rows, map[string]any{
						"store": fmt.Sprint("s", store), "ts": fmt.Sprintf("2026-01-%03d", day),
						"qty": float64(rng.Intn(6)) * float64(rng.Intn(2)), "gap": rng.NormFloat64(),
					})
				}
			}
			for _, hit := range DetectDeclared(rows, model.PatternVocab{Detectors: []model.PatternDetector{rule}}) {
				hits++
				if hit.PValue <= 0.05 {
					low++
				}
			}
		}
		if hits == 0 && !strings.HasPrefix(rule.Rule, "pelt") {
			t.Errorf("%s never fired, so this proves nothing", rule.Rule)
		}
		if low > 400*8/100 {
			t.Errorf("%s: %d of 400 quiet series got a p-value under 0.05", rule.Rule, low)
		}
	}
}

func TestDeclaredRulesAreSureOfARealRun(t *testing.T) {
	rng := rand.New(rand.NewSource(2))
	rows := []map[string]any{}
	for day := 0; day < 60; day++ {
		qty := 5 + rng.NormFloat64()
		if day >= 30 {
			qty = 0
		}
		rows = append(rows, map[string]any{"store": "s1", "ts": fmt.Sprintf("2026-%03d", day), "qty": qty})
	}
	found := DetectDeclared(rows, model.PatternVocab{Detectors: []model.PatternDetector{{Mechanism: "stockout", GroupBy: []string{"store"}, Metric: "qty", Rule: "zero_run", MinRun: 8}}})
	if len(found) != 1 || found[0].PValue > 1e-6 {
		t.Fatalf("%#v", found)
	}
}

func TestZeroRunNeedsZerosInItsOwnMeasure(t *testing.T) {
	hit := Pattern{Mechanism: "zero_run", Slice: map[string]any{"store": "s1"}, Measure: "qty", Effect: 12}
	rows := func(qty func(day int) float64) []map[string]any {
		out := []map[string]any{}
		for day := 0; day < 20; day++ {
			out = append(out, map[string]any{"id": fmt.Sprint("row-", day), "store": "s1", "ts": fmt.Sprintf("2026-02-%02dT00:00:00Z", day+1), "returns": 0.0, "qty": qty(day)})
		}
		return out
	}
	if holdoutSupports(hit, rows(func(int) float64 { return 6 })) {
		t.Fatal("rows that sold something confirmed a run of zeros")
	}
	if holdoutSupports(hit, rows(func(day int) float64 { return float64(day % 2) })) {
		t.Fatal("scattered zeros are not a run")
	}
	if !holdoutSupports(hit, rows(func(int) float64 { return 0 })) {
		t.Fatal("a run of zeros was not confirmed")
	}
}

func TestAShiftAwayFromTheMiddleIsStillSignificant(t *testing.T) {
	det := model.PatternDetector{Mechanism: "regime_shift", GroupBy: []string{"series_id"}, Rule: "mean_shift", Metric: "value", Threshold: 8, MinRun: 6}
	series := func(shift float64) []map[string]any {
		rng := rand.New(rand.NewSource(7))
		rows := []map[string]any{}
		for hour := 0; hour < 72; hour++ {
			value := 44 + rng.Float64()
			if hour >= 42 {
				value += shift
			}
			rows = append(rows, map[string]any{"ts": fmt.Sprintf("2026-03-%02dT%02d:00:00Z", 1+hour/24, hour%24), "series_id": "a", "value": value})
		}
		return rows
	}
	d := model.Domain{ID: "d", PatternVocab: model.PatternVocab{SliceKeys: []string{"series_id"}, Detectors: []model.PatternDetector{det}}}
	declared := DetectDeclared(series(20), d.PatternVocab)
	_, scripted, err := (&Loop{}).RunDetectorBaseline(context.Background(), d, Request{}, series(20))
	if err != nil {
		t.Fatal(err)
	}
	for name, found := range map[string][]Pattern{"declared": declared, "scripted": scripted} {
		if len(found) != 1 || found[0].PValue > 1e-6 || found[0].Onset != "2026-03-02T18:00:00Z" || math.Abs(found[0].Effect-20) > 0.5 {
			t.Fatalf("%s: a shift of 20 at hour 42 gives %#v", name, found)
		}
	}
	if found := DetectDeclared(series(0), d.PatternVocab); len(found) != 0 {
		t.Fatalf("a flat series gives %#v", found)
	}
}
