package codemode

import (
	"fmt"

	"github.com/idristarwala/agent-factory/internal/causal"
	"github.com/idristarwala/agent-factory/internal/rca"
	"github.com/idristarwala/agent-factory/internal/timeseries"
	"github.com/idristarwala/agent-factory/internal/worklimit"
	"go.starlark.net/starlark"
)

const (
	// patternOpsPerStep converts inner-loop operations into execution steps.
	patternOpsPerStep = 64
	// patternCellBytes is the memory one copied record cell takes.
	patternCellBytes = 64
)

// chargePattern bills input rows and the loops a helper is about to run.
// Starlark cannot count or interrupt Go code, so the bill comes first.
func (s *evalState) chargePattern(points, ops int) error {
	if s.ctx != nil && s.ctx.Err() != nil {
		return fmt.Errorf("code_mode timeout")
	}
	if err := s.chargeRows(points); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stepsCharged += ops / patternOpsPerStep
	if s.maxChargedSteps > 0 && s.stepsCharged > s.maxChargedSteps {
		return fmt.Errorf("code_mode exceeded analytics step budget")
	}
	return nil
}

// patternPoints returns the length of one series without copying it.
func patternPoints(v starlark.Value) (int, error) {
	switch v.(type) {
	case *starlark.List, starlark.Tuple:
		return starlark.Len(v), nil
	}
	return 0, fmt.Errorf("expected a list of numbers")
}

// billedNumbers copies series only after their lengths are checked and billed.
// A script can alias one list many times, so a copy costs far more than the
// script itself. A limit above zero also caps the length of each series.
func (s *evalState) billedNumbers(limit int, values ...starlark.Value) ([][]float64, error) {
	total, longest := 0, 0
	for _, v := range values {
		n, err := patternPoints(v)
		if err != nil {
			return nil, err
		}
		total += n
		longest = max(longest, n)
	}
	if err := s.chargePattern(total, 0); err != nil {
		return nil, err
	}
	if limit > 0 {
		if err := (worklimit.Limits{Points: limit}).CheckPoints(longest); err != nil {
			return nil, err
		}
	}
	out := make([][]float64, len(values))
	for i, v := range values {
		xs, err := numericList(v)
		if err != nil {
			return nil, err
		}
		out[i] = xs
	}
	return out, nil
}

// patternNumbers reads series that each fit the limit on points.
func (s *evalState) patternNumbers(values ...starlark.Value) ([][]float64, error) {
	lim, err := worklimit.Load()
	if err != nil {
		return nil, err
	}
	return s.billedNumbers(lim.Points, values...)
}

// patternSeries reads one bounded series. ops returns the work for n points.
func (s *evalState) patternSeries(v starlark.Value, ops func(n int) int) ([]float64, error) {
	got, err := s.patternNumbers(v)
	if err != nil {
		return nil, err
	}
	return got[0], s.chargePattern(0, ops(len(got[0])))
}

type patternModuleValue struct {
	members starlark.StringDict
}

func patternModule(state *evalState) starlark.Value {
	return patternModuleValue{members: patternBuiltins(state)}
}

func (m patternModuleValue) String() string       { return "pattern" }
func (m patternModuleValue) Type() string         { return "module" }
func (m patternModuleValue) Freeze()              { m.members.Freeze() }
func (m patternModuleValue) Truth() starlark.Bool { return starlark.True }
func (m patternModuleValue) Hash() (uint32, error) {
	return 0, fmt.Errorf("unhashable: pattern")
}
func (m patternModuleValue) Attr(name string) (starlark.Value, error) {
	if v, ok := m.members[name]; ok {
		return v, nil
	}
	return nil, nil
}
func (m patternModuleValue) AttrNames() []string {
	names := make([]string, 0, len(m.members))
	for name := range m.members {
		names = append(names, name)
	}
	return names
}

func patternBuiltins(state *evalState) starlark.StringDict {
	return starlark.StringDict{
		"score_anomalies":        starlark.NewBuiltin("score_anomalies", state.patternScoreAnomalies),
		"detect_changepoints":    starlark.NewBuiltin("detect_changepoints", state.patternDetectChangepoints),
		"score_subsequences":     starlark.NewBuiltin("score_subsequences", state.patternScoreSubsequences),
		"localize_multidim_rca":  starlark.NewBuiltin("localize_multidim_rca", state.patternLocalize),
		"discover_causal_graph":  starlark.NewBuiltin("discover_causal_graph", state.patternDiscoverCausal),
		"estimate_causal_effect": starlark.NewBuiltin("estimate_causal_effect", state.patternEstimateCausal),
		"vus":                    starlark.NewBuiltin("vus", state.patternVUS),
	}
}

func (s *evalState) patternScoreAnomalies(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var series starlark.Value
	if err := starlark.UnpackArgs("score_anomalies", args, kwargs, "xs", &series); err != nil {
		return nil, err
	}
	xs, err := s.patternSeries(series, worklimit.ChangepointOps)
	if err != nil {
		return nil, err
	}
	got := timeseries.ScoreAnomalies(xs, nil, 3.5)
	return toStarlark(got.ScoreMap())
}

func (s *evalState) patternDetectChangepoints(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var series starlark.Value
	method := "both"
	if err := starlark.UnpackArgs("detect_changepoints", args, kwargs, "xs", &series, "method?", &method); err != nil {
		return nil, err
	}
	xs, err := s.patternSeries(series, worklimit.ChangepointOps)
	if err != nil {
		return nil, err
	}
	cps := timeseries.DetectChangepoints(xs, method, 0)
	rows := make([]map[string]any, 0, len(cps))
	for _, cp := range cps {
		rows = append(rows, map[string]any{"index": cp.Index, "score": cp.Score, "kind": cp.Kind, "method": cp.Method})
	}
	return toStarlark(map[string]any{"change_points": rows, "n": len(xs), "method": method})
}

func (s *evalState) patternScoreSubsequences(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var series starlark.Value
	if err := starlark.UnpackArgs("score_subsequences", args, kwargs, "xs", &series); err != nil {
		return nil, err
	}
	// Every pair of windows is compared.
	xs, err := s.patternSeries(series, func(n int) int { return worklimit.SubsequenceOps(n, 0) })
	if err != nil {
		return nil, err
	}
	got := timeseries.ScoreSubsequences(xs, 0)
	return toStarlark(map[string]any{"scores": got.Scores, "discords": intsToAny(got.Discords), "window": got.Window, "n": got.N})
}

func (s *evalState) patternLocalize(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var records starlark.Value
	var dimensions starlark.Value
	kpi, numerator, denominator := "kpi", "", ""
	if err := starlark.UnpackArgs("localize_multidim_rca", args, kwargs, "records", &records, "dimensions", &dimensions, "kpi?", &kpi, "numerator?", &numerator, "denominator?", &denominator); err != nil {
		return nil, err
	}
	dims, err := starlarkDimensions(dimensions)
	if err != nil {
		return nil, err
	}
	recs, err := s.starlarkRecords(records)
	if err != nil {
		return nil, err
	}
	// Records are grouped once for every set of one, two, or three dimensions.
	if err := s.chargePattern(0, worklimit.LocalizeOps(len(recs), len(dims))); err != nil {
		return nil, err
	}
	got, err := rca.Localize(recs, rca.Options{Dimensions: dims, KPI: kpi, Numerator: numerator, Denominator: denominator})
	if err != nil {
		return nil, err
	}
	return toStarlark(got.ResultMap())
}

func (s *evalState) patternDiscoverCausal(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var series starlark.Value
	if err := starlark.UnpackArgs("discover_causal_graph", args, kwargs, "series", &series); err != nil {
		return nil, err
	}
	parsed, err := s.starlarkSeries(series)
	if err != nil {
		return nil, err
	}
	if err := s.chargePattern(0, worklimit.CausalGraphOps(longestSeries(parsed), len(parsed), causal.DefaultMaxLag)); err != nil {
		return nil, err
	}
	got, err := causal.DiscoverGraph(parsed, causal.DefaultMaxLag, causal.DefaultAlpha)
	if err != nil {
		return nil, err
	}
	return toStarlark(got.GraphMap())
}

func (s *evalState) patternEstimateCausal(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var series starlark.Value
	var controls starlark.Value
	treatment, outcome := "", ""
	if err := starlark.UnpackArgs("estimate_causal_effect", args, kwargs, "series", &series, "treatment", &treatment, "outcome", &outcome, "controls?", &controls); err != nil {
		return nil, err
	}
	names, err := causalControls(controls)
	if err != nil {
		return nil, err
	}
	parsed, err := s.starlarkSeries(series)
	if err != nil {
		return nil, err
	}
	if err := s.chargePattern(0, worklimit.CausalEffectOps(longestSeries(parsed), len(names))); err != nil {
		return nil, err
	}
	got, err := causal.EstimateEffect(parsed, treatment, outcome, names)
	if err != nil {
		return nil, err
	}
	return toStarlark(got.EffectMap())
}

// causalControls reads the names of the control series. The count is checked
// first, because a script can repeat one name many times.
func causalControls(v starlark.Value) ([]string, error) {
	if v == nil || v == starlark.None {
		return nil, nil
	}
	var list starlark.Indexable
	switch got := v.(type) {
	case *starlark.List:
		list = got
	case starlark.Tuple:
		list = got
	default:
		return nil, fmt.Errorf("controls must be a list of series names")
	}
	if list.Len() > causal.MaxVars {
		return nil, fmt.Errorf("causal helpers refuse more than %d controls", causal.MaxVars)
	}
	out := make([]string, 0, list.Len())
	seen := map[string]bool{}
	for i := 0; i < list.Len(); i++ {
		name, err := scalarText(list.Index(i))
		if err != nil {
			return nil, err
		}
		if !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	return out, nil
}

func (s *evalState) patternVUS(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var scores starlark.Value
	var labels starlark.Value
	if err := starlark.UnpackArgs("vus", args, kwargs, "scores", &scores, "labels", &labels); err != nil {
		return nil, err
	}
	got, err := s.patternNumbers(scores, labels)
	if err != nil {
		return nil, err
	}
	xs, ysRaw := got[0], got[1]
	n := len(xs)
	// The curves are drawn again for up to n/4 label widths.
	if err := s.chargePattern(0, n*(n/4+1)*4); err != nil {
		return nil, err
	}
	ys := make([]int, len(ysRaw))
	for i, v := range ysRaw {
		if v != 0 {
			ys[i] = 1
		}
	}
	vus := timeseries.VUS(xs, ys, 0)
	return toStarlark(map[string]any{"vus_pr": vus.VUSPR, "vus_roc": vus.VUSROC, "max_buffer": vus.MaxBuffer, "n": vus.N})
}

// starlarkRecords copies rows after billing them. Each row is billed for its
// cells before they are copied, and a cell must be a plain value, because one
// large row or nested list can be aliased across every record.
func (s *evalState) starlarkRecords(v starlark.Value) ([]rca.Record, error) {
	list, ok := v.(*starlark.List)
	if !ok {
		return nil, fmt.Errorf("records must be a list of dicts")
	}
	if err := s.chargePattern(list.Len(), 0); err != nil {
		return nil, err
	}
	out := make([]rca.Record, 0, list.Len())
	for i := 0; i < list.Len(); i++ {
		dict, ok := list.Index(i).(*starlark.Dict)
		if !ok {
			return nil, fmt.Errorf("records must be a list of dicts")
		}
		if err := s.accountBytes(dict.Len() * patternCellBytes); err != nil {
			return nil, err
		}
		fields := make(map[string]any, dict.Len())
		for key, cell := range dict.Entries() {
			name, err := scalarText(key)
			if err != nil {
				return nil, err
			}
			if !isScalar(cell) {
				return nil, fmt.Errorf("record field %s must be a plain value, not a %s", name, cell.Type())
			}
			value, err := s.fromStarlark(cell)
			if err != nil {
				return nil, err
			}
			fields[name] = value
		}
		out = append(out, rca.Record{ID: fmt.Sprintf("r%d", i+1), Fields: fields})
	}
	return out, nil
}

func starlarkDimensions(v starlark.Value) ([]string, error) {
	list, ok := v.(*starlark.List)
	if !ok {
		return nil, nil
	}
	if list.Len() > rca.MaxDimensions {
		return nil, fmt.Errorf("localize_multidim_rca refuses more than %d dimensions", rca.MaxDimensions)
	}
	out := make([]string, 0, list.Len())
	for i := 0; i < list.Len(); i++ {
		name, err := scalarText(list.Index(i))
		if err != nil {
			return nil, err
		}
		out = append(out, name)
	}
	return out, nil
}

// starlarkSeries reads named series after checking how many there are.
func (s *evalState) starlarkSeries(v starlark.Value) (map[string][]float64, error) {
	dict, ok := v.(*starlark.Dict)
	if !ok {
		return nil, fmt.Errorf("series must be a dict of lists")
	}
	if dict.Len() > causal.MaxVars {
		return nil, fmt.Errorf("causal helpers refuse more than %d series", causal.MaxVars)
	}
	names := make([]string, 0, dict.Len())
	values := make([]starlark.Value, 0, dict.Len())
	for _, pair := range dict.Items() {
		name, err := scalarText(pair[0])
		if err != nil {
			return nil, err
		}
		names = append(names, name)
		values = append(values, pair[1])
	}
	got, err := s.patternNumbers(values...)
	if err != nil {
		return nil, err
	}
	out := make(map[string][]float64, len(names))
	for i, name := range names {
		out[name] = got[i]
	}
	return out, nil
}

func longestSeries(series map[string][]float64) int {
	longest := 0
	for _, xs := range series {
		longest = max(longest, len(xs))
	}
	return longest
}

func isScalar(v starlark.Value) bool {
	switch v.(type) {
	case starlark.String, starlark.Int, starlark.Float, starlark.Bool, starlark.NoneType:
		return true
	}
	return false
}

// scalarText returns the text of a string and the printed form of another plain
// value. Printing a container could cost more than the script that built it.
func scalarText(v starlark.Value) (string, error) {
	if text, ok := starlark.AsString(v); ok {
		return text, nil
	}
	if !isScalar(v) {
		return "", fmt.Errorf("a name must be a plain value, not a %s", v.Type())
	}
	return v.String(), nil
}

func intsToAny(in []int) []any {
	out := make([]any, len(in))
	for i, v := range in {
		out[i] = v
	}
	return out
}
