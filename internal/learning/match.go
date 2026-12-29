package learning

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

// MatchRecord is one scored case used for matched-cohort comparison.
type MatchRecord struct {
	ID         string            `json:"id"`
	TenantID   string            `json:"tenant_id,omitempty"`
	Slice      string            `json:"slice"`
	Dimensions map[string]string `json:"dimensions"`
	Before     float64           `json:"before"`
	After      float64           `json:"after"`
	Outcome    float64           `json:"outcome"`
}

// MatchResult is the matched-control report for one candidate slice.
type MatchResult struct {
	Slice            string             `json:"slice"`
	Dimensions       []string           `json:"dimensions"`
	ExposedIDs       []string           `json:"exposed_ids"`
	ControlIDs       []string           `json:"control_ids"`
	ExposedN         int                `json:"exposed_n"`
	ControlN         int                `json:"control_n"`
	Effect           float64            `json:"effect"`
	EffectLow        float64            `json:"effect_low"`
	EffectHigh       float64            `json:"effect_high"`
	ExposedDelta     float64            `json:"exposed_delta"`
	ControlDelta     float64            `json:"control_delta"`
	CovariateBalance map[string]float64 `json:"covariate_balance"`
	Balanced         bool               `json:"balanced"`
	CommonShock      bool               `json:"common_shock"`
	Limitation       string             `json:"limitation,omitempty"`
	Verdict          string             `json:"verdict"`
	TenantID         string             `json:"tenant_id,omitempty"`
}

// MatchControls selects similar records outside the candidate slice.
// Matching is deterministic: candidates are sorted by ID after filtering on
// declared dimensions and tenant. Holdout IDs, when provided, further restrict
// the control pool so confirmation stays on untouched data.
func MatchControls(slice, tenantID string, exposed, pool []MatchRecord, dimensions []string, minControls int, allowed map[string]bool) MatchResult {
	if minControls < 1 {
		minControls = 3
	}
	dims := append([]string{}, dimensions...)
	sort.Strings(dims)
	result := MatchResult{
		Slice: slice, Dimensions: dims, TenantID: tenantID,
		ExposedIDs: []string{}, ControlIDs: []string{},
		CovariateBalance: map[string]float64{}, Verdict: "inconclusive",
	}
	exposed = filterTenantSlice(exposed, tenantID, slice, true)
	sort.Slice(exposed, func(i, j int) bool { return exposed[i].ID < exposed[j].ID })
	for _, rec := range exposed {
		result.ExposedIDs = append(result.ExposedIDs, rec.ID)
	}
	result.ExposedN = len(exposed)
	if result.ExposedN == 0 {
		result.Limitation = "no exposed records in the candidate slice"
		return result
	}
	wanted := map[string]map[string]bool{}
	for _, dim := range dims {
		wanted[dim] = map[string]bool{}
		for _, rec := range exposed {
			wanted[dim][dimensionValue(rec, dim)] = true
		}
	}
	var controls []MatchRecord
	for _, rec := range pool {
		if rec.Slice == slice {
			continue
		}
		if tenantID != "" && rec.TenantID != "" && rec.TenantID != tenantID {
			continue
		}
		if allowed != nil && !allowed[rec.ID] {
			continue
		}
		if !matchesDimensions(rec, wanted) {
			continue
		}
		controls = append(controls, rec)
	}
	sort.Slice(controls, func(i, j int) bool { return controls[i].ID < controls[j].ID })
	limit := result.ExposedN * 2
	if limit < minControls {
		limit = minControls
	}
	if len(controls) > limit {
		controls = controls[:limit]
	}
	for _, rec := range controls {
		result.ControlIDs = append(result.ControlIDs, rec.ID)
	}
	result.ControlN = len(controls)
	result.CovariateBalance = covariateBalance(exposed, controls, dims)
	result.Balanced = balanceOK(result.CovariateBalance)
	if result.ControlN < minControls {
		result.Limitation = "missing or poorly matched controls"
		return result
	}
	if !result.Balanced {
		result.Limitation = "covariate balance is too weak to confirm a slice-specific cause"
		return result
	}
	result.ExposedDelta = meanDelta(exposed)
	result.ControlDelta = meanDelta(controls)
	result.Effect = result.ExposedDelta - result.ControlDelta
	se := deltaSE(exposed, controls)
	result.EffectLow = result.Effect - 1.96*se
	result.EffectHigh = result.Effect + 1.96*se
	if math.Abs(result.ExposedDelta) > 0 && math.Abs(result.ControlDelta) > 0 && math.Abs(result.Effect) <= math.Max(0.05, 0.25*math.Abs(result.ExposedDelta)) {
		result.CommonShock = true
		result.Limitation = "a common shock moved exposed and control records together"
		result.Verdict = "inconclusive"
		return result
	}
	if result.EffectLow <= 0 && result.EffectHigh >= 0 {
		result.Limitation = "matched effect confidence interval includes zero"
		result.Verdict = "inconclusive"
		return result
	}
	result.Verdict = "supports"
	return result
}

func filterTenantSlice(rows []MatchRecord, tenantID, slice string, wantSlice bool) []MatchRecord {
	var out []MatchRecord
	for _, rec := range rows {
		if tenantID != "" && rec.TenantID != "" && rec.TenantID != tenantID {
			continue
		}
		if wantSlice && rec.Slice != slice {
			continue
		}
		out = append(out, rec)
	}
	return out
}

func dimensionValue(rec MatchRecord, dim string) string {
	if rec.Dimensions == nil {
		return ""
	}
	return rec.Dimensions[dim]
}

func matchesDimensions(rec MatchRecord, wanted map[string]map[string]bool) bool {
	for dim, values := range wanted {
		if len(values) == 0 {
			continue
		}
		if !values[dimensionValue(rec, dim)] {
			return false
		}
	}
	return true
}

func covariateBalance(exposed, controls []MatchRecord, dims []string) map[string]float64 {
	out := map[string]float64{}
	for _, dim := range dims {
		out[dim] = dimBalance(exposed, controls, dim)
	}
	return out
}

func dimBalance(exposed, controls []MatchRecord, dim string) float64 {
	if len(exposed) == 0 || len(controls) == 0 {
		return 0
	}
	left := map[string]float64{}
	right := map[string]float64{}
	for _, rec := range exposed {
		left[dimensionValue(rec, dim)]++
	}
	for _, rec := range controls {
		right[dimensionValue(rec, dim)]++
	}
	keys := map[string]bool{}
	for k := range left {
		keys[k] = true
	}
	for k := range right {
		keys[k] = true
	}
	diff := 0.0
	for k := range keys {
		diff += math.Abs(left[k]/float64(len(exposed)) - right[k]/float64(len(controls)))
	}
	return 1 - math.Min(1, diff/2)
}

func balanceOK(balance map[string]float64) bool {
	if len(balance) == 0 {
		return true
	}
	for _, score := range balance {
		if score < 0.6 {
			return false
		}
	}
	return true
}

func meanDelta(rows []MatchRecord) float64 {
	if len(rows) == 0 {
		return 0
	}
	sum := 0.0
	for _, rec := range rows {
		sum += recordDelta(rec)
	}
	return sum / float64(len(rows))
}

func recordDelta(rec MatchRecord) float64 {
	if rec.Before != 0 || rec.After != 0 {
		return rec.After - rec.Before
	}
	return rec.Outcome
}

func deltaSE(exposed, controls []MatchRecord) float64 {
	return math.Sqrt(varianceDelta(exposed)/math.Max(1, float64(len(exposed))) + varianceDelta(controls)/math.Max(1, float64(len(controls))))
}

func varianceDelta(rows []MatchRecord) float64 {
	if len(rows) < 2 {
		return 0
	}
	mean := meanDelta(rows)
	sum := 0.0
	for _, rec := range rows {
		diff := recordDelta(rec) - mean
		sum += diff * diff
	}
	return sum / float64(len(rows)-1)
}

// SliceFromRecord reads a declared slice key from case input or metadata.
func SliceFromRecord(input, metadata map[string]any, key string) string {
	if key == "" {
		key = "slice"
	}
	if metadata != nil {
		if v, ok := metadata[key]; ok && strings.TrimSpace(fmt.Sprint(v)) != "" && fmt.Sprint(v) != "<nil>" {
			return strings.TrimSpace(fmt.Sprint(v))
		}
	}
	if input != nil {
		if v, ok := input[key]; ok && fmt.Sprint(v) != "<nil>" {
			return strings.TrimSpace(fmt.Sprint(v))
		}
	}
	return ""
}

// DimensionsFromRecord copies declared matching keys from input and metadata.
func DimensionsFromRecord(input, metadata map[string]any, keys []string) map[string]string {
	out := map[string]string{}
	for _, key := range keys {
		if v := SliceFromRecord(input, metadata, key); v != "" {
			out[key] = v
		}
	}
	return out
}
