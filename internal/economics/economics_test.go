package economics

import (
	"fmt"
	"math"
	"math/rand"
	"strings"
	"testing"
)

func near(t *testing.T, what string, got, want, within float64) {
	t.Helper()
	if math.Abs(got-want) > within {
		t.Fatalf("%s is %v, want %v within %v", what, got, want, within)
	}
}

func inSlice(rows []map[string]any, col string, value any) func(int) Side {
	return func(i int) Side {
		if rows[i][col] == value {
			return SideAffected
		}
		return SideBaseline
	}
}

// shop sells two products in three stores. Store S3 loses `lost` units a day.
func shop(days int, lost float64) []map[string]any {
	rng := rand.New(rand.NewSource(3))
	rows := []map[string]any{
		{"table": "products", "item_id": "A", "unit_price": 10.0, "unit_cost": 6.0},
		{"table": "products", "item_id": "B", "unit_price": 100.0, "unit_cost": 50.0},
	}
	for day := range days {
		for _, store := range []string{"S1", "S2", "S3"} {
			for _, item := range []string{"A", "B"} {
				units := 20 + rng.NormFloat64()
				if store == "S3" {
					units -= lost
				}
				rows = append(rows, map[string]any{"table": "sales", "ts": fmt.Sprintf("2026-01-%02d", day+1), "store_id": store, "item_id": item, "units": units})
			}
		}
	}
	return rows
}

func sales(rows []map[string]any) []map[string]any {
	out := []map[string]any{}
	for _, row := range rows {
		if row["table"] == "sales" {
			out = append(out, row)
		}
	}
	return out
}

func TestALossIsValuedFromTheProductTable(t *testing.T) {
	rows := shop(28, 5)
	pool := sales(rows)
	got := NewValuer(rows, Economics{}).Estimate(pool, "units", map[string]any{"store_id": "S3"}, inSlice(pool, "store_id", "S3"))
	if !got.Known() {
		t.Fatalf("impact is unknown: %s", got.Reason)
	}
	// 28 days, 5 units a day, at margins of 4 and 50.
	want := -28.0 * 5 * (4 + 50)
	near(t, "expected", got.Amount.Expected, want, 0.1*-want)
	if got.Amount.Low > want || got.Amount.High < want || got.Amount.High >= 0 {
		t.Fatalf("the interval %v to %v should hold %v and leave out zero", got.Amount.Low, got.Amount.High, want)
	}
	if got.Amount.RiskAdjusted != got.Amount.High || !got.Material {
		t.Fatalf("a clear loss must be material at its cautious end: %+v", got.Amount)
	}
	if strings.Join(got.Inputs, ",") != "products.unit_cost,products.unit_price,units" {
		t.Fatalf("inputs = %v", got.Inputs)
	}
}

func TestTheIntervalHoldsTheTruthAboutAsOftenAsItSays(t *testing.T) {
	rng := rand.New(rand.NewSource(11))
	held, runs := 0, 400
	for range runs {
		rows := []map[string]any{}
		for i := range 80 {
			margin := 50 + 10*rng.NormFloat64()
			store := "S1"
			if i%4 == 0 {
				store, margin = "S2", margin-5
			}
			rows = append(rows, map[string]any{"store_id": store, "gross_margin": margin})
		}
		got := NewValuer(rows, Economics{}).Estimate(rows, "gross_margin", map[string]any{"store_id": "S2"}, inSlice(rows, "store_id", "S2"))
		if got.Amount.Low <= -100 && got.Amount.High >= -100 {
			held++
		}
	}
	if share := float64(held) / float64(runs); share < 0.92 {
		t.Fatalf("the 95%% interval held the truth in %.0f%% of runs", 100*share)
	}
}

func TestAMissingInputIsUnknownAndNotZero(t *testing.T) {
	rows := []map[string]any{}
	for i := range 40 {
		rows = append(rows, map[string]any{"store_id": fmt.Sprint("S", i%2), "units": float64(10 + i%2*5), "on_hand": 50.0, "lead_time_days": 3.0})
	}
	v := NewValuer(rows, Economics{})
	slice := map[string]any{"store_id": "S1"}
	for measure, missing := range map[string]string{"units": RoleUnitCost, "on_hand": RoleCarryingRate, "lead_time_days": "a money value for lead_time_days"} {
		got := v.Estimate(rows, measure, slice, inSlice(rows, "store_id", "S1"))
		if got.Known() || got.Material || !strings.HasPrefix(got.Reason, "impact unknown") || !strings.Contains(strings.Join(got.Missing, ","), missing) {
			t.Fatalf("%s: %+v", measure, got)
		}
	}
	// The same rows with the rates given.
	v = NewValuer(rows, Economics{Currency: "EUR", Rates: map[string]float64{RoleUnitMargin: 2}})
	got := v.Estimate(rows, "units", slice, inSlice(rows, "store_id", "S1"))
	if !got.Known() || got.Currency != "EUR" {
		t.Fatalf("impact = %+v", got)
	}
	near(t, "expected", got.Amount.Expected, 20*5*2, 1e-6)
}

func TestALiftThatLosesMarginRanksBelowASmallerProfitableOne(t *testing.T) {
	rng := rand.New(rand.NewSource(5))
	rows := []map[string]any{}
	for i := range 300 {
		promo, units, price := "none", 20+rng.NormFloat64(), 10.0
		switch i % 3 {
		case 1:
			promo, units, price = "deep", 40+rng.NormFloat64(), 6.5
		case 2:
			promo, units, price = "light", 24+rng.NormFloat64(), 9.8
		}
		rows = append(rows, map[string]any{"promo": promo, "units": units, "unit_price": price, "unit_cost": 6.0})
	}
	v := NewValuer(rows, Economics{})
	against := func(promo string) *Impact {
		return v.Estimate(rows, "units", map[string]any{"promo": promo}, func(i int) Side {
			switch rows[i]["promo"] {
			case promo:
				return SideAffected
			case "none":
				return SideBaseline
			}
			return SideNone
		})
	}
	deep, light := against("deep"), against("light")
	if !deep.UnprofitableLift || deep.Amount.Expected > -5000 {
		t.Fatalf("the deep promotion sells more and loses money: %+v %+v", deep, deep.Amount)
	}
	if light.UnprofitableLift || light.Amount.Expected <= 0 || Compare(light, deep) >= 0 {
		t.Fatalf("the light promotion must rank first: %+v %+v", light, light.Amount)
	}
}

func TestRankingPutsMoneyBeforeUnknownBeforeTrivial(t *testing.T) {
	of := func(risk float64, material bool) *Impact {
		return &Impact{Amount: &Amount{Expected: risk, RiskAdjusted: risk}, Material: material}
	}
	big, small, unknown, trivial := of(-900, true), of(50, true), Unknown("no cost"), of(0.1, false)
	order := []*Impact{big, small, unknown, trivial}
	for i := range order {
		for j := range order {
			if got := Compare(order[i], order[j]); (got < 0) != (i < j) || (got > 0) != (i > j) {
				t.Fatalf("Compare(%d, %d) = %d", i, j, got)
			}
		}
	}
	if Compare(nil, unknown) != 0 {
		t.Fatal("a finding nobody weighed is an unknown one")
	}
}

func TestAChangeIsMeasuredAgainstWhatMovedEverywhere(t *testing.T) {
	rng := rand.New(rand.NewSource(9))
	rows, sides := []map[string]any{}, []Side{}
	for day := range 60 {
		for _, store := range []string{"S1", "S2", "S3"} {
			margin := 100 + 2*rng.NormFloat64()
			side := SidePeersBefore
			if day >= 30 {
				margin, side = margin*1.5, SidePeersAfter
			}
			if store == "S1" {
				side = SideBaseline
				if day >= 30 {
					margin, side = margin-30, SideAffected
				}
			}
			rows, sides = append(rows, map[string]any{"store_id": store, "gross_margin": margin}), append(sides, side)
		}
	}
	got := NewValuer(rows, Economics{}).Estimate(rows, "gross_margin", map[string]any{"store_id": "S1"}, func(i int) Side { return sides[i] })
	near(t, "expected", got.Amount.Expected, -900, 90)
}

func TestEachKindOfCostHasItsFormula(t *testing.T) {
	cases := []struct {
		name, measure string
		row           map[string]any
		econ          Economics
		each          float64
	}{
		{"unmet units", "unmet_units", map[string]any{"unmet_units": 3.0, "unit_margin": 2.0}, Economics{Rates: map[string]float64{RolePenalty: 0.5}}, -6.5},
		{"stock", "on_hand", map[string]any{"on_hand": 365.0, "unit_cost": 10.0, "annual_carrying_rate": 0.2, "holding_days": 7.0}, Economics{}, -14},
		{"waste", "waste_units", map[string]any{"waste_units": 4.0, "unit_cost": 3.0}, Economics{}, -12},
		{"returns", "returned_qty", map[string]any{"returned_qty": 2.0, "unit_price": 9.0, "margin_rate": 0.5}, Economics{}, -9},
		{"hours", "labor_hours", map[string]any{"labor_hours": 2.0, "hourly_wage": 15.0}, Economics{}, -30},
		{"minutes", "labor_minutes", map[string]any{"labor_minutes": 30.0}, Economics{Rates: map[string]float64{RoleWage: 20}}, -10},
		{"money", "shipping_cost", map[string]any{"shipping_cost": 7.0}, Economics{}, -7},
		{"revenue", "revenue", map[string]any{"revenue": 100.0, "margin_pct": 30.0}, Economics{}, 30},
		{"revenue and goods", "net_sales", map[string]any{"net_sales": 100.0, "cogs": 60.0}, Economics{}, 40},
		{"named by the caller", "v1", map[string]any{"v1": 5.0, "c9": 1.0, "p9": 3.0}, Economics{Columns: map[string]string{RoleUnits: "v1", RoleUnitCost: "c9", RoleUnitPrice: "p9"}}, 10},
	}
	for _, c := range cases {
		rows := []map[string]any{}
		for i := range 20 {
			row := map[string]any{"slice": i%2 == 0}
			for col, value := range c.row {
				row[col] = value
			}
			if i%2 == 1 {
				row[c.measure] = 0.0
				if _, ok := row["cogs"]; ok {
					row["cogs"] = 0.0
				}
			}
			rows = append(rows, row)
		}
		got := NewValuer(rows, c.econ).Estimate(rows, c.measure, map[string]any{"slice": true}, inSlice(rows, "slice", true))
		if !got.Known() {
			t.Fatalf("%s: %s", c.name, got.Reason)
		}
		near(t, c.name, got.Amount.Expected, 10*c.each, 1e-6)
	}
}

func TestAStockoutCostsTheUsualSalesOfThatProduct(t *testing.T) {
	rows := []map[string]any{}
	for day := range 40 {
		for store, units := range map[string]float64{"S1": 10, "S2": 30} {
			out := store == "S2" && day >= 30
			if out {
				units = 0
			}
			rows = append(rows, map[string]any{"store_id": store, "stockout": out, "units_sold": units, "unit_margin": 2.0})
		}
	}
	got := NewValuer(rows, Economics{}).Estimate(rows, "stockout", map[string]any{"store_id": "S2"}, inSlice(rows, "store_id", "S2"))
	near(t, "expected", got.Amount.Expected, -10*30*2, 1e-6)
}

func TestAmbiguousColumnsHaveNoRole(t *testing.T) {
	v := NewValuer(nil, Economics{})
	for col, want := range map[string]string{
		"sales_qty": RoleUnits, "unitsSold": RoleUnits, "unit_price": RoleUnitPrice, "list_price": "", "competitor_price": "",
		"unit_cost": RoleUnitCost, "gross_margin_usd": RoleMargin, "margin_pct": RoleMarginRate, "forecast_units": "", "order_qty": "",
		"sales": "", "stock_qty": RoleOnHand, "days_out_of_stock": "", "order_count": "", "discount_code": "", "return_rate": "", "label": "",
	} {
		if got := v.roleOf(col); got != want {
			t.Errorf("%s reads as %q, want %q", col, got, want)
		}
	}
}

func TestADearProductIsNotAnEffectOfItsPrice(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	rows := []map[string]any{}
	for i := range 200 {
		item, units, margin := "cheap", 20+rng.NormFloat64(), 1.0
		if i%2 == 0 {
			item, units, margin = "dear", units-3, 50
		}
		rows = append(rows, map[string]any{"item_id": item, "units": units, "unit_margin": margin})
	}
	v, slice := NewValuer(rows, Economics{}), map[string]any{"item_id": "dear"}
	got := v.Estimate(rows, "units", slice, inSlice(rows, "item_id", "dear"))
	near(t, "expected", got.Amount.Expected, -100*3*50, 2500)
	if got := v.Estimate(rows, "unit_margin", slice, inSlice(rows, "item_id", "dear")); got.Known() {
		t.Fatalf("another product's margin is no baseline: %+v", got.Amount)
	}
}

func TestATableWithSeveralMatchesDescribesNothing(t *testing.T) {
	rows := shop(10, 5)
	rows = append(rows, map[string]any{"table": "products", "item_id": "A", "unit_price": 99.0, "unit_cost": 1.0})
	pool := sales(rows)
	got := NewValuer(rows, Economics{}).Estimate(pool, "units", map[string]any{"store_id": "S3"}, inSlice(pool, "store_id", "S3"))
	if got.Known() {
		t.Fatalf("two prices for one product must not be guessed between: %+v", got.Amount)
	}
}

func TestEconomicsRefusesWhatItCannotUse(t *testing.T) {
	for _, e := range []Economics{
		{Columns: map[string]string{"color": "c"}}, {Rates: map[string]float64{"color": 1}},
		{Rates: map[string]float64{RoleUnitCost: -1}}, {Rates: map[string]float64{RoleUnitCost: math.NaN()}}, {MinMaterial: -1},
	} {
		if e.Validate() == nil {
			t.Errorf("%+v was accepted", e)
		}
	}
	if err := (Economics{Rates: map[string]float64{RoleUnitCost: 1}, MinMaterial: 5}).Validate(); err != nil {
		t.Fatal(err)
	}
}
