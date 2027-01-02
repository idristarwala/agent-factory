package bizvalue

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/idristarwala/agent-factory/internal/answerkey"
	"github.com/idristarwala/agent-factory/internal/economics"
)

const DecisionPolicy = "replenish_to_forecast_investigate_confirmed"

// Assumptions is one versioned cost file.
type Assumptions struct {
	ID             string                    `json:"id"`
	Version        string                    `json:"version"`
	Currency       string                    `json:"currency"`
	DatasetKind    string                    `json:"dataset_kind"`
	DecisionPolicy string                    `json:"decision_policy"`
	Observed       map[string]any            `json:"observed"`
	Assumed        Rates                     `json:"assumed"`
	Sensitivity    map[string]map[string]any `json:"sensitivity"`
}

// Rates are the numeric unit-economics inputs.
type Rates struct {
	LostMarginPerUnit     float64 `json:"lost_margin_per_unit"`
	StockoutPenaltyEvent  float64 `json:"stockout_penalty_per_event"`
	UnitCost              float64 `json:"unit_cost"`
	AnnualCarryingRate    float64 `json:"annual_carrying_rate"`
	HoldingDays           float64 `json:"holding_days"`
	AnalystHourlyUSD      float64 `json:"analyst_hourly_usd"`
	ManualMinutesPerAlert float64 `json:"manual_minutes_per_alert"`
	ReviewMinutesPerFind  float64 `json:"review_minutes_per_finding"`
	FalseDiscoveryMinutes float64 `json:"false_discovery_minutes"`
	CensoredDemandField   string  `json:"censored_demand_field,omitempty"`
}

// Period is one scored retail interval after the shared decision policy.
type Period struct {
	ID            string  `json:"id"`
	Demand        float64 `json:"demand"`
	LatentDemand  float64 `json:"latent_demand,omitempty"`
	Available     float64 `json:"available"`
	OnHand        float64 `json:"on_hand"`
	Forecast      float64 `json:"forecast"`
	Replenishment float64 `json:"replenishment"`
	StockoutFlag  bool    `json:"stockout_flag"`
	Censored      bool    `json:"censored"`
	Alert         bool    `json:"alert"`
}

// Finding is one investigation candidate.
type Finding struct {
	ID        string `json:"id"`
	Confirmed bool   `json:"confirmed"`
	Correct   bool   `json:"correct"`
}

// Input is grader-side scoring input. Labels stay in this struct and are never
// copied into agent-visible files.
type Input struct {
	DatasetID   string      `json:"dataset_id"`
	Method      string      `json:"method"`
	Currency    string      `json:"currency,omitempty"`
	ComputeCost float64     `json:"compute_cost"`
	AlertCount  int         `json:"alert_count"`
	Periods     []Period    `json:"periods"`
	Findings    []Finding   `json:"findings"`
	Costs       Assumptions `json:"-"`
	Scenario    string      `json:"scenario,omitempty"`
}

// MeasureSet holds the four required measures plus derived totals.
type MeasureSet struct {
	StockoutDollars       float64  `json:"stockout_dollars"`
	OverstockCarryingCost float64  `json:"overstock_carrying_cost"`
	AnalystHoursSaved     float64  `json:"analyst_hours_saved"`
	AnalystSavingsUSD     float64  `json:"analyst_savings_usd"`
	CostPerCorrectFinding *float64 `json:"cost_per_correct_finding"`
	CorrectFindings       int      `json:"correct_findings"`
	FalseDiscoveries      int      `json:"false_discoveries"`
	ComputeCost           float64  `json:"compute_cost"`
	TotalCost             float64  `json:"total_cost"`
	NetValue              float64  `json:"net_value"`
}

// Report is one method under one sensitivity scenario.
type Report struct {
	DatasetID      string                `json:"dataset_id"`
	Method         string                `json:"method"`
	Currency       string                `json:"currency"`
	CostVersion    string                `json:"cost_version"`
	DecisionPolicy string                `json:"decision_policy"`
	Modeled        bool                  `json:"modeled"`
	Label          string                `json:"label"`
	Default        MeasureSet            `json:"default"`
	Sensitivity    map[string]MeasureSet `json:"sensitivity"`
	Comparisons    map[string]float64    `json:"comparisons,omitempty"`
}

// LoadAssumptions reads and validates a cost file.
func LoadAssumptions(path string) (Assumptions, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Assumptions{}, fmt.Errorf("missing cost configuration %s: %w", path, err)
	}
	var cfg Assumptions
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return Assumptions{}, fmt.Errorf("invalid cost configuration %s: %w", path, err)
	}
	if err := ValidateAssumptions(cfg); err != nil {
		return Assumptions{}, err
	}
	return cfg, nil
}

// ValidateAssumptions rejects missing or negative rates and empty currency.
func ValidateAssumptions(cfg Assumptions) error {
	if strings.TrimSpace(cfg.ID) == "" || strings.TrimSpace(cfg.Version) == "" {
		return fmt.Errorf("cost configuration needs id and version")
	}
	if strings.TrimSpace(cfg.Currency) == "" {
		return fmt.Errorf("cost configuration %s needs a currency", cfg.ID)
	}
	if cfg.DecisionPolicy != "" && cfg.DecisionPolicy != DecisionPolicy {
		return fmt.Errorf("cost configuration %s uses unknown decision policy %s", cfg.ID, cfg.DecisionPolicy)
	}
	rates := []float64{
		cfg.Assumed.LostMarginPerUnit, cfg.Assumed.StockoutPenaltyEvent, cfg.Assumed.UnitCost,
		cfg.Assumed.AnnualCarryingRate, cfg.Assumed.HoldingDays, cfg.Assumed.AnalystHourlyUSD,
		cfg.Assumed.ManualMinutesPerAlert, cfg.Assumed.ReviewMinutesPerFind, cfg.Assumed.FalseDiscoveryMinutes,
	}
	for _, v := range rates {
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return fmt.Errorf("cost configuration %s has a negative or invalid rate", cfg.ID)
		}
	}
	return nil
}

// ApplyScenario overlays low/high sensitivity rates onto the default assumptions.
func ApplyScenario(cfg Assumptions, scenario string) (Assumptions, error) {
	out := cfg
	if scenario == "" || scenario == "default" {
		return out, nil
	}
	over, ok := cfg.Sensitivity[scenario]
	if !ok {
		return Assumptions{}, fmt.Errorf("unknown sensitivity scenario %s", scenario)
	}
	apply := func(key string, dest *float64) {
		if raw, ok := over[key]; ok {
			switch n := raw.(type) {
			case float64:
				*dest = n
			case json.Number:
				f, _ := n.Float64()
				*dest = f
			}
		}
	}
	apply("lost_margin_per_unit", &out.Assumed.LostMarginPerUnit)
	apply("stockout_penalty_per_event", &out.Assumed.StockoutPenaltyEvent)
	apply("unit_cost", &out.Assumed.UnitCost)
	apply("annual_carrying_rate", &out.Assumed.AnnualCarryingRate)
	apply("holding_days", &out.Assumed.HoldingDays)
	apply("analyst_hourly_usd", &out.Assumed.AnalystHourlyUSD)
	return out, ValidateAssumptions(out)
}

// ApplyPolicy converts a forecast into a replenishment decision. The same rule
// is used for Agent Factory, every baseline, the oracle, and no-action.
func ApplyPolicy(period Period, method string) Period {
	out := period
	if method == "no_action" {
		out.Replenishment = 0
		return out
	}
	need := period.Forecast
	if period.Censored && period.LatentDemand > need {
		need = period.Forecast
	}
	gap := need - period.OnHand
	if gap < 0 {
		gap = 0
	}
	out.Replenishment = gap
	out.Available = period.OnHand + out.Replenishment
	return out
}

func demandOf(p Period) float64 {
	if p.Censored && p.LatentDemand > 0 {
		return p.LatentDemand
	}
	if p.Demand < 0 {
		return 0
	}
	return p.Demand
}

// Score computes the four measures for one method and scenario.
func Score(in Input, scenario string) (MeasureSet, error) {
	cfg, err := ApplyScenario(in.Costs, scenario)
	if err != nil {
		return MeasureSet{}, err
	}
	if in.Currency != "" && in.Currency != cfg.Currency {
		return MeasureSet{}, fmt.Errorf("mismatched currencies: input %s vs configuration %s", in.Currency, cfg.Currency)
	}
	if in.ComputeCost < 0 {
		return MeasureSet{}, fmt.Errorf("compute cost cannot be negative")
	}
	var stockout, carrying float64
	for _, raw := range in.Periods {
		p := ApplyPolicy(raw, in.Method)
		demand := demandOf(p)
		available := p.Available
		if available == 0 && p.OnHand+p.Replenishment > 0 {
			available = p.OnHand + p.Replenishment
		}
		unmet := demand - available
		if unmet < 0 {
			unmet = 0
		}
		if unmet > 0 || p.StockoutFlag && p.Censored {
			if unmet == 0 && p.Censored && p.LatentDemand > available {
				unmet = p.LatentDemand - available
			}
			events := 0.0
			if unmet > 0 {
				events = 1
			}
			stockout += economics.StockoutCost(unmet, events, cfg.Assumed.LostMarginPerUnit, cfg.Assumed.StockoutPenaltyEvent)
		}
		excess := (p.OnHand + p.Replenishment) - demand
		if excess < 0 {
			excess = 0
		}
		carrying += economics.CarryingCost(excess, cfg.Assumed.UnitCost, cfg.Assumed.AnnualCarryingRate, cfg.Assumed.HoldingDays)
	}

	alerts := in.AlertCount
	if alerts == 0 {
		alerts = len(in.Periods)
	}
	correct, falseDisc, reviewed := 0, 0, 0
	for _, f := range in.Findings {
		if !f.Confirmed && in.Method != "oracle" {
			continue
		}
		reviewed++
		if f.Correct {
			correct++
		} else {
			falseDisc++
		}
	}
	if in.Method == "no_action" {
		reviewed, correct, falseDisc = 0, 0, 0
	}
	reviewHours := float64(reviewed)*cfg.Assumed.ReviewMinutesPerFind/60.0 + float64(falseDisc)*cfg.Assumed.FalseDiscoveryMinutes/60.0
	// Only a correct finding spares an analyst the manual triage of one alert.
	resolved := min(correct, alerts)
	saved := float64(resolved)*cfg.Assumed.ManualMinutesPerAlert/60.0 - reviewHours
	savedUSD := economics.LaborCost(saved, cfg.Assumed.AnalystHourlyUSD)

	var costPer *float64
	if correct > 0 {
		v := round4(in.ComputeCost / float64(correct))
		costPer = &v
	}
	totalCost := stockout + carrying + in.ComputeCost - savedUSD
	return MeasureSet{
		StockoutDollars:       round4(stockout),
		OverstockCarryingCost: round4(carrying),
		AnalystHoursSaved:     round4(saved),
		AnalystSavingsUSD:     round4(savedUSD),
		CostPerCorrectFinding: costPer,
		CorrectFindings:       correct,
		FalseDiscoveries:      falseDisc,
		ComputeCost:           round4(in.ComputeCost),
		TotalCost:             round4(totalCost),
		NetValue:              round4(-totalCost),
	}, nil
}

// ScoreReport scores default plus low/high sensitivity.
func ScoreReport(in Input) (Report, error) {
	if err := ValidateAssumptions(in.Costs); err != nil {
		return Report{}, err
	}
	def, err := Score(in, "default")
	if err != nil {
		return Report{}, err
	}
	sens := map[string]MeasureSet{}
	for _, name := range []string{"low", "high"} {
		got, err := Score(in, name)
		if err != nil {
			return Report{}, err
		}
		sens[name] = got
	}
	return Report{
		DatasetID: in.DatasetID, Method: in.Method, Currency: in.Costs.Currency,
		CostVersion: in.Costs.Version, DecisionPolicy: DecisionPolicy,
		Modeled: true, Label: "modeled results, not measured production savings",
		Default: def, Sensitivity: sens,
	}, nil
}

// CompareAgainst fills net-value deltas versus named reference reports.
func CompareAgainst(primary Report, refs map[string]Report) Report {
	primary.Comparisons = map[string]float64{}
	for name, ref := range refs {
		primary.Comparisons[name] = round4(primary.Default.NetValue - ref.Default.NetValue)
	}
	return primary
}

// CSV renders a deterministic scorecard.
func CSV(reports []Report) string {
	sort.Slice(reports, func(i, j int) bool {
		if reports[i].DatasetID != reports[j].DatasetID {
			return reports[i].DatasetID < reports[j].DatasetID
		}
		return reports[i].Method < reports[j].Method
	})
	var b strings.Builder
	b.WriteString("dataset_id,method,currency,cost_version,scenario,stockout_dollars,overstock_carrying_cost,analyst_hours_saved,cost_per_correct_finding,net_value,modeled\n")
	for _, r := range reports {
		writeCSVRow(&b, r, "default", r.Default)
		for _, scenario := range []string{"low", "high"} {
			if m, ok := r.Sensitivity[scenario]; ok {
				writeCSVRow(&b, r, scenario, m)
			}
		}
	}
	return b.String()
}

func writeCSVRow(b *strings.Builder, r Report, scenario string, m MeasureSet) {
	cost := "undefined"
	if m.CostPerCorrectFinding != nil {
		cost = fmt.Sprintf("%.4f", *m.CostPerCorrectFinding)
	}
	fmt.Fprintf(b, "%s,%s,%s,%s,%s,%.4f,%.4f,%.4f,%s,%.4f,true\n",
		r.DatasetID, r.Method, r.Currency, r.CostVersion, scenario,
		m.StockoutDollars, m.OverstockCarryingCost, m.AnalystHoursSaved, cost, m.NetValue)
}

func round4(v float64) float64 {
	return math.Round(v*10000) / 10000
}

// RetailCostFiles lists every retail dataset that must have a cost file.
func RetailCostFiles() map[string]string {
	return map[string]string{
		"freshretailnet-50k": "benchmarks/phase13/costs/freshretailnet-50k.json",
		"sapibench":          "benchmarks/phase13/costs/sapibench.json",
		"dataco":             "benchmarks/phase13/costs/dataco.json",
		"online-retail-ii":   "benchmarks/phase13/costs/online-retail-ii.json",
		"m5":                 "benchmarks/phase13/costs/m5.json",
		"planted":            "benchmarks/phase13/costs/planted.json",
		"null":               "benchmarks/phase13/costs/null.json",
		"phase1-retail":      "benchmarks/phase13/costs/phase1-retail.json",
		"phase3-freshretail": "benchmarks/phase13/costs/phase3-freshretail.json",
		"phase6-tau-retail":  "benchmarks/phase13/costs/phase6-tau-retail.json",
		"phase10-lia":        "benchmarks/phase13/costs/phase10-lia.json",
	}
}

// ValidateManifest fails when a retail dataset lacks a readable cost file.
func ValidateManifest(repoRoot string) error {
	manifestPath := filepath.Join(repoRoot, "benchmarks/phase13/manifests/datasets.json")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return err
	}
	var manifest struct {
		Datasets []struct {
			ID              string `json:"id"`
			CostAssumptions string `json:"cost_assumptions"`
			Group           string `json:"group"`
		} `json:"datasets"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return err
	}
	required := RetailCostFiles()
	seen := map[string]bool{}
	for _, ds := range manifest.Datasets {
		want, retail := required[ds.ID]
		if !retail {
			continue
		}
		seen[ds.ID] = true
		if ds.CostAssumptions == "" {
			return fmt.Errorf("dataset %s is missing cost_assumptions", ds.ID)
		}
		if ds.CostAssumptions != want {
			return fmt.Errorf("dataset %s cost_assumptions %s, want %s", ds.ID, ds.CostAssumptions, want)
		}
		if _, err := LoadAssumptions(filepath.Join(repoRoot, ds.CostAssumptions)); err != nil {
			return err
		}
	}
	for id := range required {
		if !seen[id] {
			return fmt.Errorf("retail dataset %s is missing from the manifest", id)
		}
	}
	return nil
}

// AgentVisibleCopy returns JSON or JSON Lines predictions without labels so the
// evaluated system never receives ground truth from the scorer.
func AgentVisibleCopy(predictions []byte) ([]byte, error) {
	return answerkey.StripJSON(predictions)
}
