package bizvalue

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixtureCosts() Assumptions {
	return Assumptions{
		ID: "hand", Version: "1.0.0", Currency: "USD", DecisionPolicy: DecisionPolicy,
		Assumed: Rates{
			LostMarginPerUnit: 2, StockoutPenaltyEvent: 1, UnitCost: 4,
			AnnualCarryingRate: 0.25, HoldingDays: 73, AnalystHourlyUSD: 40,
			ManualMinutesPerAlert: 12, ReviewMinutesPerFind: 4, FalseDiscoveryMinutes: 15,
		},
		Sensitivity: map[string]map[string]any{
			"low":  {"lost_margin_per_unit": 1.0, "unit_cost": 2.0, "analyst_hourly_usd": 20.0},
			"high": {"lost_margin_per_unit": 4.0, "unit_cost": 8.0, "analyst_hourly_usd": 80.0},
		},
	}
}

func TestHandCalculatedStockoutOverstockAnalystAndCost(t *testing.T) {
	in := Input{
		DatasetID: "hand", Method: "agent_factory", ComputeCost: 1.20, AlertCount: 10,
		Costs: fixtureCosts(),
		Periods: []Period{{
			ID: "p1", Demand: 10, Available: 6, OnHand: 6, Forecast: 10,
		}},
		Findings: []Finding{
			{ID: "a", Confirmed: true, Correct: true},
			{ID: "b", Confirmed: true, Correct: true},
			{ID: "c", Confirmed: true, Correct: true},
		},
	}
	// Policy replenishes 10-6=4, available=10, unmet=0. Overstock uses on_hand+replenishment.
	got, err := Score(in, "default")
	if err != nil {
		t.Fatal(err)
	}
	if got.StockoutDollars != 0 {
		t.Fatalf("stockout after replenishment = %v", got.StockoutDollars)
	}

	noAction := in
	noAction.Method = "no_action"
	stock, err := Score(noAction, "default")
	if err != nil {
		t.Fatal(err)
	}
	// unmet=4, dollars=4*2+1=9
	if stock.StockoutDollars != 9 {
		t.Fatalf("hand stockout %v want 9", stock.StockoutDollars)
	}

	over := Input{
		DatasetID: "hand", Method: "no_action", Costs: fixtureCosts(),
		Periods: []Period{{ID: "o1", Demand: 10, OnHand: 20, Available: 20, Forecast: 10}},
	}
	overGot, err := Score(over, "default")
	if err != nil {
		t.Fatal(err)
	}
	// excess=10, carrying=10*4*0.25*(73/365)=2.0
	if overGot.OverstockCarryingCost != 2 {
		t.Fatalf("hand carrying %v want 2", overGot.OverstockCarryingCost)
	}

	if got.AnalystHoursSaved != 0.4 {
		// resolved=3*12/60=0.6; review=3*4/60=0.2; saved=0.4. The other 7 alerts still need triage.
		t.Fatalf("analyst hours %v want 0.4", got.AnalystHoursSaved)
	}
	if got.CostPerCorrectFinding == nil || *got.CostPerCorrectFinding != 0.4 {
		if got.CostPerCorrectFinding == nil {
			t.Fatal("cost per correct is undefined")
		}
		t.Fatalf("cost per correct %v", *got.CostPerCorrectFinding)
	}
}

func TestPerfectPredictionsMatchOracle(t *testing.T) {
	base := Input{
		DatasetID: "hand", ComputeCost: 0, AlertCount: 2, Costs: fixtureCosts(),
		Periods:  []Period{{ID: "p", Demand: 8, LatentDemand: 8, OnHand: 3, Forecast: 8, Censored: true, StockoutFlag: true}},
		Findings: []Finding{{ID: "f", Confirmed: true, Correct: true}},
	}
	perfect := base
	perfect.Method = "agent_factory"
	oracle := base
	oracle.Method = "oracle"
	a, err := ScoreReport(perfect)
	if err != nil {
		t.Fatal(err)
	}
	b, err := ScoreReport(oracle)
	if err != nil {
		t.Fatal(err)
	}
	if a.Default.StockoutDollars != b.Default.StockoutDollars || a.Default.OverstockCarryingCost != b.Default.OverstockCarryingCost || a.Default.AnalystHoursSaved != b.Default.AnalystHoursSaved || a.Default.NetValue != b.Default.NetValue {
		t.Fatalf("perfect %#v oracle %#v", a.Default, b.Default)
	}
	if (a.Default.CostPerCorrectFinding == nil) != (b.Default.CostPerCorrectFinding == nil) {
		t.Fatal("oracle cost-per-finding mismatch")
	}
}

func TestZeroCorrectCensoredNegativeSavingsAndInvalidInputs(t *testing.T) {
	zero := Input{
		DatasetID: "hand", Method: "agent_factory", ComputeCost: 3, AlertCount: 1, Costs: fixtureCosts(),
		Findings: []Finding{{ID: "bad", Confirmed: true, Correct: false}},
	}
	got, err := Score(zero, "default")
	if err != nil {
		t.Fatal(err)
	}
	if got.CostPerCorrectFinding != nil {
		t.Fatalf("zero correct findings must be undefined, got %v", *got.CostPerCorrectFinding)
	}

	censored := Input{
		DatasetID: "hand", Method: "no_action", Costs: fixtureCosts(),
		Periods: []Period{{ID: "c", Demand: 0, LatentDemand: 5, OnHand: 0, Available: 0, Censored: true, StockoutFlag: true}},
	}
	cgot, err := Score(censored, "default")
	if err != nil {
		t.Fatal(err)
	}
	// unmet latent 5 * 2 + penalty 1 = 11
	if cgot.StockoutDollars != 11 {
		t.Fatalf("censored stockout %v want 11", cgot.StockoutDollars)
	}

	neg := Input{
		DatasetID: "hand", Method: "agent_factory", AlertCount: 1, Costs: fixtureCosts(),
		Findings: []Finding{
			{ID: "1", Confirmed: true, Correct: false},
			{ID: "2", Confirmed: true, Correct: false},
			{ID: "3", Confirmed: true, Correct: false},
			{ID: "4", Confirmed: true, Correct: false},
		},
	}
	ngot, err := Score(neg, "default")
	if err != nil {
		t.Fatal(err)
	}
	if ngot.AnalystHoursSaved >= 0 {
		t.Fatalf("expected negative analyst savings, got %v", ngot.AnalystHoursSaved)
	}

	bad := fixtureCosts()
	bad.Assumed.UnitCost = -1
	if err := ValidateAssumptions(bad); err == nil {
		t.Fatal("negative cost must fail")
	}
	mismatch := Input{DatasetID: "hand", Method: "oracle", Currency: "EUR", Costs: fixtureCosts()}
	if _, err := Score(mismatch, "default"); err == nil {
		t.Fatal("mismatched currencies must fail")
	}
}

func TestConfigChangeAltersValueAndCSVRoundTrip(t *testing.T) {
	in := Input{
		DatasetID: "hand", Method: "no_action", Costs: fixtureCosts(),
		Periods: []Period{{ID: "p", Demand: 10, OnHand: 6, Available: 6}},
	}
	a, err := Score(in, "default")
	if err != nil {
		t.Fatal(err)
	}
	in.Costs.Assumed.LostMarginPerUnit = 5
	b, err := Score(in, "default")
	if err != nil {
		t.Fatal(err)
	}
	if a.StockoutDollars == b.StockoutDollars {
		t.Fatal("changing the configuration must change reported value")
	}
	rep, err := ScoreReport(Input{DatasetID: "hand", Method: "oracle", Costs: fixtureCosts(), Periods: in.Periods})
	if err != nil {
		t.Fatal(err)
	}
	csv1 := CSV([]Report{rep})
	csv2 := CSV([]Report{rep})
	if csv1 != csv2 {
		t.Fatal("csv must be deterministic")
	}
	if !strings.Contains(csv1, "stockout_dollars") {
		t.Fatal(csv1)
	}
}

func TestManifestRequiresRetailCostFiles(t *testing.T) {
	root := repoRoot(t)
	if err := ValidateManifest(root); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadAssumptions(filepath.Join(root, "benchmarks/phase13/costs/does-not-exist.json")); err == nil {
		t.Fatal("missing configuration must fail")
	}
}

func TestScorerDoesNotWriteGroundTruth(t *testing.T) {
	dir := t.TempDir()
	pred := []byte(`[{"id":"p1","forecast":3,"latent_demand":9,"detail":{"ground_truth":4}}]`)
	visible, err := AgentVisibleCopy(pred)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "predictions.json"), visible, 0o644); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "predictions.json"))
	if strings.Contains(string(raw), "latent_demand") || strings.Contains(string(raw), "ground_truth") {
		t.Fatal("scorer exposed ground truth")
	}
	if !strings.Contains(string(raw), `"forecast":3`) {
		t.Fatalf("prediction lost: %s", raw)
	}
}

// The same file drives benchmarks/phase13/tests/test_bizvalue.py, so the Go and
// Python scorers must agree on every row.
func TestAnalystSavingsMatchSharedCases(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(repoRoot(t), "benchmarks/phase13/fixtures/analyst_savings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var shared struct {
		Costs Assumptions `json:"costs"`
		Cases []struct {
			Input
			Hours float64 `json:"analyst_hours_saved"`
			USD   float64 `json:"analyst_savings_usd"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(raw, &shared); err != nil {
		t.Fatal(err)
	}
	savings := map[string]float64{}
	for _, item := range shared.Cases {
		item.Input.Costs = shared.Costs
		got, err := Score(item.Input, "default")
		if err != nil {
			t.Fatal(err)
		}
		if got.AnalystHoursSaved != item.Hours || got.AnalystSavingsUSD != item.USD {
			t.Errorf("%s: hours %v usd %v, want %v and %v", item.Method, got.AnalystHoursSaved, got.AnalystSavingsUSD, item.Hours, item.USD)
		}
		savings[item.Method] = got.AnalystSavingsUSD
	}
	for _, method := range []string{"no_action", "finds_nothing"} {
		if savings[method] != 0 || savings[method] >= savings["oracle"] {
			t.Errorf("%s saves %v, oracle saves %v", method, savings[method], savings["oracle"])
		}
	}
}

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		if _, err := os.Stat(filepath.Join(wd, "benchmarks/phase13/manifests/datasets.json")); err == nil {
			return wd
		}
		wd = filepath.Dir(wd)
	}
	t.Fatal("repo root not found")
	return ""
}
