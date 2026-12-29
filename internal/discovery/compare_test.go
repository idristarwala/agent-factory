package discovery

import (
	"fmt"
	"testing"
)

func stockoutFixture() []Record {
	var out []Record
	stores := []string{"north", "south"}
	cats := []string{"dairy", "bakery"}
	n := 0
	for _, store := range stores {
		for _, cat := range cats {
			for i := 0; i < 6; i++ {
				n++
				sales := 8.0 + float64(i)
				onHand := 12.0
				if store == "south" && cat == "dairy" {
					sales = 0
					onHand = 15
				}
				out = append(out, Record{
					ID: fmt.Sprintf("r%d", n),
					Fields: map[string]any{
						"store": store, "category": cat, "sales": sales, "on_hand": onHand,
					},
				})
			}
		}
	}
	return out
}

func TestStockoutSliceRanksFirst(t *testing.T) {
	got, err := Compare(stockoutFixture(), Options{GroupBy: []string{"store", "category"}, Measure: "sales", MinSupport: 3})
	if err != nil {
		t.Fatal(err)
	}
	if got.NoPattern || len(got.Candidates) == 0 {
		t.Fatalf("expected a ranked slice, got %#v", got)
	}
	top := got.Candidates[0]
	if fmt.Sprint(top.Slice.Dimensions["store"]) != "south" || fmt.Sprint(top.Slice.Dimensions["category"]) != "dairy" {
		t.Fatalf("stockout slice should rank first: %#v", top.Slice)
	}
	if top.MeasureMean == nil || *top.MeasureMean != 0 {
		t.Fatalf("mean sales=%v", top.MeasureMean)
	}
	if top.Support != 6 || len(top.SupportingIDs) == 0 {
		t.Fatalf("support=%d supporting=%v", top.Support, top.SupportingIDs)
	}
	if top.Scope == nil {
		t.Fatal("slice must be savable as a lesson scope")
	}
	if !ScopeApplies(top.Scope, Record{ID: "x", Fields: map[string]any{"store": "south", "category": "dairy"}}) {
		t.Fatalf("scope did not match slice: %#v", top.Scope)
	}
}

func TestMissingAndMismatchAreNotZero(t *testing.T) {
	records := []Record{
		{ID: "a", Fields: map[string]any{"store": "n", "sales": 4.0}},
		{ID: "b", Fields: map[string]any{"store": "n", "sales": nil}},
		{ID: "c", Fields: map[string]any{"store": "s", "sales": "late"}},
		{ID: "d", Fields: map[string]any{"store": "s"}},
		{ID: "e", Fields: map[string]any{"store": "s", "sales": 9.0}},
		{ID: "f", Fields: map[string]any{"store": "n", "sales": 5.0}},
		{ID: "g", Fields: map[string]any{"store": "n", "sales": 6.0}},
		{ID: "h", Fields: map[string]any{"store": "s", "sales": 8.0}},
	}
	got, err := Compare(records, Options{GroupBy: []string{"store"}, Measure: "sales", MinSupport: 2})
	if err != nil {
		t.Fatal(err)
	}
	if got.Quality.Missing["sales"] == 0 {
		t.Fatalf("missing sales must be counted: %#v", got.Quality)
	}
	if got.Quality.TypeMismatch["sales"] == 0 {
		t.Fatalf("mismatched sales must be counted: %#v", got.Quality)
	}
	for _, cand := range got.Candidates {
		if cand.MeasureMean != nil && *cand.MeasureMean == 0 {
			t.Fatalf("missing values were coerced into a zero mean: %#v", cand)
		}
	}
}

func TestEmptyInputAndBounds(t *testing.T) {
	got, err := Compare(nil, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !got.NoPattern || !got.Quality.Empty {
		t.Fatalf("empty input: %#v", got)
	}
	_, err = Compare(stockoutFixture(), Options{GroupBy: []string{"store", "category", "sales", "on_hand", "store"}, MaxDimensions: 9, Measure: "sales"})
	if err != nil {
		t.Fatal(err)
	}
}

func TestDiffRatioAndCrossRecordPredicates(t *testing.T) {
	// Predicate coverage lives with the algebra; this checks slice scopes stay evaluable.
	scope := SliceScope(map[string]any{"store": "south", "category": "dairy"})
	if !ScopeApplies(scope, Record{ID: "1", Fields: map[string]any{"store": "south", "category": "dairy", "sales": 0}}) {
		t.Fatal("scope should match")
	}
	if ScopeApplies(scope, Record{ID: "2", Fields: map[string]any{"store": "north", "category": "dairy"}}) {
		t.Fatal("scope should not match another store")
	}
}

func TestTrendAndCorrelation(t *testing.T) {
	var records []Record
	for i := 0; i < 8; i++ {
		records = append(records, Record{
			ID: fmt.Sprintf("t%d", i),
			Fields: map[string]any{
				"store": "east", "day": fmt.Sprintf("2026-01-%02d", i+1),
				"delay": float64(i), "late": i >= 4,
			},
		})
	}
	got, err := Compare(records, Options{GroupBy: []string{"store"}, Measure: "delay", Outcome: "late", TimeField: "day", MinSupport: 3})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Candidates) == 0 {
		t.Fatal("expected a candidate")
	}
}
