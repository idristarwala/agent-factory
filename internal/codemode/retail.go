package codemode

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"sort"
	"strings"

	"go.starlark.net/starlark"
)

const (
	retailMaxRows = 4096
	retailMaxDims = 64
	retailMaxK    = 64
)

type retailModuleValue struct {
	members starlark.StringDict
}

func retailModule(state *evalState) starlark.Value {
	return retailModuleValue{members: retailBuiltins(state)}
}

func (m retailModuleValue) String() string        { return "retail" }
func (m retailModuleValue) Type() string          { return "module" }
func (m retailModuleValue) Freeze()               { m.members.Freeze() }
func (m retailModuleValue) Truth() starlark.Bool  { return starlark.True }
func (m retailModuleValue) Hash() (uint32, error) { return 0, fmt.Errorf("unhashable: retail") }
func (m retailModuleValue) Attr(name string) (starlark.Value, error) {
	if v, ok := m.members[name]; ok {
		return v, nil
	}
	return nil, nil
}
func (m retailModuleValue) AttrNames() []string {
	names := make([]string, 0, len(m.members))
	for name := range m.members {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func retailBuiltins(state *evalState) starlark.StringDict {
	return starlark.StringDict{
		"phantom_inventory":    starlark.NewBuiltin("phantom_inventory", state.retailPhantomInventory),
		"safety_stock":         starlark.NewBuiltin("safety_stock", state.retailSafetyStock),
		"perishable_spoilage":  starlark.NewBuiltin("perishable_spoilage", state.retailPerishableSpoilage),
		"kaplan_meier":         starlark.NewBuiltin("kaplan_meier", state.retailKaplanMeier),
		"cohort_retention":     starlark.NewBuiltin("cohort_retention", state.retailCohortRetention),
		"rfm_clv":              starlark.NewBuiltin("rfm_clv", state.retailRFMCLV),
		"case_pack_mismatch":   starlark.NewBuiltin("case_pack_mismatch", state.retailCasePackMismatch),
		"space_elasticity":     starlark.NewBuiltin("space_elasticity", state.retailSpaceElasticity),
		"kmeans":               starlark.NewBuiltin("kmeans", state.retailKMeans),
		"knn_peer_residuals":   starlark.NewBuiltin("knn_peer_residuals", state.retailKNNPeerResiduals),
		"mahalanobis_outliers": starlark.NewBuiltin("mahalanobis_outliers", state.retailMahalanobisOutliers),
	}
}

// ---------------------------------------------------------------------------
// 1. Inventory Policy, Phantom Inventory & Perishables
// ---------------------------------------------------------------------------

// retailPhantomInventory detects zero-sales runs while recorded on_hand > 0
// using a zero-inflated Poisson baseline so normal intermittent demand is not
// falsely flagged.
func (s *evalState) retailPhantomInventory(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var salesVal, onHandVal starlark.Value
	alpha := 0.01
	minRun := 5
	if err := starlark.UnpackArgs("phantom_inventory", args, kwargs,
		"sales", &salesVal,
		"on_hand", &onHandVal,
		"alpha?", &alpha,
		"min_run?", &minRun,
	); err != nil {
		return nil, err
	}
	if math.IsNaN(alpha) || math.IsInf(alpha, 0) || alpha <= 0 || alpha >= 1 {
		return nil, fmt.Errorf("alpha must be in (0, 1)")
	}
	if minRun < 2 {
		minRun = 2
	}
	series, err := s.billedNumbers(retailMaxRows, salesVal, onHandVal)
	if err != nil {
		return nil, err
	}
	sales, onHand := series[0], series[1]
	if len(sales) != len(onHand) {
		return nil, fmt.Errorf("sales and on_hand must have the same length")
	}
	n := len(sales)
	if err := s.chargePattern(0, n*8); err != nil {
		return nil, err
	}
	if n == 0 {
		return toStarlark(map[string]any{
			"flagged": false, "runs": []any{}, "baseline_rate": 0.0, "zero_prob": 1.0, "max_run": 0,
		})
	}

	type runSpan struct {
		start      int
		end        int
		length     int
		meanOnHand float64
	}
	var candidates []runSpan
	maxRun := 0
	for i := 0; i < n; {
		if sales[i] <= 0 && onHand[i] > 0 {
			j := i
			sumOH := 0.0
			for j < n && sales[j] <= 0 && onHand[j] > 0 {
				sumOH += onHand[j]
				j++
			}
			length := j - i
			if length > maxRun {
				maxRun = length
			}
			if length >= minRun {
				candidates = append(candidates, runSpan{
					start: i, end: j - 1, length: length, meanOnHand: sumOH / float64(length),
				})
			}
			i = j
		} else {
			i++
		}
	}

	// Evaluate candidate zero-sales runs with an exact permutation gap test
	// over all active (non-stockout) days. Under stationary demand (including
	// sparse intermittent sellers), conditioning on the S selling days among M
	// active days makes their positions uniformly random, so the union-bound
	// probability of any gap >= L is bounded by:
	//   (S + 1) * prod_{t=0}^{L-1} (Z - t) / (M - t), where Z = M - S.
	// This avoids leave-longest-out bias and guarantees false-alarm rate <= alpha.
	activeDays, saleDays, zeroDays := 0, 0, 0
	sumSales := 0.0
	for i := 0; i < n; i++ {
		if onHand[i] <= 0 && sales[i] <= 0 {
			// Known zero-inventory stockout day is excluded from active days.
			continue
		}
		activeDays++
		if sales[i] <= 0 {
			zeroDays++
		} else {
			saleDays++
			sumSales += sales[i]
		}
	}
	if activeDays == 0 || saleDays == 0 {
		return toStarlark(map[string]any{
			"flagged": false, "runs": []any{}, "baseline_rate": 0.0, "zero_prob": 1.0, "max_run": maxRun,
		})
	}
	baselineRate := sumSales / float64(activeDays)
	zeroProb := float64(zeroDays) / float64(activeDays)
	if zeroProb > 1.0 {
		zeroProb = 1.0
	}

	flaggedRuns := make([]any, 0, len(candidates))
	for _, c := range candidates {
		adjP := permutationZeroRunPValue(activeDays, saleDays, c.length)
		if adjP <= alpha {
			flaggedRuns = append(flaggedRuns, map[string]any{
				"start":        c.start,
				"end":          c.end,
				"length":       c.length,
				"mean_on_hand": c.meanOnHand,
				"p_value":      adjP,
			})
		}
	}
	return toStarlark(map[string]any{
		"flagged":       len(flaggedRuns) > 0,
		"runs":          flaggedRuns,
		"baseline_rate": baselineRate,
		"zero_prob":     zeroProb,
		"max_run":       maxRun,
	})
}

// retailSafetyStock computes newsvendor critical fractile, safety stock,
// reorder point (s), and order-up-to level (S) for lead-time demand.
func (s *evalState) retailSafetyStock(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var meanDemand, stdDemand, leadTimeMean float64
	leadTimeStd := 0.0
	serviceLevel := 0.95
	underageCost := 0.0
	overageCost := 0.0
	reviewPeriod := 0.0
	if err := starlark.UnpackArgs("safety_stock", args, kwargs,
		"mean_demand", &meanDemand,
		"std_demand", &stdDemand,
		"lead_time_mean", &leadTimeMean,
		"lead_time_std?", &leadTimeStd,
		"service_level?", &serviceLevel,
		"underage_cost?", &underageCost,
		"overage_cost?", &overageCost,
		"review_period?", &reviewPeriod,
	); err != nil {
		return nil, err
	}
	if err := s.chargePattern(1, 16); err != nil {
		return nil, err
	}
	for name, v := range map[string]float64{
		"mean_demand": meanDemand, "std_demand": stdDemand,
		"lead_time_mean": leadTimeMean, "lead_time_std": leadTimeStd,
		"review_period": reviewPeriod, "underage_cost": underageCost, "overage_cost": overageCost,
	} {
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return nil, fmt.Errorf("%s must be finite and non-negative", name)
		}
	}
	cr := serviceLevel
	if underageCost > 0 || overageCost > 0 {
		if underageCost <= 0 || overageCost <= 0 {
			return nil, fmt.Errorf("underage_cost and overage_cost must both be positive when specified")
		}
		cr = underageCost / (underageCost + overageCost)
	}
	if math.IsNaN(cr) || math.IsInf(cr, 0) || cr <= 0 || cr >= 1 {
		return nil, fmt.Errorf("service_level / critical_fractile must be in (0, 1)")
	}
	z := invNormalCDF(cr)
	muLT := meanDemand * leadTimeMean
	sigmaLT := math.Sqrt(leadTimeMean*stdDemand*stdDemand + meanDemand*meanDemand*leadTimeStd*leadTimeStd)
	ss := z * sigmaLT
	rop := muLT + ss

	horizon := leadTimeMean + reviewPeriod
	muHorizon := meanDemand * horizon
	sigmaHorizon := math.Sqrt(horizon*stdDemand*stdDemand + meanDemand*meanDemand*leadTimeStd*leadTimeStd)
	orderUpTo := muHorizon + z*sigmaHorizon

	return toStarlark(map[string]any{
		"critical_fractile": cr,
		"z_score":           z,
		"lead_time_mean":    muLT,
		"lead_time_std":     sigmaLT,
		"safety_stock":      ss,
		"reorder_point":     rop,
		"order_up_to":       orderUpTo,
	})
}

// retailPerishableSpoilage models expected sales, spoilage, stockouts, and net
// profit for a single perishable batch with fixed shelf life.
func (s *evalState) retailPerishableSpoilage(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var dailyMean, dailyStd, shelfLifeDays, orderQty float64
	unitCost := 1.0
	unitMargin := 1.0
	if err := starlark.UnpackArgs("perishable_spoilage", args, kwargs,
		"daily_demand_mean", &dailyMean,
		"daily_demand_std", &dailyStd,
		"shelf_life_days", &shelfLifeDays,
		"order_qty", &orderQty,
		"unit_cost?", &unitCost,
		"unit_margin?", &unitMargin,
	); err != nil {
		return nil, err
	}
	if err := s.chargePattern(1, 16); err != nil {
		return nil, err
	}
	if dailyMean < 0 || dailyStd < 0 || shelfLifeDays <= 0 || orderQty < 0 || unitCost < 0 || unitMargin < 0 {
		return nil, fmt.Errorf("perishable_spoilage inputs must be non-negative and shelf_life_days > 0")
	}
	mu := dailyMean * shelfLifeDays
	sigma := dailyStd * math.Sqrt(shelfLifeDays)
	var expSpoiled, expStockout float64
	if sigma <= 1e-12 {
		if orderQty > mu {
			expSpoiled = orderQty - mu
		} else {
			expStockout = mu - orderQty
		}
	} else {
		z := (orderQty - mu) / sigma
		phi := normalPDF(z)
		cdf := normalCDF(z)
		// E[max(0, Q - D)] = (Q - mu)*Phi(z) + sigma*phi(z)
		expSpoiled = (orderQty-mu)*cdf + sigma*phi
		// E[max(0, D - Q)] = (mu - Q)*(1 - Phi(z)) + sigma*phi(z)
		expStockout = (mu-orderQty)*(1-cdf) + sigma*phi
	}
	if expSpoiled < 0 {
		expSpoiled = 0
	}
	if expSpoiled > orderQty {
		expSpoiled = orderQty
	}
	expSold := orderQty - expSpoiled
	spoilageRate := 0.0
	if orderQty > 0 {
		spoilageRate = expSpoiled / orderQty
	}
	expectedProfit := expSold*unitMargin - expSpoiled*unitCost
	return toStarlark(map[string]any{
		"shelf_demand_mean": mu,
		"shelf_demand_std":  sigma,
		"expected_sold":     expSold,
		"expected_spoiled":  expSpoiled,
		"spoilage_rate":     spoilageRate,
		"expected_stockout": expStockout,
		"expected_profit":   expectedProfit,
	})
}

// ---------------------------------------------------------------------------
// 2. Customer & Loyalty Dynamics (Kaplan-Meier, Cohort Retention, RFM/CLV)
// ---------------------------------------------------------------------------

// retailKaplanMeier computes the exact Kaplan-Meier survival curve, hazard,
// Greenwood standard error, and median survival time from durations and events.
func (s *evalState) retailKaplanMeier(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var durVal, evVal starlark.Value
	if err := starlark.UnpackArgs("kaplan_meier", args, kwargs, "durations", &durVal, "events", &evVal); err != nil {
		return nil, err
	}
	series, err := s.billedNumbers(retailMaxRows, durVal, evVal)
	if err != nil {
		return nil, err
	}
	durations, events := series[0], series[1]
	if len(durations) != len(events) {
		return nil, fmt.Errorf("durations and events must have the same length")
	}
	n := len(durations)
	if err := s.chargePattern(0, n*16); err != nil {
		return nil, err
	}
	if n == 0 {
		return toStarlark(map[string]any{"curve": []any{}, "median_survival": nil, "n": 0})
	}
	type obs struct {
		t     float64
		event bool
	}
	items := make([]obs, n)
	for i := range durations {
		if durations[i] < 0 {
			return nil, fmt.Errorf("durations must be non-negative")
		}
		items[i] = obs{t: durations[i], event: events[i] > 0}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].t < items[j].t })

	atRisk := n
	surv := 1.0
	greenwoodSum := 0.0
	var median any
	curve := make([]any, 0)
	for i := 0; i < n; {
		t := items[i].t
		d, c := 0, 0
		for i < n && items[i].t == t {
			if items[i].event {
				d++
			} else {
				c++
			}
			i++
		}
		if d > 0 {
			hazard := float64(d) / float64(atRisk)
			surv *= (1.0 - hazard)
			if atRisk > d {
				greenwoodSum += float64(d) / float64(atRisk*(atRisk-d))
			}
			se := surv * math.Sqrt(greenwoodSum)
			if median == nil && surv <= 0.5 {
				median = t
			}
			curve = append(curve, map[string]any{
				"time":     t,
				"at_risk":  atRisk,
				"events":   d,
				"censored": c,
				"hazard":   hazard,
				"survival": surv,
				"se":       se,
			})
		}
		atRisk -= d + c
	}
	return toStarlark(map[string]any{
		"curve":           curve,
		"median_survival": median,
		"n":               n,
	})
}

// retailCohortRetention computes retention rates per cohort and period from
// aggregated cohort rows: [{"cohort": "2026-01", "period": 0, "active": 100}, ...].
func (s *evalState) retailCohortRetention(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var rowsVal starlark.Value
	if err := starlark.UnpackArgs("cohort_retention", args, kwargs, "rows", &rowsVal); err != nil {
		return nil, err
	}
	raw, err := s.billedRowMaps(rowsVal, retailMaxRows)
	if err != nil {
		return nil, err
	}
	if err := s.chargePattern(0, len(raw)*8); err != nil {
		return nil, err
	}
	counts := map[string]map[int]float64{}
	for _, row := range raw {
		cohort := strings.TrimSpace(fmt.Sprint(row["cohort"]))
		if cohort == "" || cohort == "<nil>" {
			continue
		}
		periodF, okP := toFloatAny(row["period"])
		activeF, okA := toFloatAny(row["active"])
		if !okP || !okA || periodF < 0 || activeF < 0 {
			return nil, fmt.Errorf("cohort_retention rows need non-negative numeric period and active")
		}
		p := int(math.Round(periodF))
		if counts[cohort] == nil {
			counts[cohort] = map[int]float64{}
		}
		counts[cohort][p] += activeF
	}
	out := map[string]any{}
	cohorts := make([]string, 0, len(counts))
	for c := range counts {
		cohorts = append(cohorts, c)
	}
	sort.Strings(cohorts)
	for _, c := range cohorts {
		base, hasBase := counts[c][0]
		rates := map[string]any{}
		for p, v := range counts[c] {
			if !hasBase || base <= 0 {
				rates[fmt.Sprintf("%d", p)] = nil
			} else {
				rates[fmt.Sprintf("%d", p)] = v / base
			}
		}
		out[c] = rates
	}
	return toStarlark(out)
}

// retailRFMCLV estimates discounted customer lifetime value and churn risk from
// anonymized numeric recency, frequency, and monetary series (no customer PII).
func (s *evalState) retailRFMCLV(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var recVal, freqVal, monVal starlark.Value
	horizon := 12
	discountRate := 0.01
	churnRate := 0.0
	if err := starlark.UnpackArgs("rfm_clv", args, kwargs,
		"recency", &recVal,
		"frequency", &freqVal,
		"monetary", &monVal,
		"horizon?", &horizon,
		"discount_rate?", &discountRate,
		"churn_rate?", &churnRate,
	); err != nil {
		return nil, err
	}
	if horizon < 1 || horizon > 240 {
		return nil, fmt.Errorf("horizon must be between 1 and 240")
	}
	if discountRate < 0 || discountRate >= 1 {
		return nil, fmt.Errorf("discount_rate must be in [0, 1)")
	}
	if churnRate < 0 || churnRate >= 1 {
		return nil, fmt.Errorf("churn_rate must be in [0, 1)")
	}
	series, err := s.billedNumbers(retailMaxRows, recVal, freqVal, monVal)
	if err != nil {
		return nil, err
	}
	rec, freq, mon := series[0], series[1], series[2]
	if len(rec) != len(freq) || len(rec) != len(mon) {
		return nil, fmt.Errorf("recency, frequency, and monetary must have the same length")
	}
	n := len(rec)
	if err := s.chargePattern(0, n*horizon*4); err != nil {
		return nil, err
	}
	clvs := make([]any, n)
	pAlive := make([]any, n)
	totalCLV := 0.0
	for i := 0; i < n; i++ {
		if rec[i] < 0 || freq[i] < 0 || mon[i] < 0 {
			return nil, fmt.Errorf("recency, frequency, and monetary must be non-negative")
		}
		var retention float64
		var alive float64
		if churnRate > 0 {
			retention = 1.0 - churnRate
			alive = math.Pow(retention, rec[i])
		} else {
			// Empirical BG-NBD-style survival proxy: hazard rises with recency
			// relative to expected inter-purchase time 1/(freq+0.5).
			rate := freq[i] + 0.5
			alive = math.Exp(-rec[i] / (1.0/rate + 1.0))
			retention = math.Exp(-1.0 / (rate + 1.0))
		}
		clv := 0.0
		for t := 1; t <= horizon; t++ {
			clv += alive * freq[i] * mon[i] * math.Pow(retention, float64(t)) / math.Pow(1.0+discountRate, float64(t))
		}
		clvs[i] = clv
		pAlive[i] = alive
		totalCLV += clv
	}
	meanCLV := 0.0
	if n > 0 {
		meanCLV = totalCLV / float64(n)
	}
	return toStarlark(map[string]any{
		"clv":       clvs,
		"p_alive":   pAlive,
		"total_clv": totalCLV,
		"mean_clv":  meanCLV,
		"n":         n,
	})
}

// ---------------------------------------------------------------------------
// 3. Space, Planogram & Case-Pack Friction
// ---------------------------------------------------------------------------

// retailCasePackMismatch flags SKUs where case_pack exceeds shelf_capacity
// (creating backroom overflow / replenishment friction).
func (s *evalState) retailCasePackMismatch(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var itemsVal starlark.Value
	if err := starlark.UnpackArgs("case_pack_mismatch", args, kwargs, "items", &itemsVal); err != nil {
		return nil, err
	}
	rows, err := s.billedRowMaps(itemsVal, retailMaxRows)
	if err != nil {
		return nil, err
	}
	if err := s.chargePattern(0, len(rows)*8); err != nil {
		return nil, err
	}
	var flagged []any
	for idx, row := range rows {
		sku := strings.TrimSpace(fmt.Sprint(row["sku"]))
		if sku == "" || sku == "<nil>" {
			sku = fmt.Sprintf("item_%d", idx)
		}
		shelfCap, okS := toFloatAny(row["shelf_capacity"])
		casePack, okC := toFloatAny(row["case_pack"])
		if !okS || !okC || shelfCap <= 0 || casePack <= 0 {
			return nil, fmt.Errorf("case_pack_mismatch item %q needs positive shelf_capacity and case_pack", sku)
		}
		if casePack <= shelfCap {
			continue
		}
		facings, _ := toFloatAny(row["facings"])
		if facings <= 0 {
			facings = 1
		}
		perFacing := shelfCap / facings
		recFacings := int(math.Ceil(casePack / perFacing))
		dailyDemand, _ := toFloatAny(row["daily_demand"])
		dos := 0.0
		if dailyDemand > 0 {
			dos = casePack / dailyDemand
		}
		flagged = append(flagged, map[string]any{
			"sku":                 sku,
			"shelf_capacity":      shelfCap,
			"case_pack":           casePack,
			"overflow_units":      casePack - shelfCap,
			"overflow_ratio":      casePack / shelfCap,
			"recommended_facings": recFacings,
			"days_per_case":       dos,
		})
	}
	return toStarlark(map[string]any{
		"flagged": flagged,
		"count":   len(flagged),
		"total":   len(rows),
	})
}

// retailSpaceElasticity estimates log-log space elasticity ln(sales) = a + b*ln(facings).
func (s *evalState) retailSpaceElasticity(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var facVal, salesVal starlark.Value
	if err := starlark.UnpackArgs("space_elasticity", args, kwargs, "facings", &facVal, "sales", &salesVal); err != nil {
		return nil, err
	}
	series, err := s.billedNumbers(retailMaxRows, facVal, salesVal)
	if err != nil {
		return nil, err
	}
	facings, sales := series[0], series[1]
	if len(facings) != len(sales) {
		return nil, fmt.Errorf("facings and sales must have the same length")
	}
	n := len(facings)
	if err := s.chargePattern(0, n*8); err != nil {
		return nil, err
	}
	xs := make([]float64, 0, n)
	ys := make([]float64, 0, n)
	for i := 0; i < n; i++ {
		if facings[i] <= 0 || sales[i] <= 0 {
			continue
		}
		xs = append(xs, math.Log(facings[i]))
		ys = append(ys, math.Log(sales[i]))
	}
	if len(xs) < 2 {
		return nil, fmt.Errorf("space_elasticity requires at least 2 positive (facings, sales) observations")
	}
	var mx, my float64
	for i := range xs {
		mx += xs[i]
		my += ys[i]
	}
	mx /= float64(len(xs))
	my /= float64(len(ys))
	var sxx, sxy, syy float64
	for i := range xs {
		dx := xs[i] - mx
		dy := ys[i] - my
		sxx += dx * dx
		sxy += dx * dy
		syy += dy * dy
	}
	if sxx <= 1e-12 {
		return nil, fmt.Errorf("facings have zero variance")
	}
	slope := sxy / sxx
	intercept := my - slope*mx
	r2 := 0.0
	if syy > 1e-12 {
		r2 = (sxy * sxy) / (sxx * syy)
	}
	return toStarlark(map[string]any{
		"elasticity": slope,
		"intercept":  intercept,
		"r_squared":  r2,
		"n":          len(xs),
	})
}

// ---------------------------------------------------------------------------
// 4. Multivariate Peer Benchmarking & Outlier Detection
// ---------------------------------------------------------------------------

// retailKMeans runs deterministic seeded k-means++ clustering.
func (s *evalState) retailKMeans(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var vecVal starlark.Value
	var k int
	seed := int64(42)
	maxIter := 50
	if err := starlark.UnpackArgs("kmeans", args, kwargs,
		"vectors", &vecVal,
		"k", &k,
		"seed?", &seed,
		"max_iter?", &maxIter,
	); err != nil {
		return nil, err
	}
	vecs, dims, err := s.billedMatrix(vecVal, retailMaxRows, retailMaxDims)
	if err != nil {
		return nil, err
	}
	n := len(vecs)
	if k < 1 || k > n || k > retailMaxK {
		return nil, fmt.Errorf("k must be between 1 and min(len(vectors), %d)", retailMaxK)
	}
	if maxIter < 1 {
		maxIter = 1
	}
	if maxIter > 200 {
		maxIter = 200
	}
	if err := s.chargePattern(0, n*k*dims*maxIter); err != nil {
		return nil, err
	}
	stdVecs, colMeans, colStds := standardizeMatrixWithStats(vecs, dims)
	assignments, stdCentroids, inertia, err := runKMeans(s.ctx, stdVecs, dims, k, seed, maxIter)
	if err != nil {
		return nil, err
	}
	centroids := make([][]float64, k)
	for i, c := range stdCentroids {
		orig := make([]float64, dims)
		for d := range c {
			orig[d] = c[d]*colStds[d] + colMeans[d]
		}
		centroids[i] = orig
	}
	sizes := make([]any, k)
	counts := make([]int, k)
	for _, a := range assignments {
		counts[a]++
	}
	for i := range counts {
		sizes[i] = counts[i]
	}
	assignOut := make([]any, n)
	for i, a := range assignments {
		assignOut[i] = a
	}
	centOut := make([]any, k)
	for i, c := range centroids {
		row := make([]any, dims)
		for d := range c {
			row[d] = c[d]
		}
		centOut[i] = row
	}
	return toStarlark(map[string]any{
		"assignments": assignOut,
		"centroids":   centOut,
		"inertia":     inertia,
		"sizes":       sizes,
	})
}

// retailKNNPeerResiduals computes k-nearest standardized peer residuals for
// each store/SKU to identify under- or over-performing outliers.
func (s *evalState) retailKNNPeerResiduals(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var vecVal, targetVal starlark.Value
	k := 3
	if err := starlark.UnpackArgs("knn_peer_residuals", args, kwargs,
		"vectors", &vecVal,
		"targets", &targetVal,
		"k?", &k,
	); err != nil {
		return nil, err
	}
	vecs, dims, err := s.billedMatrix(vecVal, retailMaxRows, retailMaxDims)
	if err != nil {
		return nil, err
	}
	tgtSeries, err := s.billedNumbers(retailMaxRows, targetVal)
	if err != nil {
		return nil, err
	}
	targets := tgtSeries[0]
	n := len(vecs)
	if n != len(targets) {
		return nil, fmt.Errorf("vectors and targets must have the same length")
	}
	if n < 2 {
		return nil, fmt.Errorf("knn_peer_residuals requires at least 2 rows")
	}
	if k < 1 {
		k = 1
	}
	if k >= n {
		k = n - 1
	}
	if err := s.chargePattern(0, n*n*dims); err != nil {
		return nil, err
	}
	stdVecs := standardizeMatrix(vecs, dims)
	residuals := make([]float64, n)
	expected := make([]float64, n)
	peersOut := make([]any, n)
	type neighbor struct {
		idx  int
		dist float64
	}
	buf := make([]neighbor, 0, n-1)
	for i := 0; i < n; i++ {
		buf = buf[:0]
		for j := 0; j < n; j++ {
			if i == j {
				continue
			}
			buf = append(buf, neighbor{idx: j, dist: sqDist(stdVecs[i], stdVecs[j])})
		}
		sort.Slice(buf, func(a, b int) bool {
			if buf[a].dist != buf[b].dist {
				return buf[a].dist < buf[b].dist
			}
			return buf[a].idx < buf[b].idx
		})
		sum := 0.0
		peerIdx := make([]any, k)
		for p := 0; p < k; p++ {
			sum += targets[buf[p].idx]
			peerIdx[p] = buf[p].idx
		}
		expected[i] = sum / float64(k)
		residuals[i] = targets[i] - expected[i]
		peersOut[i] = peerIdx
	}
	meanR, stdR := meanStd(residuals)
	rowsOut := make([]any, n)
	for i := 0; i < n; i++ {
		z := 0.0
		if stdR > 1e-12 {
			z = (residuals[i] - meanR) / stdR
		}
		rowsOut[i] = map[string]any{
			"index":    i,
			"target":   targets[i],
			"expected": expected[i],
			"residual": residuals[i],
			"z_score":  z,
			"peers":    peersOut[i],
		}
	}
	return toStarlark(map[string]any{
		"rows": rowsOut,
		"n":    n,
		"k":    k,
	})
}

// retailMahalanobisOutliers flags multivariate outliers using the exact Beta
// distribution for sample Mahalanobis distances on standardized columns.
func (s *evalState) retailMahalanobisOutliers(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var vecVal starlark.Value
	alpha := 0.01
	if err := starlark.UnpackArgs("mahalanobis_outliers", args, kwargs,
		"vectors", &vecVal,
		"alpha?", &alpha,
	); err != nil {
		return nil, err
	}
	if math.IsNaN(alpha) || math.IsInf(alpha, 0) || alpha <= 0 || alpha >= 1 {
		return nil, fmt.Errorf("alpha must be between 0 and 1")
	}
	vecs, dims, err := s.billedMatrix(vecVal, retailMaxRows, retailMaxDims)
	if err != nil {
		return nil, err
	}
	n := len(vecs)
	if n <= dims+1 {
		return nil, fmt.Errorf("mahalanobis_outliers requires more rows (%d) than dimensions + 1 (%d)", n, dims+1)
	}
	if err := s.chargePattern(0, n*dims*dims+dims*dims*dims); err != nil {
		return nil, err
	}
	// Standardize columns before computing covariance so the 1e-6 ridge is
	// unit-independent.
	stdVecs := standardizeMatrix(vecs, dims)
	cov := make([][]float64, dims)
	for i := 0; i < dims; i++ {
		cov[i] = make([]float64, dims)
	}
	for _, row := range stdVecs {
		for i := 0; i < dims; i++ {
			di := row[i]
			for j := i; j < dims; j++ {
				cov[i][j] += di * row[j]
			}
		}
	}
	denom := float64(n - 1)
	for i := 0; i < dims; i++ {
		for j := i; j < dims; j++ {
			v := cov[i][j] / denom
			cov[i][j] = v
			cov[j][i] = v
		}
		// Small ridge regularization on standardized columns guarantees
		// invertibility on collinear features without unit dependence.
		cov[i][i] += 1e-6
	}
	inv, err := invertMatrix(cov)
	if err != nil {
		return nil, err
	}
	// For a row included in the sample mean and covariance (n > dims+1):
	//   U = (n / (n - 1)^2) * D^2 ~ Beta(dims/2, (n - dims - 1)/2).
	a := float64(dims) / 2.0
	b := float64(n-dims-1) / 2.0
	scale := float64(n) / (denom * denom)
	uCrit := invRegIncBeta(a, b, 1.0-alpha)
	threshold := math.Sqrt(uCrit / scale)

	distances := make([]any, n)
	pValues := make([]any, n)
	outliers := make([]any, 0)
	for r, row := range stdVecs {
		quad := 0.0
		for i := 0; i < dims; i++ {
			sum := 0.0
			for j := 0; j < dims; j++ {
				sum += inv[i][j] * row[j]
			}
			quad += row[i] * sum
		}
		if quad < 0 {
			quad = 0
		}
		dist := math.Sqrt(quad)
		u := scale * quad
		if u < 0 {
			u = 0
		}
		if u > 1 {
			u = 1
		}
		pval := 1.0 - regIncBeta(a, b, u)
		if pval < 0 {
			pval = 0
		}
		distances[r] = dist
		pValues[r] = pval
		if pval < alpha {
			outliers = append(outliers, map[string]any{
				"index":    r,
				"distance": dist,
				"p_value":  pval,
			})
		}
	}
	return toStarlark(map[string]any{
		"distances": distances,
		"p_values":  pValues,
		"outliers":  outliers,
		"threshold": threshold,
		"alpha":     alpha,
		"n":         n,
	})
}

// ---------------------------------------------------------------------------
// Shared numeric and matrix helpers
// ---------------------------------------------------------------------------

func (s *evalState) billedRowMaps(v starlark.Value, limit int) ([]map[string]any, error) {
	n, err := patternPoints(v)
	if err != nil {
		return nil, fmt.Errorf("expected a list of dicts")
	}
	if err := s.chargePattern(n, 0); err != nil {
		return nil, err
	}
	if limit > 0 && n > limit {
		return nil, fmt.Errorf("list longer than %d", limit)
	}
	converted, err := newConverter(s.maxAlloc).convert(v, 0)
	if err != nil {
		return nil, err
	}
	raw, ok := converted.([]any)
	if !ok {
		return nil, fmt.Errorf("expected a list of dicts")
	}
	out := make([]map[string]any, len(raw))
	for i, item := range raw {
		m, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("row %d must be a dict", i)
		}
		out[i] = m
	}
	return out, nil
}

func (s *evalState) billedMatrix(v starlark.Value, maxRows, maxDims int) ([][]float64, int, error) {
	n, err := patternPoints(v)
	if err != nil {
		return nil, 0, fmt.Errorf("expected a list of numeric vectors")
	}
	if n == 0 {
		return nil, 0, fmt.Errorf("vectors must not be empty")
	}
	if err := s.chargePattern(n, 0); err != nil {
		return nil, 0, err
	}
	if maxRows > 0 && n > maxRows {
		return nil, 0, fmt.Errorf("vectors longer than %d", maxRows)
	}
	iter := v.(starlark.Iterable).Iterate()
	defer iter.Done()
	var item starlark.Value
	out := make([][]float64, 0, n)
	dims := 0
	for iter.Next(&item) {
		row, err := numericList(item)
		if err != nil {
			return nil, 0, err
		}
		if len(row) == 0 {
			return nil, 0, fmt.Errorf("vector must not be empty")
		}
		if dims == 0 {
			dims = len(row)
			if maxDims > 0 && dims > maxDims {
				return nil, 0, fmt.Errorf("vector dimension %d exceeds %d", dims, maxDims)
			}
		} else if len(row) != dims {
			return nil, 0, fmt.Errorf("all vectors must have the same dimension (%d vs %d)", dims, len(row))
		}
		out = append(out, row)
	}
	return out, dims, nil
}

func toFloatAny(v any) (float64, bool) {
	switch t := v.(type) {
	case float64:
		return t, !math.IsNaN(t) && !math.IsInf(t, 0)
	case int:
		return float64(t), true
	case int64:
		return float64(t), true
	default:
		return 0, false
	}
}

func runKMeans(ctx context.Context, vecs [][]float64, dims, k int, seed int64, maxIter int) ([]int, [][]float64, float64, error) {
	n := len(vecs)
	rng := rand.New(rand.NewSource(seed))
	centroids := make([][]float64, k)
	first := rng.Intn(n)
	centroids[0] = append([]float64(nil), vecs[first]...)

	// k-means++ deterministic seeded initialization, O(n*k*dims) by tracking
	// each point's smallest squared distance to any chosen centroid so far.
	minDists := make([]float64, n)
	for i := 0; i < n; i++ {
		minDists[i] = sqDist(vecs[i], centroids[0])
	}
	for c := 1; c < k; c++ {
		if ctx != nil && ctx.Err() != nil {
			return nil, nil, 0, fmt.Errorf("code_mode timeout: %w", ctx.Err())
		}
		total := 0.0
		for i := 0; i < n; i++ {
			total += minDists[i]
		}
		chosen := 0
		if total <= 1e-18 {
			chosen = c % n
		} else {
			r := rng.Float64() * total
			acc := 0.0
			for i, d := range minDists {
				acc += d
				if acc >= r {
					chosen = i
					break
				}
			}
		}
		centroids[c] = append([]float64(nil), vecs[chosen]...)
		for i := 0; i < n; i++ {
			if d := sqDist(vecs[i], centroids[c]); d < minDists[i] {
				minDists[i] = d
			}
		}
	}

	assignments := make([]int, n)
	for i := range assignments {
		assignments[i] = -1
	}
	for iter := 0; iter < maxIter; iter++ {
		if ctx != nil && ctx.Err() != nil {
			return nil, nil, 0, fmt.Errorf("code_mode timeout: %w", ctx.Err())
		}
		changed := false
		for i := 0; i < n; i++ {
			bestC := 0
			bestD := sqDist(vecs[i], centroids[0])
			for c := 1; c < k; c++ {
				if d := sqDist(vecs[i], centroids[c]); d < bestD {
					bestD = d
					bestC = c
				}
			}
			if assignments[i] != bestC {
				assignments[i] = bestC
				changed = true
			}
		}
		if !changed {
			break
		}
		sums := make([][]float64, k)
		counts := make([]int, k)
		for c := 0; c < k; c++ {
			sums[c] = make([]float64, dims)
		}
		for i, c := range assignments {
			counts[c]++
			for d := 0; d < dims; d++ {
				sums[c][d] += vecs[i][d]
			}
		}
		for c := 0; c < k; c++ {
			if counts[c] == 0 {
				continue
			}
			inv := 1.0 / float64(counts[c])
			for d := 0; d < dims; d++ {
				centroids[c][d] = sums[c][d] * inv
			}
		}
	}
	inertia := 0.0
	for i, c := range assignments {
		inertia += sqDist(vecs[i], centroids[c])
	}
	return assignments, centroids, inertia, nil
}

func standardizeMatrix(vecs [][]float64, dims int) [][]float64 {
	out, _, _ := standardizeMatrixWithStats(vecs, dims)
	return out
}

func standardizeMatrixWithStats(vecs [][]float64, dims int) ([][]float64, []float64, []float64) {
	n := len(vecs)
	means := make([]float64, dims)
	stds := make([]float64, dims)
	for _, row := range vecs {
		for d := 0; d < dims; d++ {
			means[d] += row[d]
		}
	}
	for d := 0; d < dims; d++ {
		means[d] /= float64(n)
	}
	for _, row := range vecs {
		for d := 0; d < dims; d++ {
			diff := row[d] - means[d]
			stds[d] += diff * diff
		}
	}
	for d := 0; d < dims; d++ {
		stds[d] = math.Sqrt(stds[d] / float64(n))
	}
	out := make([][]float64, n)
	for i, row := range vecs {
		scaled := make([]float64, dims)
		for d := 0; d < dims; d++ {
			if stds[d] > 1e-12 {
				scaled[d] = (row[d] - means[d]) / stds[d]
			}
		}
		out[i] = scaled
	}
	return out, means, stds
}

func sqDist(a, b []float64) float64 {
	sum := 0.0
	for i := range a {
		d := a[i] - b[i]
		sum += d * d
	}
	return sum
}

func meanStd(xs []float64) (float64, float64) {
	if len(xs) == 0 {
		return 0, 0
	}
	m := 0.0
	for _, x := range xs {
		m += x
	}
	m /= float64(len(xs))
	v := 0.0
	for _, x := range xs {
		d := x - m
		v += d * d
	}
	return m, math.Sqrt(v / float64(len(xs)))
}

func invertMatrix(a [][]float64) ([][]float64, error) {
	n := len(a)
	aug := make([][]float64, n)
	for i := 0; i < n; i++ {
		aug[i] = make([]float64, 2*n)
		copy(aug[i][:n], a[i])
		aug[i][n+i] = 1
	}
	for col := 0; col < n; col++ {
		pivot := col
		best := math.Abs(aug[col][col])
		for row := col + 1; row < n; row++ {
			if v := math.Abs(aug[row][col]); v > best {
				best = v
				pivot = row
			}
		}
		if best < 1e-12 {
			return nil, fmt.Errorf("covariance matrix is singular")
		}
		aug[col], aug[pivot] = aug[pivot], aug[col]
		div := aug[col][col]
		for j := 0; j < 2*n; j++ {
			aug[col][j] /= div
		}
		for row := 0; row < n; row++ {
			if row == col {
				continue
			}
			factor := aug[row][col]
			if factor == 0 {
				continue
			}
			for j := 0; j < 2*n; j++ {
				aug[row][j] -= factor * aug[col][j]
			}
		}
	}
	inv := make([][]float64, n)
	for i := 0; i < n; i++ {
		inv[i] = append([]float64(nil), aug[i][n:]...)
	}
	return inv, nil
}

func normalPDF(x float64) float64 {
	return math.Exp(-0.5*x*x) / math.Sqrt(2*math.Pi)
}

func normalCDF(x float64) float64 {
	return 0.5 * (1.0 + math.Erf(x/math.Sqrt2))
}

// invNormalCDF uses Peter John Acklam's rational approximation (relative error < 1.15e-9).
func invNormalCDF(p float64) float64 {
	const (
		a1 = -3.969683028665376e+01
		a2 = 2.209460984245205e+02
		a3 = -2.759285104469687e+02
		a4 = 1.383577518672690e+02
		a5 = -3.066479806614716e+01
		a6 = 2.506628277459239e+00

		b1 = -5.447609879822406e+01
		b2 = 1.615858368580409e+02
		b3 = -1.556989798598866e+02
		b4 = 6.680131188771972e+01
		b5 = -1.328068155288572e+01

		c1 = -7.784894002430293e-03
		c2 = -3.223964580411365e-01
		c3 = -2.400758277161838e+00
		c4 = -2.549732539343734e+00
		c5 = 4.374664141464968e+00
		c6 = 2.938163982698783e+00

		d1 = 7.784695709041462e-03
		d2 = 3.224671290700398e-01
		d3 = 2.445134137142996e+00
		d4 = 3.754408661907416e+00

		pLow  = 0.02425
		pHigh = 1 - pLow
	)
	if p < pLow {
		q := math.Sqrt(-2 * math.Log(p))
		return (((((c1*q+c2)*q+c3)*q+c4)*q+c5)*q + c6) / ((((d1*q+d2)*q+d3)*q+d4)*q + 1)
	}
	if p <= pHigh {
		q := p - 0.5
		r := q * q
		return (((((a1*r+a2)*r+a3)*r+a4)*r+a5)*r + a6) * q / (((((b1*r+b2)*r+b3)*r+b4)*r+b5)*r + 1)
	}
	q := math.Sqrt(-2 * math.Log(1-p))
	return -(((((c1*q+c2)*q+c3)*q+c4)*q+c5)*q + c6) / ((((d1*q+d2)*q+d3)*q+d4)*q + 1)
}

// permutationZeroRunPValue returns a conservative upper bound on the exact
// permutation probability that randomly placing saleDays sales among activeDays
// produces a contiguous zero-sales run of length >= runLen.
func permutationZeroRunPValue(activeDays, saleDays, runLen int) float64 {
	zeroDays := activeDays - saleDays
	if activeDays <= 0 || saleDays <= 0 || runLen <= 0 || runLen > zeroDays {
		return 1.0
	}
	logP := math.Log(float64(saleDays + 1))
	for t := 0; t < runLen; t++ {
		logP += math.Log(float64(zeroDays-t)) - math.Log(float64(activeDays-t))
	}
	if logP >= 0 {
		return 1.0
	}
	return math.Min(1.0, math.Exp(logP))
}

// regIncBeta computes the regularized incomplete beta function I_x(a, b).
func regIncBeta(a, b, x float64) float64 {
	if x <= 0 {
		return 0
	}
	if x >= 1 {
		return 1
	}
	la, _ := math.Lgamma(a)
	lb, _ := math.Lgamma(b)
	lab, _ := math.Lgamma(a + b)
	bt := math.Exp(lab - la - lb + a*math.Log(x) + b*math.Log(1-x))
	if x < (a+1.0)/(a+b+2.0) {
		return bt * betacf(a, b, x) / a
	}
	return 1.0 - bt*betacf(b, a, 1.0-x)/b
}

func betacf(a, b, x float64) float64 {
	const (
		maxIter = 200
		eps     = 3e-12
		fpMin   = 1e-30
	)
	qab := a + b
	qap := a + 1.0
	qam := a - 1.0
	c := 1.0
	d := 1.0 - qab*x/qap
	if math.Abs(d) < fpMin {
		d = fpMin
	}
	d = 1.0 / d
	h := d
	for m := 1; m <= maxIter; m++ {
		mf := float64(m)
		m2 := 2.0 * mf
		aa := mf * (b - mf) * x / ((qam + m2) * (a + m2))
		d = 1.0 + aa*d
		if math.Abs(d) < fpMin {
			d = fpMin
		}
		c = 1.0 + aa/c
		if math.Abs(c) < fpMin {
			c = fpMin
		}
		d = 1.0 / d
		h *= d * c

		aa = -(a + mf) * (qab + mf) * x / ((a + m2) * (qap + m2))
		d = 1.0 + aa*d
		if math.Abs(d) < fpMin {
			d = fpMin
		}
		c = 1.0 + aa/c
		if math.Abs(c) < fpMin {
			c = fpMin
		}
		d = 1.0 / d
		del := d * c
		h *= del
		if math.Abs(del-1.0) < eps {
			break
		}
	}
	return h
}

// invRegIncBeta inverts I_x(a, b) = p for x in [0, 1] by bisection.
func invRegIncBeta(a, b, p float64) float64 {
	if p <= 0 {
		return 0
	}
	if p >= 1 {
		return 1
	}
	lo, hi := 0.0, 1.0
	for i := 0; i < 64; i++ {
		mid := 0.5 * (lo + hi)
		if regIncBeta(a, b, mid) < p {
			lo = mid
		} else {
			hi = mid
		}
	}
	return 0.5 * (lo + hi)
}
