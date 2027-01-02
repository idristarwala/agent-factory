package discovery

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/economics"
)

// pricedRows holds a cheap item whose sales are clearly off and a dear one whose
// sales are less clearly off but cost far more. Ten more cheap items are off too,
// so a limit on findings has something to cut.
func pricedRows(seed int64) []map[string]any {
	rng := rand.New(rand.NewSource(seed))
	rows := []map[string]any{{"table": "items", "item_id": "dear", "unit_price": 900.0, "unit_cost": 400.0}}
	add := func(item string, units, spread float64) {
		for day := range 60 {
			rows = append(rows, map[string]any{
				"table": "sales", "ts": fmt.Sprintf("2026-%02d-%02dT00:00:00Z", 1+day/28, 1+day%28), "item_id": item, "units": units + spread*rng.NormFloat64(),
			})
		}
	}
	add("dear", 9, 3)
	for i := range 12 {
		name := fmt.Sprint("cheap", i)
		rows = append(rows, map[string]any{"table": "items", "item_id": name, "unit_price": 1.01, "unit_cost": 1.0})
		add(name, 4, 0.5)
	}
	for i := range 20 {
		name := fmt.Sprint("usual", i)
		rows = append(rows, map[string]any{"table": "items", "item_id": name, "unit_price": 2.0, "unit_cost": 1.0})
		add(name, 20, 3)
	}
	return rows
}

func TestMoneyDecidesWhichFindingsTheLimitKeeps(t *testing.T) {
	rows := pricedRows(1)
	found := []Pattern{}
	for i := range 12 {
		found = append(found, Pattern{Mechanism: "low_sales", Slice: map[string]any{"item_id": fmt.Sprint("cheap", i)}, Measure: "units"})
	}
	found = append(found, Pattern{Mechanism: "low_sales", Slice: map[string]any{"item_id": "dear"}, Measure: "units"})
	kept := filterDiscoveryFindings(found, rows, DiscoveryQueryPlan{Measure: "units"})
	if len(kept) != discoveryGenericCap {
		t.Fatalf("kept %d findings, want the limit of %d", len(kept), discoveryGenericCap)
	}
	top := kept[0]
	if top.Slice["item_id"] != "dear" {
		t.Fatalf("the dear item is not first: %v", top.Slice)
	}
	if !top.Impact.Known() || !top.Impact.Material {
		t.Fatalf("impact = %+v", top.Impact)
	}
	if kept[1].PValue >= top.PValue {
		t.Fatalf("the test needs a more significant finding below the first: %v and %v", kept[1].PValue, top.PValue)
	}
}

func TestWithoutPricesTheOldOrderStandsAndSaysSo(t *testing.T) {
	rows := pricedRows(2)
	for _, row := range rows {
		delete(row, "unit_cost")
	}
	hit := Pattern{Mechanism: "low_sales", Slice: map[string]any{"item_id": "dear"}, Measure: "units"}
	kept := filterDiscoveryFindings([]Pattern{hit}, rows, DiscoveryQueryPlan{Measure: "units"})
	if len(kept) != 1 || kept[0].Impact.Known() || !strings.Contains(kept[0].Impact.Reason, economics.RoleUnitCost) {
		t.Fatalf("kept = %+v", kept)
	}
}

func TestAnAverageIsNotAnAmount(t *testing.T) {
	rows := pricedRows(3)
	v := economics.NewValuer(rows, economics.Economics{})
	hit := Pattern{Slice: map[string]any{"item_id": "dear"}, Measure: "units", Basis: &Basis{Kind: "sql", Query: "SELECT item_id, avg(units) AS units FROM sales GROUP BY 1"}}
	if got := FindingImpact(hit, rows, v, "units", nil); got.Known() {
		t.Fatalf("a query that has not run has a value: %+v", got)
	}
	hit.computed = []map[string]any{{"item_id": "dear", "units": 3.0}}
	if got := FindingImpact(hit, rows, v, "units", nil); got.Known() || !strings.Contains(got.Reason, "averages") {
		t.Fatalf("impact = %+v", got)
	}
}

func TestAChangeIsValuedFromTheDayItBegan(t *testing.T) {
	rng := rand.New(rand.NewSource(4))
	rows := []map[string]any{}
	for day := range 50 {
		for _, store := range []string{"S1", "S2", "S3"} {
			profit := 100 + rng.NormFloat64()
			if store == "S1" && day >= 30 {
				profit -= 25
			}
			rows = append(rows, map[string]any{"ts": fmt.Sprintf("2026-%02d-%02d", 1+day/28, 1+day%28), "store_id": store, "gross_profit": profit})
		}
	}
	hit := Pattern{Slice: map[string]any{"store_id": "S1"}, Measure: "gross_profit", LevelShift: true}
	got := FindingImpact(hit, rows, economics.NewValuer(rows, economics.Economics{}), "gross_profit", nil)
	if !got.Known() || got.Amount.Expected > -470 || got.Amount.Expected < -530 {
		t.Fatalf("20 days at 25 a day: %+v %+v", got, got.Amount)
	}
	flat := Pattern{Slice: map[string]any{"store_id": "none"}, Measure: "gross_profit", LevelShift: true}
	if got := FindingImpact(flat, rows, economics.NewValuer(rows, economics.Economics{}), "gross_profit", nil); got.Known() {
		t.Fatalf("a slice without rows has a value: %+v", got)
	}
}

func TestCompareRanksByMoneyBeforeItsLimit(t *testing.T) {
	rows := pricedRows(5)
	sales := []Record{}
	for i, row := range rows {
		if row["table"] == "sales" {
			sales = append(sales, Record{ID: fmt.Sprint(i), Fields: row})
		}
	}
	opt := Options{GroupBy: []string{"item_id"}, Measure: "units", MaxSlices: 1}
	plain, err := Compare(sales, opt)
	if err != nil {
		t.Fatal(err)
	}
	opt.Valuer = economics.NewValuer(rows, economics.Economics{})
	weighed, err := Compare(sales, opt)
	if err != nil {
		t.Fatal(err)
	}
	if plain.Candidates[0].Slice.Label == "item_id=dear" || plain.Candidates[0].Impact != nil {
		t.Fatalf("without prices the largest difference is first: %+v", plain.Candidates[0])
	}
	if got := weighed.Candidates[0]; got.Slice.Label != "item_id=dear" || !got.Impact.Known() {
		t.Fatalf("first = %v %+v", got.Slice, got.Impact)
	}
}
