package rca

import (
	"fmt"
	"testing"
)

func dims5() []string {
	return []string{"store", "category", "region", "channel", "supplier"}
}

func grid(mut func(rec map[string]any)) []Record {
	stores := []string{"n", "s"}
	cats := []string{"dairy", "bakery"}
	regions := []string{"east", "west"}
	channels := []string{"app", "web"}
	suppliers := []string{"a", "b"}
	var out []Record
	id := 0
	for _, store := range stores {
		for _, cat := range cats {
			for _, region := range regions {
				for _, channel := range channels {
					for _, supplier := range suppliers {
						id++
						rec := map[string]any{
							"store": store, "category": cat, "region": region, "channel": channel, "supplier": supplier,
							"baseline": 10.0, "actual": 10.0,
							"orders_baseline": 10.0, "orders_actual": 10.0,
							"visits_baseline": 20.0, "visits_actual": 20.0,
						}
						mut(rec)
						out = append(out, Record{ID: fmt.Sprintf("r%d", id), Fields: rec})
					}
				}
			}
		}
	}
	return out
}

func matchCause(causes []Cause, want map[string]string) bool {
	for _, c := range causes {
		if len(c.Slice) != len(want) {
			continue
		}
		ok := true
		for k, v := range want {
			if c.Slice[k] != v {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

func TestLocalizeOneDimensionFault(t *testing.T) {
	recs := grid(func(rec map[string]any) {
		if rec["store"] == "s" {
			rec["actual"] = 2.0
		}
	})
	got, err := Localize(recs, Options{Dimensions: dims5(), KPI: "kpi"})
	if err != nil {
		t.Fatal(err)
	}
	if !matchCause(got.Causes, map[string]string{"store": "s"}) {
		t.Fatalf("missed 1-d cause: %#v", got.Causes)
	}
}

func TestLocalizeTwoDimensionFault(t *testing.T) {
	recs := grid(func(rec map[string]any) {
		if rec["store"] == "s" && rec["category"] == "dairy" {
			rec["actual"] = 1.0
		}
	})
	got, err := Localize(recs, Options{Dimensions: dims5(), KPI: "kpi"})
	if err != nil {
		t.Fatal(err)
	}
	if !matchCause(got.Causes, map[string]string{"store": "s", "category": "dairy"}) {
		t.Fatalf("missed 2-d cause: %#v", got.Causes)
	}
	if matchCause(got.Causes, map[string]string{"store": "s"}) {
		t.Fatalf("parent slice was not deduplicated: %#v", got.Causes)
	}
}

func TestLocalizeThreeDimensionFault(t *testing.T) {
	recs := grid(func(rec map[string]any) {
		if rec["store"] == "s" && rec["category"] == "dairy" && rec["channel"] == "app" {
			rec["actual"] = 0.5
		}
	})
	got, err := Localize(recs, Options{Dimensions: dims5(), KPI: "kpi"})
	if err != nil {
		t.Fatal(err)
	}
	if !matchCause(got.Causes, map[string]string{"store": "s", "category": "dairy", "channel": "app"}) {
		t.Fatalf("missed 3-d cause: %#v", got.Causes)
	}
}

func TestLocalizeRatioKPI(t *testing.T) {
	recs := grid(func(rec map[string]any) {
		if rec["region"] == "west" {
			rec["orders_actual"] = 2.0
			rec["visits_actual"] = 20.0
		}
	})
	got, err := Localize(recs, Options{Dimensions: dims5(), Numerator: "orders", Denominator: "visits"})
	if err != nil {
		t.Fatal(err)
	}
	if got.KPIKind != "ratio" {
		t.Fatalf("kind=%s", got.KPIKind)
	}
	if !matchCause(got.Causes, map[string]string{"region": "west"}) {
		t.Fatalf("missed ratio cause: %#v", got.Causes)
	}
}

func TestLocalizeNullHasNoCause(t *testing.T) {
	recs := grid(func(map[string]any) {})
	got, err := Localize(recs, Options{Dimensions: dims5(), KPI: "kpi"})
	if err != nil {
		t.Fatal(err)
	}
	if !got.NoPattern || len(got.Causes) != 0 {
		t.Fatalf("null produced %#v", got)
	}
}

func TestLocalizePlantedF1(t *testing.T) {
	cases := []struct {
		name string
		mut  func(map[string]any)
		want map[string]string
	}{
		{"1d", func(rec map[string]any) {
			if rec["store"] == "s" {
				rec["actual"] = 2.0
			}
		}, map[string]string{"store": "s"}},
		{"2d", func(rec map[string]any) {
			if rec["store"] == "s" && rec["category"] == "dairy" {
				rec["actual"] = 1.0
			}
		}, map[string]string{"store": "s", "category": "dairy"}},
		{"3d", func(rec map[string]any) {
			if rec["store"] == "s" && rec["category"] == "dairy" && rec["channel"] == "app" {
				rec["actual"] = 0.5
			}
		}, map[string]string{"store": "s", "category": "dairy", "channel": "app"}},
	}
	hits, pred, gold := 0, 0, 0
	for _, tc := range cases {
		got, err := Localize(grid(tc.mut), Options{Dimensions: dims5(), KPI: "kpi"})
		if err != nil {
			t.Fatal(err)
		}
		gold++
		pred += len(got.Causes)
		if matchCause(got.Causes, tc.want) {
			hits++
		}
	}
	precision := float64(hits) / float64(pred)
	recall := float64(hits) / float64(gold)
	f1 := 0.0
	if precision+recall > 0 {
		f1 = 2 * precision * recall / (precision + recall)
	}
	if f1 < 0.85 {
		t.Fatalf("planted F1 %.3f precision=%.3f recall=%.3f hits=%d pred=%d", f1, precision, recall, hits, pred)
	}
}

func ratioRecord(site string, visits, before, after float64) Record {
	return Record{ID: site, Fields: map[string]any{
		"site": site, "orders_baseline": before, "orders_actual": after,
		"visits_baseline": visits, "visits_actual": visits,
	}}
}

func TestLocalizeRatioNeedsOnlyItsOwnColumns(t *testing.T) {
	recs := []Record{ratioRecord("a", 100, 50, 10), ratioRecord("b", 100, 50, 50)}
	got, err := Localize(recs, Options{Dimensions: []string{"site"}, Numerator: "orders", Denominator: "visits"})
	if err != nil {
		t.Fatal(err)
	}
	if !matchCause(got.Causes, map[string]string{"site": "a"}) {
		t.Fatalf("missed ratio cause: %#v", got.Causes)
	}
}

func TestLocalizeRatioWeighsSlicesByVolume(t *testing.T) {
	recs := []Record{
		ratioRecord("tiny", 1, 1, 0),
		ratioRecord("big", 1000, 500, 300),
		ratioRecord("steady", 1000, 500, 500),
	}
	got, err := Localize(recs, Options{Dimensions: []string{"site"}, Numerator: "orders", Denominator: "visits"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Causes) != 1 || got.Causes[0].Slice["site"] != "big" {
		t.Fatalf("want only the high-volume cause, got %#v", got.Causes)
	}
	if ep := got.Causes[0].Explanatory; ep < 0.9 || ep > 1 {
		t.Fatalf("explanatory power %v, want the slice's share of the change", ep)
	}
}

func TestLocalizeRefusesMissingValues(t *testing.T) {
	for _, bad := range []any{nil, "unknown", "NaN"} {
		rec := ratioRecord("a", 100, 50, 10)
		rec.Fields["orders_actual"] = bad
		if _, err := Localize([]Record{rec, ratioRecord("b", 100, 50, 50)}, Options{Dimensions: []string{"site"}, Numerator: "orders", Denominator: "visits"}); err == nil {
			t.Fatalf("orders_actual=%v was accepted", bad)
		}
	}
}
